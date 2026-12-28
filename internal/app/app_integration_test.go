//go:build integration

// The tests that need tables are all in this package and run one after the other, because the names of the tables are
// fixed. A test that finds such tables in the stack does not run, so nothing that was there before is changed.
package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/sealer"
	"github.com/iRavenIO/odin/pkg/testkit"
	"github.com/iRavenIO/odin/pkg/version"
)

type setup struct {
	stack   *testkit.Env
	db      *rq.DB
	cache   cache.Client
	program string
	env     []string
	// more are settings beside those of the object store.
	more map[string]any
}

// prepare builds the program and gives it an empty database. The tables and the entries that the test sets are removed
// at the end, also when it fails. The streams of the queue stay.
func prepare(t *testing.T) *setup {
	t.Helper()
	stack := testkit.Stack(t)
	s := &setup{stack: stack, cache: stack.Cache(), program: filepath.Join(t.TempDir(), "brokkr")}
	var err error
	s.db, err = rq.Open(stack.Var("ODIN_BROKKR_DB_URL"))
	require.NoError(t, err)
	s.ownTables(t, "brokkr")
	s.keepEntry(t, cache.Key("odin", "install"), map[string]any{"v": 1, "state": "installed", "version": "0.0.0",
		"upgrading_to": "", "tenant": stack.Tenant})
	build(t, s.program, "../..", "./cmd/brokkr")
	s.env = append(os.Environ(), "ODIN_NAME="+stack.Name().String(), "ODIN_TENANT_ID="+stack.Tenant)
	for _, name := range []string{"ODIN_BASE_URL", "ODIN_BROKKR_DB_URL", "ODIN_ODIN_DB_URL", "ODIN_CACHE_URL", "ODIN_QUEUE_URL",
		"ODIN_KEYSERVICE_URL"} {
		s.env = append(s.env, name+"="+stack.Var(name))
	}
	return s
}

// build makes a program with the race detector: one that touches one thing from two sides at once fails here, and not
// some day.
func build(t *testing.T, program, folder, from string) {
	t.Helper()
	out, err := exec.Command("go", "build", "-C", folder, "-race", "-o", program, from).CombinedOutput()
	require.NoError(t, err, string(out))
}

// tables names the tables of a product.
func (s *setup) tables(t *testing.T, product string) []string {
	t.Helper()
	rows, err := s.db.Query(context.Background(), rq.Strong, rq.Stmt{
		SQL: `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE ? ESCAPE '\' ORDER BY name`, Args: []any{product + `\_%`}})
	require.NoError(t, err)
	var out []string
	for rows.Next() {
		var v string
		require.NoError(t, rows.Scan(&v))
		out = append(out, v)
	}
	return out
}

func (s *setup) ownTables(t *testing.T, product string) {
	t.Helper()
	if found := s.tables(t, product); len(found) != 0 {
		t.Skipf("NOT RUN: the stack already holds %d tables of %s", len(found), product)
	}
	t.Cleanup(func() {
		var drop []rq.Stmt
		for _, name := range s.tables(t, product) {
			drop = append(drop, rq.Stmt{SQL: "DROP TABLE " + name})
		}
		if len(drop) > 0 {
			_, err := s.db.Exec(context.Background(), drop...)
			require.NoError(t, err)
		}
	})
}

// keepEntry writes a shared entry, or removes it when v is nil. At the end it puts the one before back with its time to
// live.
func (s *setup) keepEntry(t *testing.T, key string, v any) {
	t.Helper()
	ctx := context.Background()
	was, found, err := s.cache.Get(ctx, key)
	require.NoError(t, err)
	got, err := s.cache.Run(ctx, cache.NewScript("return redis.call('PTTL', KEYS[1])"), []string{key})
	require.NoError(t, err)
	left, ok := got.(int64)
	require.True(t, ok, "the time to live cannot be read")
	t.Cleanup(func() {
		if found {
			require.NoError(t, s.cache.Set(ctx, key, was, time.Duration(max(left, 0))*time.Millisecond))
		} else {
			require.NoError(t, s.cache.Del(ctx, key))
		}
	})
	if v == nil {
		require.NoError(t, s.cache.Del(ctx, key))
		return
	}
	b, err := json.Marshal(v)
	require.NoError(t, err)
	require.NoError(t, s.cache.Set(ctx, key, string(b), 0))
}

