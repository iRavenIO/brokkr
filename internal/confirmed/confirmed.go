// Package confirmed holds the rule that an account publishes or checks only after the owner said yes to it once.
package confirmed

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	confirmed = "odin.brokkr.account.confirmed"
	ended     = "odin.brokkr.account.ended"

	permission = "brokkr.accounts.confirm"
	owner      = "owner"
	timeForm   = "2006-01-02T15:04:05.000Z"
	endedPage  = 100

	ask     = "Ask the person whether they signed in themselves."
	changed = "A sign-in provider was changed after this confirmation."
)

func init() {
	errs.Register("account_unconfirmed", 403, "The owner of the installation has to confirm this account before it can publish or check.")
	errs.Register("identities_unknown", 503, "It is not known now whether somebody else can sign in to this account. Try again shortly.")
	errs.Register("right_missing", 409, "This account may neither publish nor check, so there is nothing to confirm yet.")
}

// Service holds what the routes and the consumer work with.
type Service struct {
	Store *store.Confirmed
	Queue queue.Publisher
	Clock clock.Clock
	// User reads what Heimdall publishes of a user, and remembers nothing.
	User func(ctx context.Context, id string) (credential.Published, bool, error)
	// Fresh refuses a caller whose sign-in is too old, or not known.
	Fresh func(credential.Caller) error
}

// Routes registers the routes. They take a token of the platform's own applications only, and never a key.
func (s *Service) Routes(rt *authz.Router) {
	rule := authz.Rule{AllowUser: true}
	rt.Handle("GET /brokkr/v1/confirmed", s.list, rule)
	rt.Handle("PUT /brokkr/v1/confirmed/{user}", s.put, rule)
	rt.Handle("DELETE /brokkr/v1/confirmed/{user}", s.remove, rule)
}

// Account gives the act of a caller, or refuses one whose account the owner did not confirm. The write asks again, in its own
// transaction.
func (s *Service) Account(ctx context.Context, c credential.Caller) (store.Act, error) {
	act := store.Act{User: c.User, Owner: c.Role == owner}
	if act.Owner {
		is, err := s.isOwner(ctx, c)
		if err == nil && !is {
			err = errs.New("account_unconfirmed")
		}
		return act, err
	}
	if c.IdentitiesChangedAt != nil {
		// A yes of the same moment may have come before the change.
		act.After = c.IdentitiesChangedAt.UnixMilli() + 1
	}
	err := s.Store.Allowed(ctx, act)
	if errors.Is(err, store.ErrUnconfirmed) {
		return act, s.Refuse(ctx, c)
	}
	if err == nil && c.IdentitiesChangedAt == nil {
		err = errs.New("identities_unknown")
	}
	return act, err
}

// Refuse is the answer to an account that is not confirmed. The owner is told of each once, until something is decided.
func (s *Service) Refuse(ctx context.Context, c credential.Caller) error {
	refused := errs.New("account_unconfirmed")
	if c.Role == owner {
		return refused
	}
	ctx = context.WithoutCancel(ctx)
	first, err := s.Store.Wait(ctx, c.User)
	if err == nil && first {
		if err = s.Queue.Publish(ctx, "odin.brokkr.alert.raised", queue.Actor{}, map[string]any{"key": "brokkr.account.unconfirmed", "severity": "warning",
			"data": map[string]any{"user": c.User}}); err == nil {
			err = s.Store.Told(ctx, c.User)
		}
	}
	if err != nil {
		// The next refusal tries again.
		logx.Event(ctx, "confirmed.not_told", logx.ErrorKind("store"), logx.ID(c.User))
	}
	return refused
}

// isOwner says whether a caller with the role is the owner. An owner that Brokkr does not know yet ends every confirmation of
// the one before. The token of the one before still holds the role for a while, so Heimdall's record decides.
func (s *Service) isOwner(ctx context.Context, c credential.Caller) (bool, error) {
	known, err := s.Store.Owner(ctx)
	if err != nil || known == c.User {
		return err == nil, err
	}
	record, found, err := s.User(ctx, c.User)
	if err != nil || !found || record.Role != owner {
		return false, err
	}
	return true, s.setOwner(ctx, c.User, s.Clock.Now().UnixMilli())
}

func (s *Service) setOwner(ctx context.Context, user string, since int64) error {
	at, err := s.Store.SetOwner(ctx, user, since)
	if err != nil {
		return err
	}
	for after := ""; ; {
		users, last, err := s.Store.EndedAt(ctx, at, after, endedPage)
		if err != nil {
			// They ended, so this is no error.
			logx.Event(ctx, "confirmed.not_announced", logx.ErrorKind("store"))
			return nil
		}
		for _, u := range users {
			s.tell(ctx, ended, queue.Actor{Kind: credential.Internal}, u)
		}
		if len(users) < endedPage {
			return nil
		}
		after = last
	}
}

