//go:build integration

package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/testkit"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/entries"
	"github.com/iRavenIO/brokkr/internal/store"
)

// shelf is a library that runs, with people who call it.
type shelf struct {
	*setup
	t      *testing.T
	issuer *testkit.Issuer
	run    *running
	queue  *queue.Conn
	events chan queue.Message
	// accounts and owner stand in for the owner who confirms.
	accounts *store.Confirmed
	owner    string
}

func openShelf(t *testing.T, groups ...string) *shelf {
	t.Helper()
	s := prepare(t)
	s.migrate(t)
	s.publish(t, s.stack.Var("DEV_OBJECT_STORE_ENDPOINT"))
	s.keepEntry(t, cache.Key("heimdall", "groups"), map[string]any{"v": 1, "groups": groups})
	l := &shelf{setup: s, t: t, issuer: testkit.NewIssuer(t, s.cache, clock.System{}), queue: s.stack.Queue(), events: make(chan queue.Message, 200)}
	l.issuer.Tenant = s.stack.Tenant
	l.accounts = &store.Confirmed{DB: s.db, Tenant: s.stack.Tenant, Clock: clock.System{}}
	l.owner = ids.New("usr")
	_, err := l.accounts.SetOwner(t.Context(), l.owner, 1)
	require.NoError(t, err)
	s.env = append(s.env, "ODIN_BASE_URL="+l.issuer.Base)
	require.NoError(t, l.queue.Follow(t.Context(), "odin.brokkr.entry.*", func(m queue.Message) { l.events <- m }))
	l.run = s.start(t, library, s.tokenOf(library))
	l.run.await("service.ready")
	return l
}

type person struct {
	id, token string
}

// person is somebody whom the owner confirmed.
func (l *shelf) person(role string, claims map[string]any) person {
	l.t.Helper()
	p := l.stranger(role, claims)
	_, err := l.accounts.Confirm(l.t.Context(), ids.New("bka"), p.id, l.owner)
	require.NoError(l.t, err)
	return p
}

// stranger is somebody whom nobody confirmed.
func (l *shelf) stranger(role string, claims map[string]any) person {
	l.t.Helper()
	p := person{id: ids.New("usr")}
	all := map[string]any{"sub": p.id, "identities_changed_at": 0}
	if role != "" {
		all["role"] = role
	}
	for k, v := range claims {
		all[k] = v
	}
	p.token = l.issuer.Token(l.t, all)
	return p
}

type answer struct {
	Entry struct {
		ID         string          `json:"id"`
		Name       string          `json:"name"`
		Kind       string          `json:"kind"`
		Owner      string          `json:"owner"`
		Keywords   []string        `json:"keywords"`
		Read       json.RawMessage `json:"read"`
		ChangedAt  string          `json:"changed_at"`
		CloseNames []string        `json:"close_names"`
	}
	Error struct {
		Code    string            `json:"code"`
		Details map[string]string `json:"details"`
	} `json:"error"`
	Entries []struct {
		Name string `json:"name"`
	} `json:"entries"`
	Next *string `json:"next_cursor"`
}

