// Package versions has the routes that publish a version and give it back.
package versions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/kinds"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	offered = "odin.brokkr.version.offered"

	// arriveIn is how long a bundle may take to arrive.
	arriveIn = 5 * time.Minute
	// around is what the archive may be larger than its files, when it is read before anything looks at it.
	around = 16 << 20
	// mostBytes is the highest value that the setting for the bytes takes.
	mostBytes = 64 << 20
)

func init() {
	errs.Register("bundle_invalid", 422, "The bundle breaks a rule.")
	errs.Register("bundle_too_large", 413, "The bundle is larger than this installation takes.")
	errs.Register("kind_unknown", 422, "This release of Brokkr takes no bundles for an entry of this kind.")
	errs.Register("too_many_versions", 409, "The entry takes no more than 1,000 versions.")
	errs.Register("publish_busy", 503, "Other bundles are being read. Try again shortly.")
}

// Limits are the settings that bound a publish.
type Limits struct {
	Files, PerHour int
	Bytes          int64
}

// Service holds what the routes work with.
type Service struct {
	Entries *store.Entries
	Store   *store.Versions
	Bundles *store.Bundles
	Blocks  *store.Blocks
	Cache   cache.Client
	Queue   queue.Publisher
	Clock   clock.Clock
	Limits  func() Limits
	// Unchecked is the setting that hands out versions which nobody has checked.
	Unchecked func() bool
	// MayCheck refuses a caller who may not give this version to other people.
	MayCheck func(credential.Caller, domain.Version) (self bool, err error)
	// Account gives the act of a caller whose account the owner confirmed, or refuses. Refuse is the answer when the account
	// stopped to be confirmed before the write.
	Account func(context.Context, credential.Caller) (store.Act, error)
	Refuse  func(context.Context, credential.Caller) error
	// MayWithdraw refuses a caller who may not withdraw this version.
	MayWithdraw func(credential.Caller, domain.Version) error

	gate *gate
}

// Routes registers the routes. As with the entries, each handler asks for the rights itself.
func (s *Service) Routes(rt *authz.Router) {
	s.gate = newGate()
	rule := authz.Rule{AllowUser: true}
	rt.Handle("POST /brokkr/v1/entries/{name}/versions", s.publish, rule, httpx.Idempotent(), httpx.CountBody(s.early),
		httpx.Body(mostBytes+around))
	rt.Handle("GET /brokkr/v1/entries/{name}/versions/{number}", s.get, rule)
	rt.Handle("GET /brokkr/v1/entries/{name}/versions/{number}/changes", s.changes, rule)
	rt.Handle("POST /brokkr/v1/entries/{name}/versions/{number}/check", s.check, rule)
	rt.Handle("POST /brokkr/v1/entries/{name}/versions/{number}/withdraw", s.withdraw, rule)
	rt.Handle("POST /brokkr/v1/entries/{name}/versions/{number}/block", s.block, rule)
	rt.Handle("POST /brokkr/v1/entries/{name}/current", s.choose, rule)
	rt.Handle("GET /brokkr/v1/bundles/{digest}", s.bundle, rule)
	rt.Handle("GET /brokkr/v1/bundles/{digest}/files/{path...}", s.file, rule)
}

type inside struct{}

// early reads the body of a request with an Idempotency-Key, which is read before the handler runs. So the rights, the
// count and the place are asked for here, and the handler finds them done.
func (s *Service) early(w http.ResponseWriter, r *http.Request, _ int64) ([]byte, *http.Request, func(), error) {
	c := credential.From(r.Context())
	if err := states.MayMake(c); err != nil {
		return nil, nil, nil, err
	}
	if err := s.count(r.Context(), c.User); err != nil {
		return nil, nil, nil, err
	}
	leave, err := s.gate.enter(r.Context(), c.User)
	if err != nil {
		return nil, nil, nil, err
	}
	most := s.Limits().Bytes + around
	arrived := arrive(w)
	body, err := io.ReadAll(io.LimitReader(r.Body, most+1))
	arrived()
	switch {
	case err != nil:
		err = errs.New("invalid_request")
	case int64(len(body)) > most:
		err = errs.New("bundle_too_large", map[string]any{"rule": bundle.TooManyBytes})
	}
	if err != nil {
		leave()
		return nil, nil, nil, err
	}
	return body, r.WithContext(context.WithValue(r.Context(), inside{}, true)), leave, nil
}

// arrive bounds how long the body may take, until the function it gives is called.
func arrive(w http.ResponseWriter) func() {
	c := http.NewResponseController(w)
	if c.SetReadDeadline(time.Now().Add(arriveIn)) != nil {
		return func() {}
	}
	return func() { _ = c.SetReadDeadline(time.Time{}) }
}