func (s *Service) tell(ctx context.Context, subject string, by queue.Actor, user string) {
	if err := s.Queue.Publish(context.WithoutCancel(ctx), subject, by, map[string]string{"user": user}); err != nil {
		logx.Event(ctx, "confirmed.not_announced", logx.ErrorKind("queue"), logx.ID(user))
	}
}

// decides gives the account of the path, for the owner with a sign-in that is good for it.
func (s *Service) decides(r *http.Request) (credential.Caller, string, error) {
	c, user := credential.From(r.Context()), r.PathValue("user")
	if !authz.RoleHolds(c.Role, permission) {
		return c, "", errs.New("forbidden")
	}
	if err := s.Fresh(c); err != nil {
		return c, "", err
	}
	if err := states.MayApprove(c); err != nil {
		return c, "", err
	}
	is, err := s.isOwner(r.Context(), c)
	switch {
	case err != nil:
		return c, "", err
	case !is:
		return c, "", errs.New("forbidden")
	case !ids.Valid(user, "usr") || user == c.User:
		return c, "", httpx.Invalid("user")
	}
	return c, user, nil
}

type provider struct {
	By   string `json:"by"`
	At   string `json:"at"`
	Note string `json:"note"`
}

type view struct {
	User        string  `json:"user"`
	ConfirmedBy *string `json:"confirmed_by"`
	ConfirmedAt *string `json:"confirmed_at"`
	AskedAt     *string `json:"asked_at"`
	// ProviderChanged says that whoever changed a sign-in provider may sign in to the account since.
	ProviderChanged *provider `json:"provider_changed"`
	Note            string    `json:"note"`
}

func viewOf(a domain.Account) view {
	at := func(ms int64) *string {
		if ms == 0 {
			return nil
		}
		text := time.UnixMilli(ms).UTC().Format(timeForm)
		return &text
	}
	out := view{User: a.User, ConfirmedAt: at(a.ConfirmedAt), AskedAt: at(a.AskedAt), Note: ask}
	if a.ConfirmedAt != 0 {
		out.ConfirmedBy = &a.ConfirmedBy
	}
	if a.ProviderAt != 0 {
		out.ProviderChanged = &provider{By: a.ProviderBy, At: *at(a.ProviderAt), Note: changed}
	}
	return out
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	if !authz.RoleHolds(credential.From(r.Context()).Role, permission) {
		return errs.New("forbidden")
	}
	page, err := httpx.ReadPage(r)
	if err != nil {
		return err
	}
	var after string
	if page.Cursor != "" {
		if err := httpx.DecodeCursor(page.Cursor, &after); err != nil {
			return err
		}
	}
	found, err := s.Store.List(r.Context(), after, page.Limit+1)
	if err != nil {
		return err
	}
	out := struct {
		Accounts   []view  `json:"accounts"`
		NextCursor *string `json:"next_cursor"`
	}{Accounts: []view{}}
	if len(found) > page.Limit {
		found = found[:page.Limit]
		next := httpx.EncodeCursor(found[page.Limit-1].User)
		out.NextCursor = &next
	}
	for _, a := range found {
		out.Accounts = append(out.Accounts, viewOf(a))
	}
	return httpx.JSON(w, http.StatusOK, out)
}

func (s *Service) put(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, user, err := s.decides(r)
	if err != nil {
		return err
	}
	record, found, err := s.User(ctx, user)
	switch {
	case err != nil:
		return err
	case !found:
		return errs.New("not_found")
	case !states.HoldsRight(record.Role, record.Attrs):
		// A yes in advance would hold for a right that somebody else gives later.
		return errs.New("right_missing")
	}
	a, err := s.Store.Confirm(ctx, ids.New("bka"), user, c.User)
	if errors.Is(err, store.ErrUnconfirmed) {
		return errs.New("forbidden")
	}
	if err != nil {
		return err
	}
	s.tell(ctx, confirmed, queue.Actor{Kind: c.Kind, ID: c.User}, user)
	return httpx.JSON(w, http.StatusOK, viewOf(a))
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, user, err := s.decides(r)
	if err != nil {
		return err
	}
	did, err := s.Store.End(ctx, user, domain.Removed, store.Whenever)
	if err != nil {
		return err
	}
	if did {
		s.tell(ctx, ended, queue.Actor{Kind: c.Kind, ID: c.User}, user)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
