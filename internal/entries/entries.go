// Package entries has the routes of the entries: their names, their owners and who may see them.
package entries

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/kinds"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	maxBody  = 128 << 10
	timeForm = "2006-01-02T15:04:05.000Z"
	// tries is how often a change is made anew when somebody else was faster.
	tries = 5

	created = "odin.brokkr.entry.created"
	changed = "odin.brokkr.entry.changed"
)

func init() {
	errs.Register("name_taken", 409, "An entry has this name. A name is never given twice.")
	errs.Register("name_too_close", 409, "An entry has this name but for the hyphens.")
	errs.Register("too_many_entries", 409, "The library is full: it takes no more than 10,000 entries.")
	errs.Register("group_unknown", 422, "There is no such group.")
	errs.Register("owner_unknown", 422, "There is no such user.")
	errs.Register("groups_unavailable", 503, "The list of the groups cannot be read.")
}

// Service holds what the routes work with.
type Service struct {
	Store    *store.Entries
	Versions *store.Versions
	Cache    cache.Client
	Queue    queue.Publisher
	// User reads what Heimdall publishes of a user.
	User func(ctx context.Context, id string) (credential.Published, bool, error)
	// MayCheck refuses a caller who may not give this version to other people.
	MayCheck func(credential.Caller, domain.Version) (self bool, err error)
	// Account gives the act of a caller whose account the owner confirmed, or refuses. Refuse is the answer when the account
	// stopped to be confirmed before the write.
	Account func(context.Context, credential.Caller) (store.Act, error)
	Refuse  func(context.Context, credential.Caller) error
}

// Routes registers the routes. A user without a role may be a publisher, so each handler asks for the rights itself. They
// take a token of the platform's own applications only.
func (s *Service) Routes(rt *authz.Router) {
	rule := authz.Rule{AllowUser: true}
	rt.Handle("POST /brokkr/v1/entries", s.create, rule, httpx.Idempotent(), httpx.Body(maxBody))
	rt.Handle("GET /brokkr/v1/entries", s.list, rule)
	rt.Handle("GET /brokkr/v1/entries/{name}", s.get, rule)
	rt.Handle("PATCH /brokkr/v1/entries/{name}", s.change, rule)
}

type view struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	Owner     string        `json:"owner"`
	Titles    domain.Titles `json:"titles"`
	Keywords  []string      `json:"keywords"`
	Read      domain.Read   `json:"read"`
	Current   *int64        `json:"current"`
	CreatedBy string        `json:"created_by"`
	CreatedAt string        `json:"created_at"`
	ChangedAt string        `json:"changed_at"`
}

func viewOf(e domain.Entry) view {
	at := func(ms int64) string { return time.UnixMilli(ms).UTC().Format(timeForm) }
	return view{ID: e.ID, Name: e.Name, Kind: e.Kind, Owner: e.Owner, Titles: e.Titles, Keywords: append([]string{}, e.Keywords...),
		Read: e.Read, Current: e.Current, CreatedBy: e.CreatedBy, CreatedAt: at(e.CreatedAt), ChangedAt: at(e.ChangedAt)}
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	if err := states.MayMake(c); err != nil {
		return err
	}
	var in struct {
		Name     string          `json:"name"`
		Kind     string          `json:"kind"`
		Titles   domain.Titles   `json:"titles"`
		Keywords []string        `json:"keywords"`
		Read     json.RawMessage `json:"read"`
	}
	if err := httpx.Decode(r, &in, maxBody); err != nil {
		return err
	}
	e := domain.Entry{ID: ids.New("bke"), Name: in.Name, Kind: in.Kind, Owner: c.User, CreatedBy: c.User, Titles: in.Titles, Keywords: in.Keywords}
	switch {
	case !kinds.ValidName(e.Name):
		return httpx.Invalid("name")
	case !slices.Contains(domain.Kinds, e.Kind):
		return httpx.Invalid("kind")
	case !e.Titles.Valid():
		return httpx.Invalid("titles")
	case !domain.ValidKeywords(e.Keywords):
		return httpx.Invalid("keywords")
	case json.Unmarshal(in.Read, &e.Read) != nil:
		return httpx.Invalid("read")
	case states.IsGuest(c) && !e.Read.All && len(e.Read.Groups) == 0:
		return httpx.Invalid("read")
	}
	if err := s.checkRead(ctx, c, e.Read, domain.Read{}); err != nil {
		return err
	}
	e, err := s.Store.Add(ctx, e)
	switch {
	case errors.Is(err, store.ErrNameTaken):
		return errs.New("name_taken")
	case errors.Is(err, store.ErrNameTooClose):
		return errs.New("name_too_close")
	case errors.Is(err, store.ErrFull):
		return errs.New("too_many_entries")
	case err != nil:
		return err
	}
	s.tell(ctx, created, actorOf(c), e)
	return httpx.JSON(w, http.StatusCreated, viewOf(e))
}

