// Package app starts every service of Brokkr.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/install"
	"github.com/iRavenIO/odin/pkg/instance"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/migrate"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/sealer"
	"github.com/iRavenIO/odin/pkg/settings"
	"github.com/iRavenIO/odin/pkg/version"

	root "github.com/iRavenIO/brokkr"
	"github.com/iRavenIO/brokkr/internal/alerts"
	"github.com/iRavenIO/brokkr/internal/confirmed"
	"github.com/iRavenIO/brokkr/internal/entries"
	"github.com/iRavenIO/brokkr/internal/pass"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
	"github.com/iRavenIO/brokkr/internal/versions"
)

const (
	product = "brokkr"
	// Migrate is the command that brings the tables up to date.
	Migrate = "migrate"

	library = "library"
	sign    = "sign"

	checkEvery = 5 * time.Second
	passEvery  = time.Minute
	drainFor   = 5 * time.Second
	finishIn   = 25 * time.Second
)

// Services are the run modes of the program.
var Services = []string{library, sign}

// ErrRefused says that the installed release does not let this one start.
var ErrRefused = errors.New("the installed release refuses this one")

// The tenant names what the installation owns in the shared stores.
var tenantForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// boot holds the boot settings: what the program reads from its environment.
type boot struct {
	name                                       instance.Name
	baseURL, tenant, dbURL, cacheURL, queueURL string
	keyURL, keyRole, keyTokenFile              string
	httpAddr, internalAddr                     string
	proxies                                    int
	debug                                      bool
}

func readBoot(get func(string) string) (boot, error) {
	b := boot{
		keyTokenFile: get("ODIN_KEYSERVICE_TOKEN_FILE"),
		httpAddr:     ":8080",
		internalAddr: ":8081",
		proxies:      1,
		debug:        get("ODIN_LOG_LEVEL") == "debug",
	}
	var name string
	needed := map[string]*string{
		"ODIN_NAME":     &name,
		"ODIN_BASE_URL": &b.baseURL, "ODIN_TENANT_ID": &b.tenant, "ODIN_BROKKR_DB_URL": &b.dbURL,
		"ODIN_CACHE_URL": &b.cacheURL, "ODIN_QUEUE_URL": &b.queueURL, "ODIN_KEYSERVICE_URL": &b.keyURL,
	}
	if b.keyTokenFile == "" {
		needed["ODIN_KEYSERVICE_ROLE"] = &b.keyRole
	}
	var missing []string
	for name, to := range needed {
		if *to = get(name); *to == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return b, fmt.Errorf("missing boot settings: %s", strings.Join(missing, ", "))
	}
	var err error
	if b.name, err = instance.Parse(name); err != nil {
		return b, err
	}
	if !tenantForm.MatchString(b.tenant) {
		return b, errors.New("ODIN_TENANT_ID is not an id")
	}
	if v := get("ODIN_HTTP_ADDR"); v != "" {
		b.httpAddr = v
	}
	if v := get("ODIN_INTERNAL_ADDR"); v != "" {
		b.internalAddr = v
	}
	if v := get("ODIN_TRUSTED_PROXIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return b, errors.New("ODIN_TRUSTED_PROXIES is not a count")
		}
		b.proxies = n
	}
	return b, nil
}

type program struct {
	boot
	service  string
	db       *rq.DB
	cache    cache.Client
	queue    *queue.Conn
	sealer   *sealer.Sealer
	install  *install.Reader
	files    fs.FS
	settings *settings.Set
	objects  *objects
	// entries, checkers, pass and accounts are set by router, in the library.
	entries  *entries.Service
	checkers *alerts.Checkers
	pass     *pass.Pass
	accounts *confirmed.Service
}

