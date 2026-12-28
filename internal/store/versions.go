package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
)

var (
	// ErrManyVersions is why a version was not made.
	ErrManyVersions = errors.New("store: the entry has as many versions as there can be")
	// ErrBlocked is why a version was not made: its files are blocked.
	ErrBlocked = errors.New("store: a version with these files is blocked")
	// ErrState is a step that the state of the version does not allow.
	ErrState = errors.New("store: not from this state")
)

// Versions are the rows of brokkr_version.
type Versions struct {
	DB     *rq.DB
	Tenant string
	Clock  clock.Clock

	act *Act
}

// For gives the same rows for the act of an account: a write changes nothing when the account is not confirmed.
func (s *Versions) For(a Act) *Versions {
	own := *s
	own.act = &a
	return &own
}

const versionColumns = "id, entry_id, number, digest, files, bytes, label, agent_description, file_list, facts, origin, state, publisher, offered_at"

const checkColumns = ", checker, checked_at, self_checked, accepted, called_back_by, called_back_at, reason"

func (s *Versions) one(ctx context.Context, where string, args ...any) (domain.Version, bool, error) {
	var v domain.Version
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT " + versionColumns + checkColumns + " FROM brokkr_version WHERE tenant_id = ? AND " + where,
		Args: append([]any{s.Tenant}, args...)})
	if err != nil || !rows.Next() {
		return v, false, err
	}
	var facts, origin, accepted string
	err = rows.Scan(&v.ID, &v.EntryID, &v.Number, &v.Digest, &v.Files, &v.Bytes, &v.Label, &v.AgentDescription, &v.List, &facts, &origin,
		&v.State, &v.Publisher, &v.OfferedAt, &v.Checker, &v.CheckedAt, &v.SelfChecked, &accepted, &v.CalledBackBy, &v.CalledBackAt, &v.Reason)
	v.Facts = json.RawMessage(facts)
	return v, err == nil, errors.Join(err, json.Unmarshal([]byte(origin), &v.Origin), json.Unmarshal([]byte(accepted), &v.Accepted))
}

// ByNumber gives a version of an entry, or false.
func (s *Versions) ByNumber(ctx context.Context, entry string, number int64) (domain.Version, bool, error) {
	return s.one(ctx, "entry_id = ? AND number = ?", entry, number)
}

// ByDigest gives the version of an entry that has these files, or false.
func (s *Versions) ByDigest(ctx context.Context, entry, digest string) (domain.Version, bool, error) {
	return s.one(ctx, "entry_id = ? AND digest = ?", entry, digest)
}