// checkRead refuses groups that the caller may not name, and groups that there are not. Only what is new is looked at.
func (s *Service) checkRead(ctx context.Context, c credential.Caller, now, old domain.Read) error {
	added := now.Added(old)
	if states.IsGuest(c) && (now.All && !old.All || slices.ContainsFunc(added, func(g string) bool { return !slices.Contains(c.Groups, g) })) {
		return errs.New("forbidden", map[string]any{"field": "read"})
	}
	if len(added) == 0 {
		return nil
	}
	there, err := s.groups(ctx)
	if err != nil {
		return err
	}
	for _, g := range added {
		if !slices.Contains(there, g) {
			return errs.New("group_unknown", map[string]any{"group": g})
		}
	}
	return nil
}

// groups reads the record of the groups that Heimdall publishes.
func (s *Service) groups(ctx context.Context) ([]string, error) {
	text, found, err := s.Cache.Get(ctx, cache.Key("heimdall", "groups"))
	if err != nil {
		return nil, err
	}
	var record struct {
		V      int      `json:"v"`
		Groups []string `json:"groups"`
	}
	if !found || json.Unmarshal([]byte(text), &record) != nil || record.V != 1 {
		return nil, errs.New("groups_unavailable")
	}
	return record.Groups, nil
}

// only is the owner whose entries the caller sees, or empty when the caller sees all.
func only(c credential.Caller) string {
	if states.IsMember(c) {
		return ""
	}
	return c.User
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) error {
	c := credential.From(r.Context())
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
	out := struct {
		Entries    []view  `json:"entries"`
		NextCursor *string `json:"next_cursor"`
	}{Entries: []view{}}
	if !states.IsMember(c) && !states.IsGuest(c) {
		return httpx.JSON(w, http.StatusOK, out)
	}
	found, err := s.Store.List(r.Context(), only(c), after, page.Limit+1)
	if err != nil {
		return err
	}
	if len(found) > page.Limit {
		found = found[:page.Limit]
		next := httpx.EncodeCursor(found[page.Limit-1].Name)
		out.NextCursor = &next
	}
	for _, e := range found {
		out.Entries = append(out.Entries, viewOf(e))
	}
	return httpx.JSON(w, http.StatusOK, out)
}

// seen gives the entry of the path. One that the caller may not see is not found, like one that is not there.
func (s *Service) seen(r *http.Request) (domain.Entry, error) {
	e, found, err := s.Store.ByName(r.Context(), r.PathValue("name"))
	if err != nil {
		return e, err
	}
	if !found || !states.MaySee(credential.From(r.Context()), e) {
		return e, errs.New("not_found")
	}
	return e, nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) error {
	e, err := s.seen(r)
	if err != nil {
		return err
	}
	names, err := s.Store.Names(r.Context(), only(credential.From(r.Context())))
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, struct {
		view
		CloseNames []string `json:"close_names"`
	}{viewOf(e), slices.DeleteFunc(names, func(n string) bool { return !domain.Close(n, e.Name) })})
}

