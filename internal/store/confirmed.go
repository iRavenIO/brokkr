package store

import (
	"context"
	"errors"
	"math"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// ErrUnconfirmed is an act of an account that is not confirmed when the write comes.
var ErrUnconfirmed = errors.New("store: the account is not confirmed")

// Whenever is a time for End that takes a confirmation of any age, also one that a copy with a faster clock wrote.
const Whenever = math.MaxInt64

// Act is who acts. A write that is made for an act looks in its own transaction whether the account is confirmed.
type Act struct {
	User string
	// Owner says that the caller is the owner, who needs no confirmation.
	Owner bool
	// After is the earliest time of a confirmation that counts, in milliseconds.
	After int64
}

// allowed is the condition that the account may act. No act is Brokkr's own work, which needs no account.
func (a *Act) allowed(tenant string) (string, []any) {
	switch {
	case a == nil:
		return "1 = 1", nil
	case a.Owner:
		return "EXISTS (SELECT 1 FROM brokkr_owner o WHERE o.tenant_id = ? AND o.user_id = ?)", []any{tenant, a.User}
	}
	return "EXISTS (SELECT 1 FROM brokkr_confirmed c JOIN brokkr_owner o ON o.tenant_id = c.tenant_id AND o.user_id = c.confirmed_by" +
		" WHERE c.tenant_id = ? AND c.user_id = ? AND c.ended_at IS NULL AND c.confirmed_at >= ?)", []any{tenant, a.User, a.After}
}

func isAllowed(ctx context.Context, db *rq.DB, tenant string, a *Act) error {
	if a == nil {
		return nil
	}
	condition, args := a.allowed(tenant)
	var is int64
	if err := db.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT " + condition, Args: args}, &is); err != nil {
		return err
	}
	if is == 0 {
		return ErrUnconfirmed
	}
	return nil
}

// Confirmed are the rows of the accounts that the owner said yes to, and of those that wait.
type Confirmed struct {
	DB     *rq.DB
	Tenant string
	Clock  clock.Clock
}

// Allowed gives ErrUnconfirmed when the account may not act now.
func (s *Confirmed) Allowed(ctx context.Context, a Act) error {
	return isAllowed(ctx, s.DB, s.Tenant, &a)
}

// Owner gives the owner as Brokkr knows it, or an empty text.
func (s *Confirmed) Owner(ctx context.Context) (string, error) {
	var id string
	err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COALESCE((SELECT user_id FROM brokkr_owner WHERE tenant_id = ?), '')", Args: []any{s.Tenant}}, &id)
	return id, err
}

// SetOwner notes who has been the owner since a time, unless something newer is known. It ends every confirmation from
// before that time or of another owner, and gives the time that it wrote as their end. A transfer back to the same owner counts
// too, so that an older message that comes late finds something newer.
func (s *Confirmed) SetOwner(ctx context.Context, user string, since int64) (int64, error) {
	now := s.Clock.Now().UnixMilli()
	_, err := s.DB.Exec(ctx,
		rq.Stmt{SQL: "INSERT INTO brokkr_owner (tenant_id, user_id, since) VALUES (?, ?, ?) ON CONFLICT (tenant_id) DO UPDATE" +
			" SET user_id = excluded.user_id, since = excluded.since WHERE since < excluded.since",
			Args: []any{s.Tenant, user, since}},
		rq.Stmt{SQL: "UPDATE brokkr_confirmed SET ended_at = ?, ended_why = ? WHERE tenant_id = ? AND ended_at IS NULL" +
			" AND EXISTS (SELECT 1 FROM brokkr_owner o WHERE o.tenant_id = ? AND (o.user_id <> brokkr_confirmed.confirmed_by OR o.since >= brokkr_confirmed.confirmed_at))",
			Args: []any{now, domain.OwnerChanged, s.Tenant, s.Tenant}},
		// The new owner is told of those who still wait.
		rq.Stmt{SQL: "DELETE FROM brokkr_waiting WHERE tenant_id = ? AND asked_at <= (SELECT since FROM brokkr_owner WHERE tenant_id = ?)",
			Args: []any{s.Tenant, s.Tenant}})
	return now, err
}

// Confirm writes the yes of the owner. A row that is there ends, because the new one may count where it does not. It gives
// ErrUnconfirmed when the caller is not the owner any more.
func (s *Confirmed) Confirm(ctx context.Context, id, user, owner string) (domain.Account, error) {
	now := s.Clock.Now().UnixMilli()
	// A write that is sent twice breaks the key of the row, and nothing of it is done again.
	_, failed := s.DB.Exec(ctx,
		rq.Stmt{SQL: "UPDATE brokkr_confirmed SET ended_at = ?, ended_why = ? WHERE tenant_id = ? AND user_id = ? AND ended_at IS NULL" +
			" AND EXISTS (SELECT 1 FROM brokkr_owner WHERE tenant_id = ? AND user_id = ?)",
			Args: []any{now, domain.Renewed, s.Tenant, user, s.Tenant, owner}},
		rq.Stmt{SQL: "INSERT INTO brokkr_confirmed (id, user_id, confirmed_by, confirmed_at, tenant_id) SELECT ?, ?, user_id, ?, tenant_id" +
			" FROM brokkr_owner WHERE tenant_id = ? AND user_id = ?", Args: []any{id, user, now, s.Tenant, owner}},
		rq.Stmt{SQL: "DELETE FROM brokkr_waiting WHERE tenant_id = ? AND user_id = ? AND EXISTS (SELECT 1 FROM brokkr_confirmed WHERE id = ?)",
			Args: []any{s.Tenant, user, id}})
	if failed != nil && !rq.IsConstraint(failed) {
		return domain.Account{}, failed
	}
	var n int64
	if err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_confirmed WHERE id = ?", Args: []any{id}}, &n); err != nil {
		return domain.Account{}, err
	}
	switch {
	case n > 0:
		return domain.Account{User: user, ConfirmedBy: owner, ConfirmedAt: now}, nil
	case failed != nil:
		return domain.Account{}, failed
	}
	return domain.Account{}, ErrUnconfirmed
}