func (l *shelf) call(p person, method, path, body, key string) (int, answer) {
	l.t.Helper()
	req, err := http.NewRequestWithContext(l.t.Context(), method, "http://"+l.run.public+"/brokkr/v1"+path, strings.NewReader(body))
	require.NoError(l.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.token)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(l.t, err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	require.NoError(l.t, err)
	var out answer
	require.NoError(l.t, json.Unmarshal(b, &out), string(b))
	require.NoError(l.t, json.Unmarshal(b, &out.Entry), string(b))
	return res.StatusCode, out
}

func (l *shelf) refused(p person, method, path, body string, status int, code string) answer {
	l.t.Helper()
	got, a := l.call(p, method, path, body, "")
	require.Equal(l.t, status, got, "%s %s %s", method, path, body)
	require.Equal(l.t, code, a.Error.Code, "%s %s %s", method, path, body)
	return a
}

func (l *shelf) done(p person, method, path, body string, status int) answer {
	l.t.Helper()
	got, a := l.call(p, method, path, body, "")
	require.Equal(l.t, status, got, "%s %s %s: %s", method, path, body, a.Error.Code)
	return a
}

// told gives the next event.
func (l *shelf) told(subject, name string) queue.Message {
	l.t.Helper()
	select {
	case m := <-l.events:
		require.Equal(l.t, strings.TrimPrefix(subject, "odin."), m.Type)
		var data map[string]string
		require.NoError(l.t, json.Unmarshal(m.Data, &data))
		require.Len(l.t, data, 2)
		require.Equal(l.t, name, data["name"])
		require.True(l.t, ids.Valid(data["entry"], "bke"))
		return m
	case <-l.t.Context().Done():
		require.Fail(l.t, "no event")
	case <-time.After(time.Minute):
		require.Fail(l.t, "no event in a minute")
	}
	return queue.Message{}
}

func body(name, kind, read string) string {
	return `{"name":"` + name + `","kind":"` + kind + `","titles":{"en":{"title":"Forms"}},"read":` + read + `}`
}

func TestEntries_MadeReadAndRefused(t *testing.T) {
	in, out, missing := ids.New("grp"), ids.New("grp"), ids.New("grp")
	l := openShelf(t, in, out)
	developer, admin, reader := l.person("developer", nil), l.person("admin", nil), l.person("reader", nil)
	guest := l.person("", map[string]any{"groups": []string{in}, "attrs": map[string]string{"brokkr_publish": "true"}})
	nobody := l.person("", map[string]any{"groups": []string{in}})

	// The same request with the same key makes one entry.
	const forms = `{"name":"pdf-forms","kind":"skill","titles":{"en":{"title":"Forms"}},"keywords":["pdf"],"read":[]}`
	status, first := l.call(developer, http.MethodPost, "/entries", forms, "key-1")
	require.Equal(t, 201, status)
	status, again := l.call(developer, http.MethodPost, "/entries", forms, "key-1")
	require.Equal(t, 201, status)
	require.Equal(t, first, again)
	require.Equal(t, developer.id, first.Entry.Owner)
	require.Equal(t, []string{"pdf"}, first.Entry.Keywords)
	made := l.told("odin.brokkr.entry.created", "pdf-forms")
	require.Equal(t, developer.id, made.Actor.ID)

	l.done(developer, http.MethodPost, "/entries", body("pdf-farms", "plugin", "[]"), 201)
	l.told("odin.brokkr.entry.created", "pdf-farms")
	l.done(guest, http.MethodPost, "/entries", body("guest-app", "app", `["`+in+`"]`), 201)
	l.told("odin.brokkr.entry.created", "guest-app")

	for _, c := range []struct {
		by     person
		body   string
		status int
		code   string
	}{
		{developer, body("Pdf", "skill", "[]"), 400, "invalid_request"},
		{developer, body("on", "skill", "[]"), 400, "invalid_request"},
		{developer, body("new", "model", "[]"), 400, "invalid_request"},
		{developer, body("new", "skill", `"everybody"`), 400, "invalid_request"},
		{developer, `{"name":"new","kind":"skill","titles":{"en":{"title":"x"}}}`, 400, "invalid_request"},
		{developer, `{"name":"new","kind":"skill","titles":{},"read":[]}`, 400, "invalid_request"},
		{developer, `{"name":"new","kind":"skill","titles":{"en":{"title":"x"}},"read":[],"keywords":["1","2","3","4","5","6","7","8","9"]}`, 400,
			"invalid_request"},
		{admin, body("pdf-forms", "plugin", "[]"), 409, "name_taken"},
		{admin, body("pdfforms", "skill", "[]"), 409, "name_too_close"},
		{reader, body("new", "skill", "[]"), 403, "forbidden"},
		{nobody, body("new", "skill", `["`+in+`"]`), 403, "attributes_missing"},
		{guest, body("new", "skill", `["`+out+`"]`), 403, "forbidden"},
		{guest, body("new", "skill", `["`+in+`","`+out+`"]`), 403, "forbidden"},
		{guest, body("new", "skill", `"all_users"`), 403, "forbidden"},
		{guest, body("new", "skill", "[]"), 400, "invalid_request"},
	} {
		l.refused(c.by, http.MethodPost, "/entries", c.body, c.status, c.code)
	}
	unknown := l.refused(developer, http.MethodPost, "/entries", body("new", "skill", `["`+in+`","`+missing+`"]`), 422, "group_unknown")
	require.Equal(t, missing, unknown.Error.Details["group"])

	// Neither another application nor a key has a way in.
	app := person{token: l.issuer.AppToken(t, map[string]any{"own_app": true}, "brokkr.read")}
	key := person{token: l.issuer.KeyWith(t, map[string]any{"user": developer.id}, "brokkr.read")}
	for _, p := range []person{app, key} {
		l.refused(p, http.MethodGet, "/entries/pdf-forms", "", 403, "forbidden")
		l.refused(p, http.MethodPost, "/entries", body("new", "skill", "[]"), 403, "forbidden")
	}

	require.Equal(t, []string{"pdf-farms"}, l.done(reader, http.MethodGet, "/entries/pdf-forms", "", 200).Entry.CloseNames)
	l.done(guest, http.MethodGet, "/entries/guest-app", "", 200)
	for _, p := range []person{guest, nobody} {
		hidden := l.refused(p, http.MethodGet, "/entries/pdf-forms", "", 404, "not_found")
		require.Equal(t, hidden, l.refused(p, http.MethodGet, "/entries/not-there", "", 404, "not_found"))
		l.refused(p, http.MethodPatch, "/entries/pdf-forms", `{"read":[]}`, 404, "not_found")
	}

	names := func(p person, query string) (out []string, next *string) {
		a := l.done(p, http.MethodGet, "/entries"+query, "", 200)
		for _, e := range a.Entries {
			out = append(out, e.Name)
		}
		return out, a.Next
	}
	page, next := names(reader, "?limit=2")
	require.Equal(t, []string{"guest-app", "pdf-farms"}, page)
	require.NotNil(t, next)
	page, next = names(reader, "?limit=2&cursor="+*next)
	require.Equal(t, []string{"pdf-forms"}, page)
	require.Nil(t, next)
	page, _ = names(guest, "")
	require.Equal(t, []string{"guest-app"}, page)
	page, _ = names(nobody, "")
	require.Empty(t, page)

	require.Empty(t, l.events, "a refused request told something")
	testkit.AssertNoSecrets(t, []byte(l.run.stop()), append(l.secrets(t), developer.token, guest.token)...)
}

func TestEntries_Changed(t *testing.T) {
	in, out, missing := ids.New("grp"), ids.New("grp"), ids.New("grp")
	l := openShelf(t, in, out)
	owner, other, admin, reader := l.person("developer", nil), l.person("developer", nil), l.person("admin", nil), l.person("reader", nil)
	guest := l.person("", map[string]any{"groups": []string{in}, "attrs": map[string]string{"brokkr_publish": "true"}})
	l.issuer.User(t, reader.id, map[string]any{"role": "reader"})
	l.done(owner, http.MethodPost, "/entries", body("forms", "skill", `["`+in+`"]`), 201)
	l.told("odin.brokkr.entry.created", "forms")

	const path = "/entries/forms"
	l.refused(other, http.MethodPatch, path, `{"keywords":["a"]}`, 403, "forbidden")
	l.refused(owner, http.MethodPatch, path, `{}`, 400, "invalid_request")
	l.refused(owner, http.MethodPatch, path, `{"name":"other"}`, 400, "invalid_request")
	l.refused(admin, http.MethodPatch, path, `{"read":"all_users"}`, 403, "forbidden")
	l.refused(admin, http.MethodPatch, path, `{"read":["`+in+`","`+out+`"]}`, 403, "forbidden")
	l.refused(owner, http.MethodPatch, path, `{"read":["`+missing+`"]}`, 422, "group_unknown")
	l.refused(owner, http.MethodPatch, path, `{"owner":"`+ids.New("usr")+`"}`, 422, "owner_unknown")
	require.Empty(t, l.events)

	require.JSONEq(t, `"all_users"`, string(l.done(owner, http.MethodPatch, path, `{"read":"all_users"}`, 200).Entry.Read))
	l.told("odin.brokkr.entry.changed", "forms")
	// Fewer people than all, but still a group that must be there.
	l.refused(admin, http.MethodPatch, path, `{"read":["`+missing+`"]}`, 422, "group_unknown")
	require.JSONEq(t, `[]`, string(l.done(admin, http.MethodPatch, path, `{"read":[]}`, 200).Entry.Read))
	l.told("odin.brokkr.entry.changed", "forms")

	// An owner who may not publish shows it to nobody else.
	require.Equal(t, reader.id, l.done(owner, http.MethodPatch, path, `{"owner":"`+reader.id+`"}`, 200).Entry.Owner)
	l.told("odin.brokkr.entry.changed", "forms")
	l.refused(reader, http.MethodPatch, path, `{"read":["`+in+`"]}`, 403, "forbidden")
	l.refused(owner, http.MethodPatch, path, `{"keywords":["a"]}`, 403, "forbidden")
	require.Equal(t, []string{"a"}, l.done(reader, http.MethodPatch, path, `{"keywords":["a"]}`, 200).Entry.Keywords)
	l.told("odin.brokkr.entry.changed", "forms")

	l.done(guest, http.MethodPost, "/entries", body("guest-app", "app", `["`+in+`"]`), 201)
	l.told("odin.brokkr.entry.created", "guest-app")
	l.refused(guest, http.MethodPatch, "/entries/guest-app", `{"read":["`+in+`","`+out+`"]}`, 403, "forbidden")
	l.refused(guest, http.MethodPatch, "/entries/guest-app", `{"read":"all_users"}`, 403, "forbidden")
	require.Empty(t, l.events)
}

func TestEntries_ADeletedGroupLeavesEveryRead(t *testing.T) {
	gone, last, stays := ids.New("grp"), ids.New("grp"), ids.New("grp")
	l := openShelf(t, gone, last, stays)
	owner := l.person("developer", nil)
	for name, read := range map[string]string{"one": `["` + gone + `"]`, "two": `["` + gone + `","` + stays + `"]`, "all": `"all_users"`,
		"end": `["` + last + `"]`} {
		l.done(owner, http.MethodPost, "/entries", body(name, "skill", read), 201)
		l.told("odin.brokkr.entry.created", name)
	}
	// More than one page of them.
	const more = 120
	_, err := l.db.Exec(t.Context(), rq.Stmt{SQL: "INSERT INTO brokkr_entry (id, name, name_key, kind, owner, titles, keywords, read, tenant_id, created_by," +
		" created_at, changed_at) WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)" +
		" SELECT 'bke_' || i, 'more-' || i, 'more' || i, 'skill', 'usr_a', '{}', '[]', json_array(?), ?, 'usr_a', 0, 0 FROM n",
		Args: []any{more, last, l.stack.Tenant}})
	require.NoError(t, err)
	untouched := l.done(owner, http.MethodGet, "/entries/all", "", 200)

	by := queue.Actor{Kind: "user", ID: ids.New("usr")}
	tell := func(group string) {
		require.NoError(t, l.queue.Publish(t.Context(), entries.GroupDeleted, by, map[string]string{"group": group}))
	}
	tell(gone)
	require.Equal(t, by, *l.told("odin.brokkr.entry.changed", "one").Actor)
	l.told("odin.brokkr.entry.changed", "two")
	one, two := l.done(owner, http.MethodGet, "/entries/one", "", 200), l.done(owner, http.MethodGet, "/entries/two", "", 200)
	require.JSONEq(t, `[]`, string(one.Entry.Read))
	require.JSONEq(t, `["`+stays+`"]`, string(two.Entry.Read))

	// Messages are taken in order, so when the last one had its effect the repeated and the broken one had none.
	tell(gone)
	tell("not a group")
	tell(last)
	l.told("odin.brokkr.entry.changed", "end")
	for range more {
		select {
		case m := <-l.events:
			require.Contains(t, string(m.Data), `"more-`)
		case <-time.After(time.Minute):
			require.Fail(t, "no event in a minute")
		}
	}
	left, err := (&store.Entries{DB: l.db, Tenant: l.stack.Tenant}).OfGroup(t.Context(), last, 1)
	require.NoError(t, err)
	require.Empty(t, left)
	require.Empty(t, l.events)
	require.Equal(t, one, l.done(owner, http.MethodGet, "/entries/one", "", 200))
	require.Equal(t, two, l.done(owner, http.MethodGet, "/entries/two", "", 200))
	require.Equal(t, untouched, l.done(owner, http.MethodGet, "/entries/all", "", 200))
}

func TestEntries_StoredOnceAndBounded(t *testing.T) {
	s := prepare(t)
	s.migrate(t)
	ctx := context.Background()
	shelf := &store.Entries{DB: s.db, Tenant: s.stack.Tenant, Clock: clock.System{}}
	e := domain.Entry{ID: ids.New("bke"), Name: "forms", Kind: "skill", Owner: "usr_a", CreatedBy: "usr_a", Titles: domain.Titles{"en": {Title: "x"}}}
	first, err := shelf.Add(ctx, e)
	require.NoError(t, err)
	again, err := shelf.Add(ctx, e)
	require.NoError(t, err, "a write that was sent twice")
	require.Equal(t, first, again)

	mine, theirs := first, first
	mine.Keywords, theirs.Keywords = []string{"mine"}, []string{"theirs"}
	now, done, err := (&store.Entries{DB: s.twice(t, func() {}), Tenant: s.stack.Tenant, Clock: clock.System{}}).Change(ctx, mine)
	require.NoError(t, err)
	require.True(t, done, "a write that was sent twice")
	left, done, err := shelf.Change(ctx, theirs)
	require.NoError(t, err)
	require.False(t, done, "somebody else was faster")
	require.Equal(t, now, left)

	_, err = s.db.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_entry (id, name, name_key, kind, owner, titles, keywords, read, tenant_id, created_by," +
		" created_at, changed_at) WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)" +
		" SELECT 'bke_' || i, 'n' || i, 'n' || i, 'skill', 'usr_a', '{}', '[]', '[]', ?, 'usr_a', 0, 0 FROM n",
		Args: []any{domain.MaxEntries - 2, s.stack.Tenant}})
	require.NoError(t, err)
	e.ID, e.Name = ids.New("bke"), "last"
	_, err = shelf.Add(ctx, e)
	require.NoError(t, err)
	e.ID, e.Name = ids.New("bke"), "beyond"
	_, err = shelf.Add(ctx, e)
	require.ErrorIs(t, err, store.ErrFull)
}
