//go:build integration

package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

const hooks = "hooks:\n  PreToolUse:\n    - matcher: Bash\n      hooks:\n        - type: command\n          command: ./look.sh\n"

func (l *shelf) step(p person, path, body string) (int, offer) {
	l.t.Helper()
	return l.offer(p, path, "", []byte(body))
}

func (l *shelf) current(p person, name string) *int {
	l.t.Helper()
	res, b := l.fetch(p, http.MethodGet, "/entries/"+name, "", nil)
	require.Equal(l.t, 200, res.StatusCode)
	var e struct {
		Current *int `json:"current"`
	}
	require.NoError(l.t, json.Unmarshal(b, &e))
	return e.Current
}

// next gives the next event of a version.
func next(t *testing.T, told chan queue.Message, kind string, number int) {
	t.Helper()
	select {
	case m := <-told:
		require.Equal(t, "brokkr.version."+kind, m.Type)
		var data map[string]any
		require.NoError(t, json.Unmarshal(m.Data, &data))
		require.Len(t, data, 4)
		require.InDelta(t, number, data["number"], 0)
	case <-time.After(time.Minute):
		require.Fail(t, "no event in a minute")
	}
}

// twice is a way to the database that sends each write two times, and does something in between.
func (s *setup) twice(t *testing.T, between func()) *rq.DB {
	t.Helper()
	address := strings.TrimRight(strings.Split(s.stack.Var("ODIN_BROKKR_DB_URL"), ",")[0], "/")
	way := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		send := func() (int, []byte) {
			req, err := http.NewRequest(r.Method, address+r.URL.RequestURI(), bytes.NewReader(body))
			if err != nil {
				t.Error(err)
				return 500, nil
			}
			req.Header = r.Header.Clone()
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return 500, nil
			}
			defer func() { _ = res.Body.Close() }()
			b, err := io.ReadAll(res.Body)
			if err != nil {
				t.Error(err)
			}
			return res.StatusCode, b
		}
		status, answer := send()
		if strings.HasPrefix(r.URL.Path, "/db/execute") {
			between()
			status, answer = send()
		}
		w.WriteHeader(status)
		_, _ = w.Write(answer)
	}))
	t.Cleanup(way.Close)
	db, err := rq.Open(way.URL)
	require.NoError(t, err)
	return db
}

func TestCheck_AWriteSentTwiceUndoesNothing(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	ctx := t.Context()
	entries := &store.Entries{DB: s.db, Tenant: s.stack.Tenant, Clock: clock.System{}}
	versions := &store.Versions{DB: s.db, Tenant: s.stack.Tenant, Clock: clock.System{}}
	_, err := entries.Add(ctx, domain.Entry{ID: "bke_1", Name: "forms", Kind: "skill", Owner: "usr_a", Titles: domain.Titles{"en": {Title: "x"}}})
	require.NoError(t, err)
	read := func() domain.Entry {
		e, found, err := entries.ByName(ctx, "forms")
		require.NoError(t, err)
		require.True(t, found)
		return e
	}
	choose := func(number int64) {
		now, _, err := entries.Choose(ctx, read(), number, []string{domain.Checked})
		require.NoError(t, err)
		require.Equal(t, number, *now.Current)
	}
	var all []domain.Version
	for _, digest := range []string{"a", "b", "c"} {
		v, fresh, err := versions.Add(ctx, domain.Version{ID: "bkv_" + digest, EntryID: "bke_1", Digest: digest, Facts: json.RawMessage("{}"),
			Origin: domain.Upload, Publisher: "usr_a"}, false)
		require.NoError(t, err)
		require.True(t, fresh)
		all = append(all, v)
	}
	for _, v := range all[:2] {
		_, err := versions.Check(ctx, v, "usr_b", false, nil)
		require.NoError(t, err)
	}
	require.Equal(t, int64(2), *read().Current)

	// Between the two, somebody goes back to version 1.
	again := &store.Versions{DB: s.twice(t, func() {
		require.Equal(t, int64(3), *read().Current)
		choose(1)
	}), Tenant: s.stack.Tenant, Clock: clock.System{}}
	v, err := again.Check(ctx, all[2], "usr_b", false, nil)
	require.NoError(t, err)
	require.Equal(t, domain.Checked, v.State)
	require.Equal(t, int64(1), *read().Current)

	twice := &store.Entries{DB: s.twice(t, func() { choose(3) }), Tenant: s.stack.Tenant, Clock: clock.System{}}
	now, stored, err := twice.Choose(ctx, read(), 2, []string{domain.Checked})
	require.NoError(t, err)
	require.True(t, stored)
	require.Equal(t, int64(3), *now.Current)
	// The one that is current, one that somebody was faster than, and one in another state.
	now, stored, err = entries.Choose(ctx, now, 3, []string{domain.Checked})
	require.NoError(t, err)
	require.False(t, stored)
	old := now
	choose(1)
	now, stored, err = entries.Choose(ctx, old, 2, []string{domain.Checked})
	require.NoError(t, err)
	require.False(t, stored)
	require.Equal(t, int64(1), *now.Current)
	require.NotEqual(t, old.Revision, now.Revision)
	same, stored, err := entries.Choose(ctx, now, 2, []string{domain.Offered})
	require.NoError(t, err)
	require.False(t, stored)
	require.Equal(t, now, same)

	// The last version that the entry takes, with the setting that makes it current at once.
	_, err = s.db.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_version (id, entry_id, number, digest, files, bytes, label, agent_description, file_list, facts," +
		" origin, state, publisher, offered_at, tenant_id) WITH RECURSIVE n(i) AS (SELECT 4 UNION ALL SELECT i + 1 FROM n WHERE i < ?)" +
		" SELECT 'bkv_' || i, 'bke_1', i, 'd' || i, 1, 1, '', '', '', '{}', '{}', 'offered', 'usr_a', 0, ? FROM n",
		Args: []any{domain.MaxVersions - 1, s.stack.Tenant}})
	require.NoError(t, err)
	last := &store.Versions{DB: s.twice(t, func() {
		require.Equal(t, int64(domain.MaxVersions), *read().Current)
		choose(1)
	}), Tenant: s.stack.Tenant, Clock: clock.System{}}
	offered := domain.Version{ID: "bkv_last", EntryID: "bke_1", Digest: "last", Facts: json.RawMessage("{}"), Origin: domain.Upload, Publisher: "usr_a"}
	v, fresh, err := last.Add(ctx, offered, true)
	require.NoError(t, err)
	require.True(t, fresh)
	require.Equal(t, int64(domain.MaxVersions), v.Number)
	require.Equal(t, int64(1), *read().Current)
	offered.ID, offered.Digest = "bkv_beyond", "beyond"
	_, _, err = versions.Add(ctx, offered, true)
	require.ErrorIs(t, err, store.ErrManyVersions)
	require.Equal(t, int64(1), *read().Current)
}