// End ends the confirmation of an account if it is not younger than a time, and says whether it did. A message that comes
// again so leaves a newer confirmation alone. An account that waits is forgotten too: it is told of again when it tries again.
func (s *Confirmed) End(ctx context.Context, user, why string, before int64) (bool, error) {
	now := s.Clock.Now().UnixMilli()
	if _, err := s.DB.Exec(ctx,
		rq.Stmt{SQL: "UPDATE brokkr_confirmed SET ended_at = ?, ended_why = ? WHERE tenant_id = ? AND user_id = ? AND ended_at IS NULL AND confirmed_at <= ?",
			Args: []any{now, why, s.Tenant, user, before}},
		rq.Stmt{SQL: "DELETE FROM brokkr_waiting WHERE tenant_id = ? AND user_id = ? AND asked_at <= ?", Args: []any{s.Tenant, user, before}}); err != nil {
		return false, err
	}
	var n int64
	err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_confirmed WHERE tenant_id = ? AND user_id = ? AND ended_at = ? AND ended_why = ?",
		Args: []any{s.Tenant, user, now, why}}, &n)
	return n > 0, err
}

// EndedAt gives some of the accounts whose confirmation ended at a time because the owner changed, after an id.
func (s *Confirmed) EndedAt(ctx context.Context, at int64, after string, limit int) (users []string, last string, err error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT id, user_id FROM brokkr_confirmed WHERE tenant_id = ? AND ended_at = ? AND ended_why = ? AND id > ?" +
		" ORDER BY id LIMIT ?", Args: []any{s.Tenant, at, domain.OwnerChanged, after, limit}})
	if err != nil {
		return nil, "", err
	}
	for rows.Next() {
		var user string
		if err := rows.Scan(&last, &user); err != nil {
			return nil, "", err
		}
		users = append(users, user)
	}
	return users, last, nil
}

// Wait notes that an account was refused, and says whether the owner has still to be told.
func (s *Confirmed) Wait(ctx context.Context, user string) (bool, error) {
	if _, err := s.DB.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_waiting (tenant_id, user_id, asked_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
		Args: []any{s.Tenant, user, s.Clock.Now().UnixMilli()}}); err != nil {
		return false, err
	}
	var n int64
	err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_waiting WHERE tenant_id = ? AND user_id = ? AND told_at IS NULL",
		Args: []any{s.Tenant, user}}, &n)
	return n > 0, err
}

// Told notes that the owner was told of an account that waits.
func (s *Confirmed) Told(ctx context.Context, user string) error {
	_, err := s.DB.Exec(ctx, rq.Stmt{SQL: "UPDATE brokkr_waiting SET told_at = ? WHERE tenant_id = ? AND user_id = ? AND told_at IS NULL",
		Args: []any{s.Clock.Now().UnixMilli(), s.Tenant, user}})
	return err
}

// ProviderChanged notes the last change of a sign-in provider.
func (s *Confirmed) ProviderChanged(ctx context.Context, by string, at int64) error {
	_, err := s.DB.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_provider_change (tenant_id, changed_by, changed_at) VALUES (?, ?, ?) ON CONFLICT (tenant_id)" +
		" DO UPDATE SET changed_by = excluded.changed_by, changed_at = excluded.changed_at WHERE changed_at < excluded.changed_at",
		Args: []any{s.Tenant, by, at}})
	return err
}

// List gives the accounts after an id that are confirmed or wait, in the order of their ids. An account can be both, when its
// confirmation does not count any more: then it is there once, with both times.
func (s *Confirmed) List(ctx context.Context, after string, limit int) ([]domain.Account, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT u.user_id, COALESCE(c.confirmed_by, ''), COALESCE(c.confirmed_at, 0), COALESCE(w.asked_at, 0)," +
		" COALESCE(p.changed_by, ''), COALESCE(p.changed_at, 0) FROM" +
		" (SELECT user_id FROM brokkr_confirmed WHERE tenant_id = ? AND ended_at IS NULL UNION SELECT user_id FROM brokkr_waiting WHERE tenant_id = ?) u" +
		" LEFT JOIN brokkr_confirmed c ON c.tenant_id = ? AND c.user_id = u.user_id AND c.ended_at IS NULL" +
		" LEFT JOIN brokkr_waiting w ON w.tenant_id = ? AND w.user_id = u.user_id" +
		" LEFT JOIN brokkr_provider_change p ON p.tenant_id = ? AND p.changed_at > c.confirmed_at" +
		" WHERE u.user_id > ? ORDER BY u.user_id LIMIT ?",
		Args: []any{s.Tenant, s.Tenant, s.Tenant, s.Tenant, s.Tenant, after, limit}})
	if err != nil {
		return nil, err
	}
	var out []domain.Account
	for rows.Next() {
		var a domain.Account
		if err := rows.Scan(&a.User, &a.ConfirmedBy, &a.ConfirmedAt, &a.AskedAt, &a.ProviderBy, &a.ProviderAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