func (s *Service) publish(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	if err := states.MayMake(c); err != nil {
		return err
	}
	early := ctx.Value(inside{}) != nil
	if !early {
		if err := s.count(ctx, c.User); err != nil {
			return err
		}
	}
	e, found, err := s.Entries.ByName(ctx, r.PathValue("name"))
	if err != nil {
		return err
	}
	if !found {
		return errs.New("not_found")
	}
	if err := states.MayPublish(c, e); err != nil {
		return err
	}
	act, err := s.Account(ctx, c)
	if err != nil {
		return err
	}
	label, origin, err := said(r)
	if err != nil {
		return err
	}
	kind, ok := kinds.For(e.Kind)
	if !ok {
		return errs.New("kind_unknown", map[string]any{"kind": e.Kind})
	}
	if !early {
		leave, err := s.gate.enter(ctx, c.User)
		if err != nil {
			return err
		}
		defer leave()
	}
	limits := s.Limits()
	arrived := arrive(w)
	files, list, err := bundle.Read(r.Body, bundle.Bounds{Files: limits.Files, Bytes: limits.Bytes})
	arrived()
	if err != nil {
		return refused(err)
	}
	digest := bundle.Digest(list)
	same, found, err := s.Store.ByDigest(ctx, e.ID, digest)
	if err != nil {
		return err
	}
	if found {
		return answer(w, http.StatusOK, e, same)
	}
	v, err := look(kind, files, e.Name)
	if err != nil {
		return refused(err)
	}
	v.ID, v.EntryID, v.Publisher, v.Label, v.Origin = ids.New("bkv"), e.ID, c.User, label, origin
	v.List, v.Digest = string(list), digest
	v, fresh, err := s.offer(ctx, act, v, files)
	if errors.Is(err, store.ErrUnconfirmed) {
		return s.Refuse(ctx, c)
	}
	if err != nil {
		return err
	}
	if !fresh {
		return answer(w, http.StatusOK, e, v)
	}
	s.tell(ctx, offered, c, e, v)
	s.tellCurrent(ctx, c, e, v)
	return answer(w, http.StatusCreated, e, v)
}

func answer(w http.ResponseWriter, status int, e domain.Entry, v domain.Version) error {
	w.Header().Set("Location", "/brokkr/v1/entries/"+e.Name+"/versions/"+strconv.FormatInt(v.Number, 10))
	return httpx.JSON(w, status, viewOf(e, v))
}

// said reads what the publisher says about the version. Nobody looked whether it is true.
func said(r *http.Request) (label string, origin domain.Origin, err error) {
	q := r.URL.Query()
	label, origin = q.Get("label"), domain.Upload
	if !domain.ValidLabel(label) {
		return "", origin, httpx.Invalid("label")
	}
	if !q.Has("origin") {
		return label, origin, nil
	}
	origin = domain.Origin{}
	in := json.NewDecoder(bytes.NewReader([]byte(q.Get("origin"))))
	in.DisallowUnknownFields()
	if in.Decode(&origin) != nil || in.Decode(new(any)) != io.EOF || !origin.ValidGit() {
		return "", origin, httpx.Invalid("origin")
	}
	return label, origin, nil
}

// count counts the tries of a person in an hour, the refused ones too, because each is work.
func (s *Service) count(ctx context.Context, user string) error {
	now := s.Clock.Now().Unix()
	n, err := s.Cache.Incr(ctx, cache.Key("brokkr", "publishes", user, strconv.FormatInt(now/3600, 10)), 2*time.Hour)
	if err != nil {
		return err
	}
	if n > int64(s.Limits().PerHour) {
		return errs.New("rate_limited", map[string]any{"retry_after": int(3600 - now%3600)})
	}
	return nil
}

// look does the checks of the kind and computes the facts.
func look(kind kinds.Kind, files []bundle.File, name string) (domain.Version, error) {
	v := domain.Version{Files: len(files)}
	if err := kind.Validate(files, ""); err != nil {
		return v, err
	}
	given, err := kind.GivenName(files, "")
	if err != nil {
		return v, err
	}
	if given != name {
		return v, &kinds.Refusal{Rule: "name_differs", Field: "name"}
	}
	if v.AgentDescription, err = kind.Description(files, ""); err != nil {
		return v, err
	}
	facts, err := kind.Facts(files, "")
	if err != nil {
		return v, err
	}
	for _, f := range files {
		v.Bytes += int64(len(f.Content))
	}
	v.Facts, err = json.Marshal(facts)
	return v, err
}

// refused tells the publisher which rule the bundle breaks, and where.
func refused(err error) error {
	var form *bundle.Refusal
	if errors.As(err, &form) {
		code := "bundle_invalid"
		if form.Rule == bundle.TooManyFiles || form.Rule == bundle.TooManyBytes {
			code = "bundle_too_large"
		}
		return errs.New(code, map[string]any{"path": form.Path, "rule": form.Rule})
	}
	var kind *kinds.Refusal
	if errors.As(err, &kind) {
		return errs.New("bundle_invalid", map[string]any{"path": kind.Path, "rule": kind.Rule, "field": kind.Field, "text": kind.Error()})
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return errs.New("invalid_request")
}

// offer keeps the files, and then the row that names them: a row never names files that are not there.
func (s *Service) offer(ctx context.Context, act store.Act, v domain.Version, files []bundle.File) (domain.Version, bool, error) {
	full, err := s.Store.Full(ctx, v.EntryID)
	if err != nil {
		return v, false, err
	}
	if full {
		return v, false, errs.New("too_many_versions")
	}
	count, blocked, err := s.Store.Blocked(ctx, v.Digest)
	if err == nil && !blocked {
		// The record counts from the first moment, also when the database does not know of it.
		blocked, err = s.Blocks.Has(ctx, v.Digest)
	}
	switch {
	case err != nil:
		return v, false, err
	case blocked:
		return v, false, errs.New("version_blocked")
	case count >= domain.MaxBlocked:
		return v, false, errs.New("too_many_blocked")
	}
	if err := s.Bundles.Put(ctx, v.Digest, files); err != nil {
		return v, false, err
	}
	v, fresh, err := s.Store.For(act).Add(ctx, v, s.Unchecked())
	switch {
	case errors.Is(err, store.ErrManyVersions):
		err = errs.New("too_many_versions")
	case errors.Is(err, store.ErrBlocked):
		err = errs.New("version_blocked")
	}
	return v, fresh, err
}