func TestChange_AWriteSentTwiceUndoesNothing(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	ctx := t.Context()
	entries := &store.Entries{DB: s.db, Tenant: s.stack.Tenant, Clock: clock.System{}}
	group := ids.New("grp")
	_, err := entries.Add(ctx, domain.Entry{ID: "bke_1", Name: "forms", Kind: "skill", Owner: "usr_a", Titles: domain.Titles{"en": {Title: "x"}},
		Read: domain.Read{Groups: []string{group}}})
	require.NoError(t, err)
	read := func() domain.Entry {
		e, found, err := entries.ByName(ctx, "forms")
		require.NoError(t, err)
		require.True(t, found)
		return e
	}
	write := func(at *store.Entries, e domain.Entry, word string) (domain.Entry, bool) {
		e.Keywords = []string{word}
		now, done, err := at.Change(ctx, e)
		require.NoError(t, err)
		return now, done
	}
	notes := func(where string, args ...any) (n int64) {
		require.NoError(t, s.db.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_entry_change WHERE " + where, Args: args}, &n))
		return n
	}

	// Between the two, somebody changes the same field, two times.
	twice := &store.Entries{DB: s.twice(t, func() {
		require.Equal(t, []string{"mine"}, read().Keywords)
		for _, word := range []string{"theirs", "last"} {
			_, done := write(entries, read(), word)
			require.True(t, done)
		}
	}), Tenant: s.stack.Tenant, Clock: clock.System{}}
	start := read()
	now, done := write(twice, start, "mine")
	require.True(t, done)
	require.Equal(t, []string{"last"}, now.Keywords)
	require.Equal(t, now, read())
	require.Equal(t, start.Revision+3, now.Revision)
	require.Equal(t, int64(3), notes("entry_id = 'bke_1'"))

	// Sent twice with nobody in between, it is one change.
	alone := &store.Entries{DB: s.twice(t, func() {}), Tenant: s.stack.Tenant, Clock: clock.System{}}
	was := read()
	now, done = write(alone, was, "alone")
	require.True(t, done)
	require.Equal(t, was.Revision+1, now.Revision)

	// A real conflict writes nothing, also when the other wrote the same.
	now, done = write(entries, was, "alone")
	require.False(t, done)
	require.Equal(t, was.Revision+1, now.Revision)
	require.Equal(t, int64(4), notes("entry_id = 'bke_1'"))

	// Old notes go, some at each change, and the new ones stay.
	_, err = s.db.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_entry_change (id, entry_id, at, tenant_id) WITH RECURSIVE n(i) AS" +
		" (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 150) SELECT 'old_' || i, 'bke_2', i, ? FROM n", Args: []any{s.stack.Tenant}})
	require.NoError(t, err)
	for _, left := range []int64{50, 0} {
		_, done = write(entries, read(), "more")
		require.True(t, done)
		require.Equal(t, left, notes("entry_id = 'bke_2'"))
	}
	require.Equal(t, int64(6), notes("entry_id = 'bke_1'"))
}