// open makes the connections. The caller closes the program also when open fails.
func (p *program) open() (err error) {
	if p.db, err = rq.Open(p.dbURL); err != nil {
		return err
	}
	if p.cache, err = cache.Open(p.cacheURL, p.name); err != nil {
		return err
	}
	if p.queue, err = queue.Open(p.queueURL, p.tenant); err != nil {
		return err
	}
	if p.keyTokenFile != "" {
		p.sealer, err = sealer.OpenWithTokenFile(p.keyURL, p.keyTokenFile, p.name)
	} else {
		p.sealer, err = sealer.Open(p.keyURL, p.keyRole, p.name)
	}
	if err != nil {
		return err
	}
	p.settings = Settings().OpenWith(p.sealer)
	p.objects = p.newObjects()
	p.install = install.NewReader(p.cache, clock.System{})
	p.files = root.Migrations
	return nil
}

func (p *program) close() {
	if p.queue != nil {
		p.queue.Close()
	}
	if p.cache != nil {
		_ = p.cache.Close()
	}
}

// Run does what the first argument of the program names: a service until ctx ends, or `migrate`.
func Run(ctx context.Context, command string) error {
	b, err := readBoot(os.Getenv)
	if err != nil {
		return err
	}
	logx.Setup(os.Stdout, logx.Word(command), b.debug)
	p := &program{boot: b, service: command}
	defer p.close()
	if err := p.open(); err != nil {
		return err
	}
	state, err := p.install.State(ctx)
	if err != nil {
		return err
	}
	if err := version.CheckStart(state.Version, state.UpgradingTo); err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if command == Migrate {
		return p.migrate(ctx)
	}
	return p.serve(ctx)
}

// migrate makes the tables and the streams of the queue. What is there stays.
func (p *program) migrate(ctx context.Context) error {
	applied, err := migrate.RQLite(ctx, p.db, product, p.files)
	if err != nil {
		return err
	}
	logx.Event(ctx, "migrate.rqlite", logx.Count(len(applied)))
	return p.queue.EnsureStreams(ctx, product)
}

// tablesReady tells whether the migrations are applied and rqlite answers.
func (p *program) tablesReady(ctx context.Context) bool {
	behind, err := migrate.Behind(ctx, p.db, product, p.files)
	return err == nil && !behind && p.db.Ping(ctx) == nil
}

// keyOf names the key of the key service that a service opens. The one that reads uploaded archives never opens the key
// that signs.
func keyOf(service string) string {
	if service == sign {
		return "odin-brokkr-signing"
	}
	return "odin-brokkr-bundles"
}

// missing names the first thing that the service needs and does not have, or nothing when it is ready.
func (p *program) missing(ctx context.Context) logx.Word {
	ctx, cancel := context.WithTimeout(ctx, checkEvery)
	defer cancel()
	switch {
	case !p.settings.Ready():
		return "settings"
	case !p.tablesReady(ctx):
		return "tables"
	case p.cache.Ping(ctx) != nil:
		return "cache"
	case p.service == library && p.queue.Ping(ctx) != nil:
		return "queue"
	case p.service == library && p.objects.ping(ctx) != nil:
		return "object_store"
	}
	return p.missingKey(ctx)
}

// missingKey seals and opens a word with the key of the service.
func (p *program) missingKey(ctx context.Context) logx.Word {
	const word, place = "ready", "brokkr/readyz"
	sealed, err := p.sealer.Seal(ctx, keyOf(p.service), []byte(word), place)
	if err == nil {
		_, err = p.sealer.Open(ctx, keyOf(p.service), sealed, place)
	}
	switch {
	case errors.Is(err, sealer.ErrRefused):
		return "key_refused"
	case err != nil:
		return "key_service"
	}
	return ""
}