type changes struct {
	Titles   *domain.Titles  `json:"titles"`
	Keywords *[]string       `json:"keywords"`
	Owner    *string         `json:"owner"`
	Read     json.RawMessage `json:"read"`
}

func (s *Service) change(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	e, err := s.seen(r)
	if err != nil {
		return err
	}
	if !states.MayChange(c, e) {
		return errs.New("forbidden")
	}
	var in changes
	if err := httpx.Decode(r, &in, maxBody); err != nil {
		return err
	}
	var read domain.Read
	switch {
	case in.Titles == nil && in.Keywords == nil && in.Owner == nil && in.Read == nil:
		return errs.New("invalid_request")
	case in.Titles != nil && !in.Titles.Valid():
		return httpx.Invalid("titles")
	case in.Keywords != nil && !domain.ValidKeywords(*in.Keywords):
		return httpx.Invalid("keywords")
	case in.Owner != nil && !ids.Valid(*in.Owner, "usr"):
		return httpx.Invalid("owner")
	case in.Read != nil && json.Unmarshal(in.Read, &read) != nil:
		return httpx.Invalid("read")
	}
	for range tries {
		now, act, err := s.changed(ctx, c, e, in, read)
		if err != nil {
			return err
		}
		rows := s.Store
		if act != nil {
			rows = rows.For(*act)
		}
		var done bool
		e, done, err = rows.Change(ctx, now)
		if errors.Is(err, store.ErrUnconfirmed) {
			return s.Refuse(ctx, c)
		}
		if err != nil {
			return err
		}
		if done {
			s.tell(ctx, changed, actorOf(c), e)
			// Somebody may have changed the entry since, and taken it from the caller.
			if e.Revision > now.Revision+1 && !states.MaySee(c, e) {
				return errs.New("not_found")
			}
			return httpx.JSON(w, http.StatusOK, viewOf(e))
		}
		// Somebody was faster, so the rights are asked again of the entry as it is now.
		if !states.MaySee(c, e) {
			return errs.New("not_found")
		}
		if !states.MayChange(c, e) {
			return errs.New("forbidden")
		}
	}
	return errs.New("version_conflict")
}

// changed gives the entry as the caller wants it, or refuses. When more people are to see the entry, it gives the act too.
func (s *Service) changed(ctx context.Context, c credential.Caller, e domain.Entry, in changes, read domain.Read) (domain.Entry, *store.Act, error) {
	now := e
	var act *store.Act
	if in.Titles != nil {
		now.Titles = *in.Titles
	}
	if in.Keywords != nil {
		now.Keywords = *in.Keywords
	}
	if in.Owner != nil && *in.Owner != e.Owner {
		_, found, err := s.User(ctx, *in.Owner)
		if err != nil {
			return e, nil, err
		}
		if !found {
			return e, nil, errs.New("owner_unknown")
		}
		now.Owner = *in.Owner
	}
	if in.Read != nil {
		now.Read = read
		if read.Wider(e.Read) {
			if err := s.mayWiden(ctx, c, e); err != nil {
				return e, nil, err
			}
			a, err := s.Account(ctx, c)
			if err != nil {
				return e, nil, err
			}
			act = &a
		}
		if err := s.checkRead(ctx, c, read, e.Read); err != nil {
			return e, nil, err
		}
	}
	return now, act, nil
}

func actorOf(c credential.Caller) queue.Actor { return queue.Actor{Kind: c.Kind, ID: c.User} }

// tell publishes an event. The change stands, so a queue that does not answer is no error for the caller, and a
// caller who is gone keeps nobody from hearing of it.
func (s *Service) tell(ctx context.Context, subject string, by queue.Actor, e domain.Entry) {
	if err := s.Queue.Publish(context.WithoutCancel(ctx), subject, by, map[string]string{"entry": e.ID, "name": e.Name}); err != nil {
		logx.Event(ctx, "entries.not_announced", logx.ErrorKind("queue"), logx.ID(e.ID))
	}
}