func TestCheck_BySomebodyElse(t *testing.T) {
	group, more := ids.New("grp"), ids.New("grp")
	l, told := openVersions(t, group, more)
	alerts := make(chan queue.Message, 100)
	require.NoError(t, l.queue.Follow(t.Context(), "odin.brokkr.alert.*", func(m queue.Message) { alerts <- m }))
	author, admin, developer, reader := l.person("admin", nil), l.person("admin", nil), l.person("developer", nil), l.person("reader", nil)
	key := person{token: l.issuer.KeyWith(t, map[string]any{"user": admin.id}, "brokkr.read", "brokkr.check", "brokkr.publish")}
	l.done(author, http.MethodPost, "/entries", body("forms", "skill", `["`+group+`"]`), 201)
	const versions, one = "/entries/forms/versions", "/entries/forms/versions/1"
	refuse := func(p person, path, body string, status int, code string) offer {
		t.Helper()
		got, a := l.step(p, path, body)
		require.Equal(t, code, a.Error.Code, "%s %s", path, body)
		require.Equal(t, status, got)
		return a
	}
	publish := func(p person, number int, archive []byte) {
		t.Helper()
		status, v := l.offer(p, versions, "", archive)
		require.Equal(t, 201, status, v.Error)
		require.Equal(t, number, v.Number)
		next(t, told, "offered", number)
	}

	publish(author, 1, packed(t, "SKILL.md", headOfSkill("forms", hooks), "gone.md", "x", "same.md", "x"))
	require.Nil(t, l.current(author, "forms"))
	refuse(author, one+"/check", `{"accept":["head_hooks"]}`, 403, "self_check")
	refuse(developer, one+"/check", `{"accept":["head_hooks"]}`, 404, "not_found")
	refuse(key, one+"/check", `{"accept":["head_hooks"]}`, 403, "forbidden")
	refuse(admin, "/entries/forms/current", `{"version":1}`, 409, "version_state")
	refuse(admin, one+"/check", `{"accept":["hosts"]}`, 400, "invalid_request")
	missing := refuse(admin, one+"/check", `{}`, 409, "fact_not_accepted")
	require.Equal(t, []any{"head_hooks"}, missing.Error.Details["missing"])
	res, _ := l.fetch(reader, http.MethodGet, one, "", nil)
	require.Equal(t, 404, res.StatusCode)
	require.Empty(t, told)

	status, v := l.step(admin, one+"/check", `{"accept":["head_hooks"]}`)
	require.Equal(t, 200, status, v.Error)
	require.Equal(t, "checked", v.State)
	next(t, told, "checked", 1)
	next(t, told, "current", 1)
	require.Equal(t, 1, *l.current(author, "forms"))
	refuse(admin, one+"/check", `{"accept":["head_hooks"]}`, 409, "version_state")
	res, b := l.fetch(reader, http.MethodGet, one, "", nil)
	require.Equal(t, 200, res.StatusCode)
	var row struct {
		Checker  string   `json:"checker"`
		Self     bool     `json:"self_checked"`
		Accepted []string `json:"accepted"`
	}
	require.NoError(t, json.Unmarshal(b, &row))
	require.Equal(t, admin.id, row.Checker)
	require.False(t, row.Self)
	require.Equal(t, []string{"head_hooks"}, row.Accepted)
	res, _ = l.fetch(l.person("", nil), http.MethodGet, one, "", nil)
	require.Equal(t, 404, res.StatusCode)

	// An older version does not become current by its check.
	publish(developer, 2, packed(t, "SKILL.md", headOfSkill("forms", ""), "new.md", "x", "same.md", "x"))
	publish(developer, 3, packed(t, "SKILL.md", headOfSkill("forms", "")))
	refuse(developer, versions+"/3/check", `{}`, 403, "forbidden")
	for _, number := range []string{"3", "2"} {
		status, v = l.step(admin, versions+"/"+number+"/check", `{}`)
		require.Equal(t, 200, status, v.Error)
	}
	next(t, told, "checked", 3)
	next(t, told, "current", 3)
	next(t, told, "checked", 2)
	require.Equal(t, 3, *l.current(admin, "forms"))
	refuse(developer, "/entries/forms/current", `{"version":2}`, 403, "forbidden")
	refuse(author, "/entries/forms/current", `{"version":1}`, 403, "self_check")
	refuse(admin, "/entries/forms/current", `{"version":9}`, 404, "not_found")
	status, _ = l.step(admin, "/entries/forms/current", `{"version":1}`)
	require.Equal(t, 200, status)
	next(t, told, "current", 1)
	require.Equal(t, 1, *l.current(admin, "forms"))

	// Version 1 is of the author, who is also the owner of the entry.
	wide := `{"read":["` + group + `","` + more + `"]}`
	l.refused(author, http.MethodPatch, "/entries/forms", wide, 403, "self_check")
	l.done(admin, http.MethodPatch, "/entries/forms", wide, 200)

	res, b = l.fetch(reader, http.MethodGet, versions+"/2/changes", "", nil)
	require.Equal(t, 200, res.StatusCode, string(b))
	type file struct {
		Path string `json:"path"`
	}
	var d struct {
		From    int                        `json:"from"`
		Added   []file                     `json:"added"`
		Removed []file                     `json:"removed"`
		Changed []file                     `json:"changed"`
		Facts   map[string]json.RawMessage `json:"facts"`
	}
	require.NoError(t, json.Unmarshal(b, &d))
	require.Equal(t, 1, d.From)
	require.Equal(t, []file{{"new.md"}}, d.Added)
	require.Equal(t, []file{{"gone.md"}}, d.Removed)
	require.Equal(t, []file{{"SKILL.md"}}, d.Changed)
	require.Contains(t, d.Facts, "head_hooks")
	require.NotContains(t, d.Facts, "files")

	// With both settings on. The alert says that the service has seen them.
	for len(alerts) > 0 {
		<-alerts
	}
	l.more = map[string]any{checkSelf: true, installUnchecked: true}
	l.setup.publish(t, l.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	require.NoError(t, l.queue.Publish(t.Context(), "odin.odin.resource.changed", queue.Actor{}, map[string]string{"resource": "object_store"}))
	raised := map[string]bool{}
	for len(raised) < 2 {
		select {
		case m := <-alerts:
			var data struct {
				Key string `json:"key"`
			}
			require.NoError(t, json.Unmarshal(m.Data, &data))
			if m.Type == "brokkr.alert.raised" {
				raised[data.Key] = true
			}
		case <-time.After(time.Minute):
			require.Fail(t, "no alert in a minute")
		}
	}
	require.Equal(t, map[string]bool{"brokkr.setting.weakened.check_self": true, "brokkr.setting.weakened.install_unchecked": true}, raised)
	publish(author, 4, packed(t, "SKILL.md", headOfSkill("forms", ""), "four.md", "x"))
	next(t, told, "current", 4)
	require.Equal(t, 4, *l.current(admin, "forms"))
	refuse(author, versions+"/4/check", `{}`, 403, "sign_in_again")
	status, v = l.step(admin, versions+"/4/check", `{}`)
	require.Equal(t, 200, status, v.Error)
	next(t, told, "checked", 4)
	require.Empty(t, told)

	// The author signed in at different times. One token does not say when.
	signedIn := func(at any) person {
		claims := map[string]any{"sub": author.id, "role": "admin", "identities_changed_at": 0}
		if at != nil {
			claims["auth_time"] = at
		}
		return person{id: author.id, token: l.issuer.Token(t, claims)}
	}
	now := time.Now()
	stale := []person{signedIn(nil), signedIn(now.Add(-10 * time.Minute).Unix()), signedIn(now.Add(time.Hour).Unix()), signedIn("now")}
	fresh := signedIn(now.Unix())
	publish(author, 5, packed(t, "SKILL.md", headOfSkill("forms", ""), "five.md", "x"))
	next(t, told, "current", 5)
	const own, everybody = versions + "/5", `{"read":"all_users"}`
	for _, p := range stale {
		refuse(p, own+"/check", `{}`, 403, "sign_in_again")
		refuse(p, "/entries/forms/current", `{"version":4}`, 403, "sign_in_again")
		l.refused(p, http.MethodPatch, "/entries/forms", everybody, 403, "sign_in_again")
	}
	status, v = l.step(fresh, own+"/check", `{}`)
	require.Equal(t, 200, status, v.Error)
	next(t, told, "checked", 5)
	res, b = l.fetch(reader, http.MethodGet, own, "", nil)
	require.Equal(t, 200, res.StatusCode)
	require.NoError(t, json.Unmarshal(b, &row))
	require.True(t, row.Self)
	require.Equal(t, author.id, row.Checker)
	status, v = l.step(fresh, "/entries/forms/current", `{"version":4}`)
	require.Equal(t, 200, status, v.Error)
	next(t, told, "current", 4)
	l.done(fresh, http.MethodPatch, "/entries/forms", everybody, 200)
	require.Empty(t, told)
}
