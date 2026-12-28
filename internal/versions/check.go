package versions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/facts"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	checked = "odin.brokkr.version.checked"
	current = "odin.brokkr.version.current"

	maxBody = 8 << 10
)

func init() {
	errs.Register("fact_not_accepted", 409, "Some facts of this version have to be accepted by name.")
}

// seen gives an entry and one of its versions. What the caller may not read is not found.
func (s *Service) seen(r *http.Request, number int64) (domain.Entry, domain.Version, error) {
	ctx := r.Context()
	e, found, err := s.Entries.ByName(ctx, r.PathValue("name"))
	if err != nil {
		return e, domain.Version{}, err
	}
	if !found {
		return e, domain.Version{}, errs.New("not_found")
	}
	v, found, err := s.Store.ByNumber(ctx, e.ID, number)
	if err != nil {
		return e, v, err
	}
	if !found || !states.MayRead(credential.From(ctx), v) {
		return e, v, errs.New("not_found")
	}
	return e, v, nil
}

// numberOf reads a number as it is written in only one way.
func numberOf(text string) (int64, error) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != text {
		return 0, errs.New("not_found")
	}
	return n, nil
}

func (s *Service) check(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	number, err := numberOf(r.PathValue("number"))
	if err != nil {
		return err
	}
	e, v, err := s.seen(r, number)
	if err != nil {
		return err
	}
	self, err := s.MayCheck(c, v)
	if err != nil {
		return err
	}
	act, err := s.Account(ctx, c)
	if err != nil {
		return err
	}
	var in struct {
		Accept []string `json:"accept"`
	}
	if err := httpx.Decode(r, &in, maxBody); err != nil {
		return err
	}
	if v.State != domain.Offered {
		return errs.New("version_state", map[string]any{"state": v.State})
	}
	var f facts.Facts
	if err := json.Unmarshal(v.Facts, &f); err != nil {
		return err
	}
	needed := facts.NeedsWord(f)
	if slices.ContainsFunc(in.Accept, func(name string) bool { return !slices.Contains(needed, name) }) {
		return httpx.Invalid("accept")
	}
	if missing := slices.DeleteFunc(slices.Clone(needed), func(name string) bool { return slices.Contains(in.Accept, name) }); len(missing) > 0 {
		return errs.New("fact_not_accepted", map[string]any{"missing": missing})
	}
	v, err = s.Store.For(act).Check(ctx, v, c.User, self, needed)
	if errors.Is(err, store.ErrState) {
		return errs.New("version_state")
	}
	if errors.Is(err, store.ErrUnconfirmed) {
		return s.Refuse(ctx, c)
	}
	if err != nil {
		return err
	}
	s.tell(ctx, checked, c, e, v)
	s.tellCurrent(ctx, c, e, v)
	return httpx.JSON(w, http.StatusOK, viewOf(e, v))
}

// tellCurrent tells of a version that became the current one. e is the entry from before.
func (s *Service) tellCurrent(ctx context.Context, c credential.Caller, e domain.Entry, v domain.Version) {
	now, err := s.Entries.Current(context.WithoutCancel(ctx), e.ID)
	if err != nil {
		logx.Event(ctx, "versions.not_announced", logx.ErrorKind("store"), logx.ID(v.ID))
		return
	}
	if now != nil && *now == v.Number && (e.Current == nil || *e.Current != v.Number) {
		s.tell(ctx, current, c, e, v)
	}
}

// choose makes a version the current one, which is the only way back to an older one.
func (s *Service) choose(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	// Everybody else hears nothing of the entry, before anything is read.
	if !states.IsMember(c) && !states.IsGuest(c) {
		return errs.New("not_found")
	}
	var in struct {
		Version int64 `json:"version"`
	}
	if err := httpx.Decode(r, &in, maxBody); err != nil {
		return err
	}
	if in.Version < 1 {
		return httpx.Invalid("version")
	}
	e, v, err := s.seen(r, in.Version)
	if err != nil {
		return err
	}
	if _, err := s.MayCheck(c, v); err != nil {
		return err
	}
	act, err := s.Account(ctx, c)
	if err != nil {
		return err
	}
	from := []string{domain.Checked}
	if s.Unchecked() {
		from = append(from, domain.Offered)
	}
	now, stored, err := s.Entries.For(act).Choose(ctx, e, v.Number, from)
	switch {
	case errors.Is(err, store.ErrUnconfirmed):
		return s.Refuse(ctx, c)
	case err != nil:
		return err
	case stored:
		s.tell(ctx, current, c, e, v)
	case now.Current != nil && *now.Current == v.Number:
		// It was the current one already, or somebody else chose it at the same time and told of it.
	case now.Revision != e.Revision:
		return errs.New("version_conflict")
	default:
		return errs.New("version_state", map[string]any{"state": v.State})
	}
	return httpx.JSON(w, http.StatusOK, viewOf(e, v))
}

// tell publishes an event. The change stands, so a queue that does not answer is no error for the caller, and a caller who is
// gone keeps nobody from hearing of it.
func (s *Service) tell(ctx context.Context, subject string, c credential.Caller, e domain.Entry, v domain.Version) {
	data := map[string]any{"entry": e.ID, "name": e.Name, "number": v.Number, "digest": v.Digest}
	if err := s.Queue.Publish(context.WithoutCancel(ctx), subject, queue.Actor{Kind: c.Kind, ID: c.User}, data); err != nil {
		logx.Event(ctx, "versions.not_announced", logx.ErrorKind("queue"), logx.ID(v.ID))
	}
}