// publish stands in for Odin's config service: it publishes the settings of the object store at the address.
func (s *setup) publish(t *testing.T, endpoint string) {
	t.Helper()
	seal, err := sealer.OpenWithTokenFile(s.stack.Var("ODIN_KEYSERVICE_URL"), s.stack.KeyServiceTokenFile(), s.stack.Name())
	require.NoError(t, err)
	value := func(v any) map[string]any { return map[string]any{"value": v, "version": 1} }
	values := map[string]any{objectStore + "path_style": value(true), objectStore + "endpoint": value(endpoint)}
	for name, from := range map[string]string{"region": "DEV_OBJECT_STORE_REGION", "bucket": "DEV_OBJECT_STORE_BUCKET",
		"access_key": "DEV_OBJECT_STORE_ACCESS_KEY"} {
		values[objectStore+name] = value(s.stack.Var(from))
	}
	for name, v := range s.more {
		values[name] = value(v)
	}
	const secret = objectStore + "secret_key"
	sealed, err := seal.Seal(context.Background(), "odin-brokkr-settings", []byte(s.stack.Var("DEV_OBJECT_STORE_SECRET_KEY")), "settings/"+secret)
	require.NoError(t, err)
	values[secret] = value(map[string]string{"sealed": sealed})
	s.keepEntry(t, cache.Key("odin", "settings", product), map[string]any{"v": 1, "values": values})
}

// tokenOf is the file with the token that has the rights of the service, and no more.
func (s *setup) tokenOf(service string) string {
	name := s.stack.Var("DEV_BROKKR_" + strings.ToUpper(service) + "_TOKEN_FILE")
	return filepath.Join(s.odin(), name)
}

// odin is the folder of the odin whose stack this is.
func (s *setup) odin() string { return filepath.Dir(filepath.Dir(s.stack.KeyServiceTokenFile())) }

func (s *setup) migrate(t *testing.T) string {
	t.Helper()
	cmd := exec.Command(s.program, Migrate)
	cmd.Env = append(slices.Clone(s.env), "ODIN_KEYSERVICE_TOKEN_FILE="+s.tokenOf(library))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

// running is a service that was started. Its log is read line by line, so that nothing is waited for by the clock.
type running struct {
	t                *testing.T
	cmd              *exec.Cmd
	lines            *bufio.Scanner
	log              strings.Builder
	faults           bytes.Buffer
	public, internal string
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func (s *setup) start(t *testing.T, service, tokenFile string) *running {
	t.Helper()
	r := &running{t: t, public: freeAddress(t), internal: freeAddress(t), cmd: exec.Command(s.program, service)}
	r.cmd.Env = append(slices.Clone(s.env), "ODIN_KEYSERVICE_TOKEN_FILE="+tokenFile, "ODIN_LOG_LEVEL=debug",
		"ODIN_HTTP_ADDR="+r.public, "ODIN_INTERNAL_ADDR="+r.internal)
	pipe, err := r.cmd.StdoutPipe()
	require.NoError(t, err)
	r.lines, r.cmd.Stderr = bufio.NewScanner(pipe), &r.faults
	require.NoError(t, r.cmd.Start())
	t.Cleanup(func() {
		_ = r.cmd.Process.Kill()
		_ = r.cmd.Wait()
	})
	return r
}

// await reads the log up to a line that holds every word.
func (r *running) await(words ...string) {
	r.t.Helper()
	for {
		require.True(r.t, r.lines.Scan(), "the service ended:\n%s", r.log.String())
		r.log.WriteString(r.lines.Text() + "\n")
		r.t.Log(r.lines.Text())
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(r.lines.Text(), `"`+w+`"`) }) {
			return
		}
	}
}

// stop asks the service to end and gives everything it wrote.
func (r *running) stop() string {
	r.t.Helper()
	require.NoError(r.t, r.cmd.Process.Signal(syscall.SIGTERM))
	for r.lines.Scan() {
		r.log.WriteString(r.lines.Text() + "\n")
		r.t.Log(r.lines.Text())
	}
	require.NoError(r.t, r.cmd.Wait(), "%s", r.log.String())
	return r.log.String() + r.faults.String()
}

func ask(t *testing.T, method, url, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, b
}

func (r *running) status(path string) int {
	r.t.Helper()
	status, _ := ask(r.t, http.MethodGet, "http://"+r.internal+path, "", "")
	return status
}

// secrets are what no log may hold.
func (s *setup) secrets(t *testing.T) []string {
	t.Helper()
	out := []string{s.stack.Var("DEV_OBJECT_STORE_SECRET_KEY")}
	for _, file := range []string{s.stack.KeyServiceTokenFile(), s.tokenOf(library), s.tokenOf(sign)} {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		out = append(out, strings.TrimSpace(string(b)))
	}
	return out
}

func TestMigrate_ASecondRunChangesNothing(t *testing.T) {
	s := prepare(t)
	log := s.migrate(t)
	tables := s.tables(t, product)
	require.Contains(t, tables, "brokkr_schema_migration")
	log += s.migrate(t)
	require.Equal(t, tables, s.tables(t, product))
	testkit.AssertNoSecrets(t, []byte(log), s.secrets(t)...)
}