// bundles gives the object store that the settings name now.
func (p *program) bundles(ctx context.Context) (store.Objects, error) {
	s, err := p.objects.now(ctx)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// blocks is the same store, for the records of the blocks.
func (p *program) blocks(ctx context.Context) (store.BlockObjects, error) {
	s, err := p.objects.now(ctx)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (p *program) limits() versions.Limits {
	return versions.Limits{Files: int(p.settings.Int("brokkr.bundle.max_files")), Bytes: p.settings.Int("brokkr.bundle.max_mib") << 20,
		PerHour: int(p.settings.Int("brokkr.publish.per_hour"))}
}

// watch tells Odin of the settings that weaken the check, until ctx ends.
func (p *program) watch(ctx context.Context) {
	weakened := &alerts.Weakened{Queue: p.queue, On: p.settings.Bool}
	weakened.Watch(checkSelf, p.settings.OnChange)
	weakened.Watch(installUnchecked, p.settings.OnChange)
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		if p.settings.Ready() {
			weakened.Tell(ctx)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	// A setting that was on for a moment is told also when the service ends right after.
	if p.settings.Ready() {
		weakened.Tell(context.WithoutCancel(ctx))
	}
}

// nextPass is how long the next pass waits. Until there was a good one it comes soon, because what was blocked may be open
// until then.
func nextPass(good bool) time.Duration {
	if good {
		return passEvery
	}
	return checkEvery
}

// passes runs the pass at the start and every minute, until ctx ends.
func (p *program) passes(ctx context.Context) {
	good := false
	for wait := time.Duration(0); ; wait = nextPass(good) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if !p.settings.Ready() || !p.tablesReady(ctx) {
			continue
		}
		if err := p.pass.Run(ctx); err == nil {
			good = true
		} else if ctx.Err() == nil {
			logx.Event(ctx, "pass.failed", logx.ErrorKind("store"))
		}
	}
}

// router registers the routes of the service.
func (p *program) router() *authz.Router {
	verifier := credential.NewVerifier(credential.Config{BaseURL: p.baseURL, Tenant: p.tenant}, p.cache, clock.System{})
	rt := authz.NewRouter(authz.Deps{
		Limits:       httpx.Limits{Product: product, Cache: p.cache, Clock: clock.System{}, Proxies: p.proxies},
		BaseURL:      p.baseURL,
		InstallState: p.install.Phase,
		Verifier:     verifier,
	})
	if p.service == library {
		rows, versionRows := &store.Entries{DB: p.db, Tenant: p.tenant, Clock: clock.System{}}, &store.Versions{DB: p.db, Tenant: p.tenant, Clock: clock.System{}}
		checks := states.Checks{Self: func() bool { return p.settings.Bool(checkSelf) }, Clock: clock.System{}, SignedIn: states.SignedIn}
		p.accounts = &confirmed.Service{Store: &store.Confirmed{DB: p.db, Tenant: p.tenant, Clock: clock.System{}}, Queue: p.queue, Clock: clock.System{},
			Fresh: checks.Fresh, User: func(ctx context.Context, id string) (credential.Published, bool, error) {
				// The router's verifier remembers a record for some seconds. Here an old one would let an ended right stand.
				return credential.NewVerifier(credential.Config{BaseURL: p.baseURL, Tenant: p.tenant}, p.cache, clock.System{}).Published(ctx, id)
			}}
		p.accounts.Routes(rt)
		p.entries = &entries.Service{Account: p.accounts.Account, Refuse: p.accounts.Refuse,
			Store: rows, Versions: versionRows, Cache: p.cache, Queue: p.queue, User: verifier.Published,
			MayCheck: checks.MayCheck}
		p.entries.Routes(rt)
		blocks := &store.Blocks{Objects: p.blocks, Sealer: p.sealer, Key: keyOf(library), Tenant: p.tenant}
		published := &versions.Service{Entries: rows, Store: versionRows, Blocks: blocks, MayWithdraw: states.MayWithdraw,
			Account: p.accounts.Account, Refuse: p.accounts.Refuse,
			Bundles: &store.Bundles{Objects: p.bundles, Sealer: p.sealer, Key: keyOf(library), Tenant: p.tenant},
			Cache:   p.cache, Queue: p.queue, Clock: clock.System{}, Limits: p.limits, MayCheck: checks.MayCheck,
			Unchecked: func() bool { return p.settings.Bool(installUnchecked) }}
		published.Routes(rt)
		p.checkers = &alerts.Checkers{Queue: p.queue, Cache: p.cache}
		forged := &alerts.State{Queue: p.queue, Key: "brokkr.block.forged", Severity: "critical"}
		many := &alerts.State{Queue: p.queue, Key: "brokkr.blocked.many", Severity: "warning"}
		p.pass = &pass.Pass{Versions: versionRows, Blocks: blocks,
			Block: func(ctx context.Context, b store.Block) error {
				return published.Block(ctx, b, queue.Actor{Kind: credential.Internal})
			},
			Forged: func(ctx context.Context, on bool) { forged.Say(ctx, on, nil) },
			Many:   func(ctx context.Context, on bool) { many.Say(ctx, on, nil) }}
	}
	return rt
}

// health adds the two health routes to the internal port.
func health(next http.Handler, ready func() bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", next)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

// serve answers on both ports until ctx ends, then drains.
func (p *program) serve(ctx context.Context) error {
	// Background work outlives ctx: it is stopped only after the running requests have ended.
	background, stopBackground := context.WithCancel(context.WithoutCancel(ctx))
	var work sync.WaitGroup
	defer func() {
		stopBackground()
		work.Wait()
	}()
	if err := p.settings.Start(background, p.cache, p.queue); err != nil {
		return err
	}
	id := ids.New("cpy")
	var ready, stopping atomic.Bool
	work.Go(func() {
		// An upgrade counts this copy only while it is ready.
		version.Report(background, p.cache, product, p.service, id, func() bool { return ready.Load() && !stopping.Load() })
	})

	last := logx.Word("not checked")
	check := func() {
		missing := p.missing(ctx)
		ready.Store(missing == "")
		switch {
		case missing == last || ctx.Err() != nil:
			return
		case missing == "":
			logx.Event(ctx, "service.ready")
		default:
			logx.Event(ctx, "service.not_ready", logx.Code(missing))
		}
		last = missing
	}
	rt := p.router()
	metrics := &httpx.Metrics{}
	internal := http.NewServeMux()
	internal.Handle("/", metrics.Count(rt.Internal()))
	internal.Handle("GET /metrics", metrics)
	failed := make(chan error, 5)
	if p.service == library {
		work.Go(func() {
			err := p.queue.Consume(background, "EVENTS", "brokkr-library-groups", []string{entries.GroupDeleted}, p.entries.Forget)
			if background.Err() == nil {
				failed <- err
			}
		})
	}
	if p.service == library {
		work.Go(func() {
			err := p.queue.Consume(background, "EVENTS", "brokkr-library-checkers", []string{alerts.RoleChanged, alerts.IdentityJoined}, p.checkers.Hear)
			if background.Err() == nil {
				failed <- err
			}
		})
		work.Go(func() {
			err := p.queue.Consume(background, "EVENTS", "brokkr-library-accounts", confirmed.Subjects, p.accounts.Hear)
			if background.Err() == nil {
				failed <- err
			}
		})
		work.Go(func() { p.watch(background) })
		work.Go(func() { p.passes(background) })
		if copies, ok := p.cache.(cache.Registry); ok {
			work.Go(func() { (&heimdall{cache: copies}).watch(background) })
		}
	}
	var servers []*http.Server
	defer func() {
		for _, s := range servers {
			_ = s.Close()
		}
	}()
	listen := func(address string, h http.Handler) error {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
		servers = append(servers, s)
		work.Go(func() {
			if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		})
		return nil
	}
	if err := listen(p.httpAddr, metrics.Count(rt.Public())); err != nil {
		return err
	}
	if err := listen(p.internalAddr, health(internal, func() bool { return ready.Load() && !stopping.Load() })); err != nil {
		return err
	}

	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for check(); ctx.Err() == nil; {
		select {
		case <-tick.C:
			check()
		case err := <-failed:
			return err
		case <-ctx.Done():
		}
	}

	stopping.Store(true)
	<-time.After(drainFor) // the entry stops sending requests here once /readyz fails
	end, cancel := context.WithTimeout(background, finishIn)
	defer cancel()
	ended := make([]error, len(servers))
	var closing sync.WaitGroup
	for i, s := range servers {
		closing.Go(func() { ended[i] = s.Shutdown(end) })
	}
	closing.Wait()
	return errors.Join(ended...)
}