// Of gives what the rules on reading need of the versions with these files, in whatever entry: the state and the publisher.
func (s *Versions) Of(ctx context.Context, digest string) ([]domain.Version, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT state, publisher, MIN(checked_at) FROM brokkr_version WHERE tenant_id = ? AND digest = ?" +
		" GROUP BY state, publisher, checked_at IS NULL",
		Args: []any{s.Tenant, digest}})
	if err != nil {
		return nil, err
	}
	var out []domain.Version
	for rows.Next() {
		v := domain.Version{Digest: digest}
		if err := rows.Scan(&v.State, &v.Publisher, &v.CheckedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Full says whether the entry takes no more versions.
func (s *Versions) Full(ctx context.Context, entry string) (bool, error) {
	var n int64
	err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_version WHERE entry_id = ?", Args: []any{entry}}, &n)
	return n >= domain.MaxVersions, err
}

// newer makes a version the current one when its number is above the current one, or, when there is none, above
// the last one that was called back. The version has to match the condition when the write comes, in the same transaction,
// and the account of the act has to be confirmed then.
func (s *Versions) newer(id string, now int64, condition string, args ...any) rq.Stmt {
	const number = "(SELECT number FROM brokkr_version WHERE id = ? AND "
	allowed, act := s.act.allowed(s.Tenant)
	return rq.Stmt{SQL: "UPDATE brokkr_entry SET current = " + number + condition + "), revision = revision + 1, changed_at = ?" +
		" WHERE id = (SELECT entry_id FROM brokkr_version WHERE id = ? AND " + condition + ") AND COALESCE(current, called_back, 0) < " +
		number + condition + ") AND " + allowed,
		Args: slices.Concat([]any{id}, args, []any{now, id}, args, []any{id}, args, act)}
}

// Add offers a version under the next number and gives it as it is stored. When the entry has these files already, it gives
// that version and false. With current, a version that is new becomes the current one before anybody has checked it.
func (s *Versions) Add(ctx context.Context, v domain.Version, current bool) (domain.Version, bool, error) {
	origin, err := json.Marshal(v.Origin)
	if err != nil {
		return v, false, err
	}
	now := s.Clock.Now().UnixMilli()
	allowed, act := s.act.allowed(s.Tenant)
	// The version itself does not count, so a write that is sent twice breaks the key and changes nothing, also at the bound.
	write := []rq.Stmt{{SQL: "INSERT INTO brokkr_version (" + versionColumns + ", tenant_id)" +
		" SELECT ?, ?, (SELECT COALESCE(MAX(number), 0) + 1 FROM brokkr_version WHERE entry_id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?" +
		" WHERE (SELECT COUNT(*) FROM brokkr_version WHERE entry_id = ? AND id <> ?) < ?" +
		" AND NOT EXISTS (SELECT 1 FROM brokkr_version WHERE tenant_id = ? AND digest = ? AND state = 'blocked') AND " + allowed,
		Args: append([]any{v.ID, v.EntryID, v.EntryID, v.Digest, v.Files, v.Bytes, v.Label, v.AgentDescription, v.List, string(v.Facts), string(origin),
			domain.Offered, v.Publisher, now, s.Tenant, v.EntryID, v.ID, domain.MaxVersions, s.Tenant, v.Digest}, act...)}}
	if current {
		write = append(write, s.newer(v.ID, now, "state = ?", domain.Offered))
	}
	_, failed := s.DB.Exec(ctx, write...)
	if failed != nil && !rq.IsConstraint(failed) {
		return v, false, failed
	}
	// The row itself says what happened, also when the write was sent twice.
	row, found, err := s.ByDigest(ctx, v.EntryID, v.Digest)
	switch {
	case err != nil:
		return v, false, err
	case found:
		return row, row.ID == v.ID, nil
	case failed != nil:
		return v, false, failed
	}
	if err := isAllowed(ctx, s.DB, s.Tenant, s.act); err != nil {
		return v, false, err
	}
	_, blocked, err := s.Blocked(ctx, v.Digest)
	switch {
	case err != nil:
		return v, false, err
	case blocked:
		return v, false, ErrBlocked
	}
	return v, false, ErrManyVersions
}

// Check makes an offered version a checked one, and the current one when it is newer. It gives the version as it is stored.
func (s *Versions) Check(ctx context.Context, v domain.Version, checker string, self bool, accepted []string) (domain.Version, error) {
	words, err := json.Marshal(append([]string{}, accepted...))
	if err != nil {
		return v, err
	}
	now := s.Clock.Now().UnixMilli()
	// The step comes last, so a write that is sent twice finds no offered version and does not undo what came between.
	allowed, act := s.act.allowed(s.Tenant)
	if _, err := s.DB.Exec(ctx,
		s.newer(v.ID, now, "state = ?", domain.Offered),
		rq.Stmt{SQL: "UPDATE brokkr_version SET state = ?, checker = ?, checked_at = ?, self_checked = ?, accepted = ?" +
			" WHERE tenant_id = ? AND id = ? AND state = ? AND " + allowed,
			Args: append([]any{domain.Checked, checker, now, self, string(words), s.Tenant, v.ID, domain.Offered}, act...)}); err != nil {
		return v, err
	}
	// The row itself says what happened, also when the write was sent twice.
	row, found, err := s.one(ctx, "id = ?", v.ID)
	if err != nil {
		return v, err
	}
	if !found || row.State != domain.Checked || *row.Checker != checker || *row.CheckedAt != now {
		if err := isAllowed(ctx, s.DB, s.Tenant, s.act); err != nil {
			return v, err
		}
		return v, ErrState
	}
	return row, nil
}

// Before gives the version of an entry with the highest number below one, or false.
func (s *Versions) Before(ctx context.Context, entry string, number int64) (domain.Version, bool, error) {
	return s.one(ctx, "entry_id = ? AND number < ? ORDER BY number DESC LIMIT 1", entry, number)
}