func TestServices_StartReadyAndStopOnSIGTERM(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	s.publish(t, s.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	for _, service := range Services {
		t.Run(service, func(t *testing.T) {
			r := s.start(t, service, s.tokenOf(service))
			r.await("service.ready")
			for path, want := range map[string]int{"/healthz": 200, "/readyz": 200, "/metrics": 200} {
				require.Equal(t, want, r.status(path), path)
			}
			const token, body = "odk_not_a_real_key", "what a caller sent"
			for _, path := range []string{"/readyz", "/healthz", "/brokkr/v1/nothing"} {
				status, _ := ask(t, http.MethodPost, "http://"+r.public+path, token, body)
				require.Equal(t, 404, status, path)
			}
			testkit.AssertNoSecrets(t, []byte(r.stop()), append(s.secrets(t), token, body)...)
		})
	}
}

func TestReady_BesideAnOldHeimdall(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	s.publish(t, s.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	copies, ok := s.stack.Cache().(cache.Registry)
	require.True(t, ok)
	now, err := copies.Time(t.Context())
	require.NoError(t, err)
	// The entry is of a later time, so that it still counts when the start is slow.
	b, err := json.Marshal(version.Entry{Release: "0.6.0", Ready: true, At: now.Add(time.Hour).UnixMilli()})
	require.NoError(t, err)
	field := "heimdall:identity:" + ids.New("cpy")
	require.NoError(t, copies.HSet(t.Context(), version.ServicesKey(), field, string(b)))
	t.Cleanup(func() { require.NoError(t, copies.HDel(context.Background(), version.ServicesKey(), field)) })

	r := s.start(t, library, s.tokenOf(library))
	r.await("heimdall.too_old", "0.6.0 found, 0.7.0 needed")
	// The two lines come in any order.
	if !strings.Contains(r.log.String(), `"service.ready"`) {
		r.await("service.ready")
	}
	require.Equal(t, 200, r.status("/readyz"))
}

func TestReady_OnlyLibraryNeedsTheObjectStore(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	endpoint := s.stack.Var("DEV_OBJECT_STORE_ENDPOINT")
	way := testkit.NewRelay(t, endpoint)
	way.Down()
	s.publish(t, way.URL(endpoint))

	keeper := s.start(t, sign, s.tokenOf(sign))
	keeper.await("service.ready")
	require.Equal(t, 200, keeper.status("/readyz"))
	shelf := s.start(t, library, s.tokenOf(library))
	shelf.await("service.not_ready", "object_store")
	require.Equal(t, 503, shelf.status("/readyz"))
	require.Equal(t, 200, shelf.status("/healthz"))
	require.Equal(t, 200, keeper.status("/readyz"))

	way.Up()
	shelf.await("service.ready")
	require.Equal(t, 200, shelf.status("/readyz"))
}

func TestReady_FollowsAChangedObjectStore(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	endpoint := s.stack.Var("DEV_OBJECT_STORE_ENDPOINT")
	s.publish(t, endpoint)
	r := s.start(t, library, s.tokenOf(library))
	r.await("service.ready")

	way := testkit.NewRelay(t, endpoint)
	way.Down()
	s.publish(t, way.URL(endpoint))
	require.NoError(t, s.stack.Queue().Publish(t.Context(), "odin.odin.resource.changed", queue.Actor{},
		map[string]string{"resource": "object_store"}))
	r.await("service.not_ready", "object_store")
}

func TestMissing_OnlyLibraryNeedsTheQueue(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	s.publish(t, s.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	way := testkit.NewRelay(t, s.stack.Var("ODIN_QUEUE_URL"))
	services := map[string]*program{}
	for _, service := range Services {
		env := map[string]string{"ODIN_QUEUE_URL": way.URL(s.stack.Var("ODIN_QUEUE_URL")), "ODIN_KEYSERVICE_TOKEN_FILE": s.tokenOf(service)}
		b, err := readBoot(func(name string) string {
			if v, ok := env[name]; ok {
				return v
			}
			for _, set := range s.env {
				if v, ok := strings.CutPrefix(set, name+"="); ok {
					env[name] = v
				}
			}
			return env[name]
		})
		require.NoError(t, err)
		p := &program{boot: b, service: service}
		t.Cleanup(p.close)
		require.NoError(t, p.open())
		require.NoError(t, p.settings.Start(t.Context(), p.cache, p.queue))
		require.Empty(t, p.missing(t.Context()), service)
		services[service] = p
	}
	way.Down()
	require.EqualValues(t, "queue", services[library].missing(t.Context()))
	require.Empty(t, services[sign].missing(t.Context()))
}

func TestReady_NoServiceOpensTheKeyOfTheOther(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	s.publish(t, s.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	for service, other := range map[string]string{sign: library, library: sign} {
		t.Run(service, func(t *testing.T) {
			r := s.start(t, service, s.tokenOf(other))
			r.await("service.not_ready", "key_refused")
			require.Equal(t, 503, r.status("/readyz"))
			require.NotContains(t, r.log.String(), "service.ready")
		})
	}
}

// Odin itself runs here, built from the odin whose stack this is.
func TestSettings_InOdinWithTheirWriters(t *testing.T) {
	s := prepare(t)
	s.ownTables(t, "odin")
	for _, name := range []string{"brand", "portal", "products"} {
		s.keepEntry(t, cache.Key("odin", name), nil)
	}
	s.keepEntry(t, cache.Key("odin", "lock", "publish"), nil)
	for _, name := range []string{"odin", product} {
		s.keepEntry(t, cache.Key("odin", "settings", name), nil)
		s.keepEntry(t, cache.Key("odin", "declared", name), nil)
	}
	issuer := testkit.NewIssuer(t, s.cache, clock.System{})
	s.env = append(s.env, "ODIN_BASE_URL="+issuer.Base, "ODIN_TENANT_ID="+issuer.Tenant)

	program := filepath.Join(t.TempDir(), "odin")
	build(t, program, s.odin(), "./cmd/odin")
	address := freeAddress(t)
	env := append(slices.Clone(s.env), "ODIN_KEYSERVICE_TOKEN_FILE="+s.stack.KeyServiceTokenFile(), "ODIN_HTTP_ADDR="+address,
		"ODIN_INTERNAL_ADDR="+freeAddress(t))
	migrate := exec.Command(program, "migrate")
	migrate.Env = env
	out, err := migrate.CombinedOutput()
	require.NoError(t, err, string(out))
	s.migrate(t)
	config := exec.Command(program, "config")
	config.Env = env
	var log bytes.Buffer
	config.Stdout, config.Stderr = &log, &log
	require.NoError(t, config.Start())

	// Brokkr is ready once Odin has taken its declaration and has published its settings.
	r := s.start(t, sign, s.tokenOf(sign))
	ended := make(chan struct{})
	go func() {
		_ = config.Wait()
		_ = r.cmd.Process.Kill() // so that a test whose Odin has ended does not wait for it
		close(ended)
	}()
	t.Cleanup(func() {
		_ = config.Process.Kill()
		<-ended
		if t.Failed() {
			t.Logf("odin wrote:\n%s", log.String())
		}
	})
	r.await("service.ready")

	owner, admin := issuer.Token(t, map[string]any{"role": "owner"}), issuer.Token(t, map[string]any{"role": "admin"})
	at := "http://" + address + "/odin/v1/settings"
	type setting struct {
		Name      string `json:"name"`
		Value     any    `json:"value"`
		Default   any    `json:"default"`
		WriteRole string `json:"write_role"`
	}
	status, body := ask(t, http.MethodGet, at+"?product="+product, admin, "")
	require.Equal(t, 200, status, string(body))
	var got struct {
		Settings []setting `json:"settings"`
	}
	require.NoError(t, json.Unmarshal(body, &got))
	require.ElementsMatch(t, []setting{
		{"brokkr.install.unchecked", false, false, "owner"},
		{"brokkr.check.self", false, false, "owner"},
		{"brokkr.index.hours", 72.0, 72.0, "admin"},
		{"brokkr.bundle.max_mib", 16.0, 16.0, "admin"},
		{"brokkr.bundle.max_files", 512.0, 512.0, "admin"},
		{"brokkr.publish.per_hour", 30.0, 30.0, "admin"},
	}, got.Settings)

	for _, name := range ownerOnly {
		status, body = ask(t, http.MethodPut, at+"/"+name, admin, `{"value":true,"if_version":0}`)
		require.Equal(t, 403, status, string(body))
		status, body = ask(t, http.MethodGet, at+"/"+name, admin, "")
		require.Equal(t, 200, status, string(body))
		var now setting
		require.NoError(t, json.Unmarshal(body, &now))
		require.Equal(t, false, now.Value, name)
		status, body = ask(t, http.MethodPut, at+"/"+name, owner, `{"value":true,"if_version":0}`)
		require.Equal(t, 200, status, string(body))
	}
	// The refusal is about these two settings, not about the caller.
	status, body = ask(t, http.MethodPut, at+"/brokkr.index.hours", admin, `{"value":24,"if_version":0}`)
	require.Equal(t, 200, status, string(body))
	testkit.AssertNoSecrets(t, []byte(r.stop()), append(s.secrets(t), owner, admin)...)
}
