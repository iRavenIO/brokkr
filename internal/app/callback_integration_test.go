//go:build integration

package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/sealer"

	"github.com/iRavenIO/brokkr/internal/alerts"
	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/pass"
	"github.com/iRavenIO/brokkr/internal/store"
	"github.com/iRavenIO/brokkr/internal/versions"
)

const why = `{"reason":"it deletes files"}`

func TestCallBack_ByPeople(t *testing.T) {
	l, told := openVersions(t, ids.New("grp"))
	author, admin, reader := l.person("developer", nil), l.person("admin", nil), l.person("reader", nil)
	key := person{token: l.issuer.KeyWith(t, map[string]any{"user": admin.id}, "brokkr.read", "brokkr.check", "brokkr.publish")}
	l.done(author, http.MethodPost, "/entries", body("forms", "skill", `[]`), 201)
	const all = "/entries/forms/versions"
	refuse := func(p person, path, body string, status int, code string) {
		t.Helper()
		got, a := l.step(p, path, body)
		require.Equal(t, code, a.Error.Code, path)
		require.Equal(t, status, got)
	}
	do := func(p person, path, body string, state string) {
		t.Helper()
		got, v := l.step(p, path, body)
		require.Equal(t, 200, got, v.Error)
		require.Equal(t, state, v.State)
	}
	// event looks at the next event, which has four members and so no reason.
	event := func(kind string, number int) { t.Helper(); next(t, told, kind, number) }
	var digests []string
	for i, more := range []string{"one", "two", "three", "four"} {
		status, v := l.offer(author, all, "", packed(t, "SKILL.md", headOfSkill("forms", ""), "more.md", more))
		require.Equal(t, 201, status, v.Error)
		digests = append(digests, v.Digest)
		event("offered", i+1)
	}
	for _, n := range []string{"1", "3"} {
		do(admin, all+"/"+n+"/check", `{}`, "checked")
	}
	event("checked", 1)
	event("current", 1)
	event("checked", 3)
	event("current", 3)

	// The author withdraws the current version. No older one takes its place, also not by its check.
	refuse(key, all+"/3/withdraw", why, 403, "forbidden")
	refuse(reader, all+"/3/withdraw", why, 403, "forbidden")
	refuse(author, all+"/3/block", why, 403, "forbidden")
	refuse(author, all+"/3/withdraw", `{"reason":""}`, 400, "invalid_request")
	do(author, all+"/3/withdraw", why, "withdrawn")
	event("withdrawn", 3)
	require.Nil(t, l.current(admin, "forms"))
	do(admin, all+"/2/check", `{}`, "checked")
	event("checked", 2)
	require.Nil(t, l.current(admin, "forms"))
	refuse(author, all+"/3/withdraw", why, 409, "version_state")
	refuse(admin, all+"/3/check", `{}`, 409, "version_state")
	refuse(admin, "/entries/forms/current", `{"version":3}`, 409, "version_state")
	do(admin, "/entries/forms/current", `{"version":1}`, "checked")
	event("current", 1)

	res, b := l.fetch(reader, http.MethodGet, all+"/3", "", nil)
	require.Equal(t, 200, res.StatusCode)
	var row struct {
		By     string `json:"called_back_by"`
		At     string `json:"called_back_at"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(b, &row))
	require.Equal(t, author.id, row.By)
	require.NotEmpty(t, row.At)
	require.Equal(t, "it deletes files", row.Reason)
	files := func(p person, digest string, status int) {
		t.Helper()
		for _, path := range []string{"/bundles/" + digest, "/bundles/" + digest + "/files/more.md"} {
			res, b := l.fetch(p, http.MethodGet, path, "", nil)
			require.Equal(t, status, res.StatusCode, string(b))
		}
	}
	files(reader, digests[2], 200)

	// Blocked: the current one, one that was withdrawn, and one that nobody checked.
	for _, n := range []int{1, 3, 4} {
		path := all + "/" + string(rune('0'+n))
		do(admin, path+"/block", why, "blocked")
		event("blocked", n)
		for _, step := range []string{"/withdraw", "/block"} {
			refuse(admin, path+step, why, 409, "version_state")
		}
		refuse(admin, path+"/check", `{}`, 409, "version_state")
		refuse(admin, "/entries/forms/current", `{"version":`+string(rune('0'+n))+`}`, 409, "version_state")
		files(admin, digests[n-1], 200)
		files(author, digests[n-1], 410)
	}
	require.Nil(t, l.current(admin, "forms"))
	files(reader, digests[0], 410)
	files(reader, digests[3], 404)
	status, v := l.offer(author, all, "", packed(t, "SKILL.md", headOfSkill("forms", ""), "more.md", "one"))
	require.Equal(t, 200, status)
	require.Equal(t, "blocked", v.State)

	// A record that the database does not know keeps the files out too.
	_, err := l.db.Exec(t.Context(), rq.Stmt{SQL: "DELETE FROM brokkr_version WHERE digest = ?", Args: []any{digests[3]}})
	require.NoError(t, err)
	status, v = l.offer(author, all, "", packed(t, "SKILL.md", headOfSkill("forms", ""), "more.md", "four"))
	require.Equal(t, 410, status)
	require.Equal(t, "version_blocked", v.Error.Code)

	status, v = l.offer(author, all, "", packed(t, "SKILL.md", headOfSkill("forms", ""), "more.md", "five"))
	require.Equal(t, 201, status, v.Error)
	event("offered", 4)
	do(admin, all+"/4/check", `{}`, "checked")
	event("checked", 4)
	event("current", 4)
	require.Empty(t, told)
}

// The alert comes through the program. The same message again raises no second one.
func TestCallBack_TellsOfANewChecker(t *testing.T) {
	l := openShelf(t)
	raised := make(chan queue.Message, 100)
	require.NoError(t, l.queue.Follow(t.Context(), "odin.brokkr.alert.raised", func(m queue.Message) { raised <- m }))
	user := ids.New("usr")
	require.NoError(t, l.queue.Publish(t.Context(), alerts.RoleChanged, queue.Actor{}, map[string]string{"user": user, "before": "", "after": "admin"}))
	for {
		select {
		case m := <-raised:
			if strings.Contains(string(m.Data), user) {
				require.Contains(t, string(m.Data), `"brokkr.checker.changed"`)
				return
			}
		case <-time.After(time.Minute):
			require.Fail(t, "no alert in a minute")
		}
	}
}

// bench is what a pass works with, without the program.
type bench struct {
	*setup
	t        *testing.T
	versions *store.Versions
	blocks   *store.Blocks
	pass     *pass.Pass
	forged   []bool
	many     []bool
	// broken is the end of the name of an object that cannot be read.
	broken string
}

type halfway struct {
	store.BlockObjects
	b *bench
}

func (h halfway) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if h.b.broken != "" && strings.HasSuffix(key, h.b.broken) {
		return nil, errors.New("it cannot be read")
	}
	return h.BlockObjects.Get(ctx, key)
}

func openBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{setup: prepare(t), t: t}
	b.migrate(t)
	seal, err := sealer.OpenWithTokenFile(b.stack.Var("ODIN_KEYSERVICE_URL"), b.tokenOf(library), b.stack.Name())
	require.NoError(t, err)
	b.versions = &store.Versions{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	b.blocks = &store.Blocks{Sealer: seal, Key: keyOf(library), Tenant: b.stack.Tenant,
		Objects: func(context.Context) (store.BlockObjects, error) { return halfway{b.stack.Blob(product), b}, nil }}
	removeBlocks(t, b.setup)
	b.pass = b.fresh()
	entries := &store.Entries{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	for _, name := range []string{"one", "two"} {
		_, err := entries.Add(t.Context(), domain.Entry{ID: "bke_" + name, Name: name, Kind: "skill", Owner: "usr_a", Titles: domain.Titles{"en": {Title: "x"}}})
		require.NoError(t, err)
	}
	return b
}

// removeBlocks removes what the test puts below blocked/, at the end.
func removeBlocks(t *testing.T, s *setup) {
	t.Helper()
	t.Cleanup(func() {
		for {
			found, err := s.stack.Blob(product).List(context.Background(), "blocked/", "")
			require.NoError(t, err)
			for _, o := range found {
				require.NoError(t, s.stack.Blob(product).Delete(context.Background(), o.Key))
			}
			if len(found) == 0 {
				return
			}
		}
	})
}

// fresh is a pass that remembers nothing, as after a start.
func (b *bench) fresh() *pass.Pass {
	service := &versions.Service{Store: b.versions, Queue: b.stack.Queue()}
	return &pass.Pass{Versions: b.versions, Blocks: b.blocks,
		Block: func(ctx context.Context, r store.Block) error {
			return service.Block(ctx, r, queue.Actor{Kind: "internal"})
		},
		Forged: func(_ context.Context, on bool) { b.forged = append(b.forged, on) },
		Many:   func(_ context.Context, on bool) { b.many = append(b.many, on) }}
}

func digestOf(letter string) string { return "sha256:" + strings.Repeat(letter, 64) }

// add makes a checked version, which is the current one of its entry.
func (b *bench) add(entry, letter string) domain.Version {
	b.t.Helper()
	v, fresh, err := b.versions.Add(b.t.Context(), domain.Version{ID: ids.New("bkv"), EntryID: "bke_" + entry, Digest: digestOf(letter),
		Facts: json.RawMessage("{}"), Origin: domain.Upload, Publisher: "usr_a"}, false)
	require.NoError(b.t, err)
	require.True(b.t, fresh)
	v, err = b.versions.Check(b.t.Context(), v, "usr_b", false, nil)
	require.NoError(b.t, err)
	return v
}

func (b *bench) stateOf(v domain.Version) (state, by string, current bool) {
	b.t.Helper()
	row, found, err := b.versions.ByNumber(b.t.Context(), v.EntryID, v.Number)
	require.NoError(b.t, err)
	require.True(b.t, found)
	if row.CalledBackBy != nil {
		by = *row.CalledBackBy
	}
	now, err := (&store.Entries{DB: b.db, Tenant: b.stack.Tenant}).Current(b.t.Context(), v.EntryID)
	require.NoError(b.t, err)
	return row.State, by, now != nil && *now == v.Number
}

func (b *bench) has(letter string) bool {
	b.t.Helper()
	has, err := b.blocks.Has(b.t.Context(), digestOf(letter))
	require.NoError(b.t, err)
	return has
}

func TestPass_ABlockOutlivesEitherStore(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	told := make(chan queue.Message, 100)
	require.NoError(t, b.stack.Queue().Follow(ctx, "odin.brokkr.version.blocked", func(m queue.Message) { told <- m }))
	a, same, other := b.add("one", "a"), b.add("two", "a"), b.add("one", "c")
	record := store.Block{Digest: digestOf("a"), Reason: "it deletes files", By: "usr_c", At: 1}
	require.NoError(t, b.blocks.Keep(ctx, record))
	run := func(p *pass.Pass) { t.Helper(); require.NoError(t, p.Run(ctx)) }

	// The record is there and the database knows nothing, as after a write that failed or an old backup.
	run(b.pass)
	for _, v := range []domain.Version{a, same} {
		state, by, current := b.stateOf(v)
		require.Equal(t, []any{"blocked", "internal", false}, []any{state, by, current})
		select {
		case m := <-told:
			require.Equal(t, "internal", m.Actor.Kind)
			require.NotContains(t, string(m.Data), "deletes")
		case <-time.After(time.Minute):
			require.Fail(t, "no event in a minute")
		}
	}
	state, _, current := b.stateOf(other)
	require.Equal(t, "checked", state)
	require.True(t, current)
	run(b.pass)
	require.Empty(t, told)

	// Set back by hand: also a pass that has seen the record blocks it again.
	_, err := b.db.Exec(ctx, rq.Stmt{SQL: "UPDATE brokkr_version SET state = 'checked' WHERE id = ?", Args: []any{a.ID}},
		rq.Stmt{SQL: "UPDATE brokkr_entry SET current = ? WHERE id = ?", Args: []any{a.Number, a.EntryID}})
	require.NoError(t, err)
	run(b.pass)
	state, _, current = b.stateOf(a)
	require.Equal(t, "blocked", state)
	require.False(t, current)

	// The object is gone.
	require.NoError(t, b.stack.Blob(product).Delete(ctx, "blocked/"+strings.Repeat("a", 64)))
	require.False(t, b.has("a"))
	run(b.pass)
	require.True(t, b.has("a"))
	kept, err := b.blocks.Get(ctx, digestOf("a"))
	require.NoError(t, err)
	require.Equal(t, "it deletes files", kept.Reason)
	require.Equal(t, []bool{false, false, false, false}, b.forged)
	require.NotContains(t, b.many, true)
}

func TestPass_AForgedRecordBlocksNothing(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	objects := b.stack.Blob(product)
	put := func(name, content string) {
		t.Helper()
		require.NoError(t, objects.Put(ctx, "blocked/"+name, strings.NewReader(content), int64(len(content))))
	}
	good, bad := b.add("one", "a"), b.add("two", "b")
	require.NoError(t, b.blocks.Keep(ctx, store.Block{Digest: digestOf("a"), Reason: "x", By: "usr_c", At: 1}))
	moved, err := objects.Get(ctx, "blocked/"+strings.Repeat("a", 64))
	require.NoError(t, err)
	sealed, err := io.ReadAll(moved)
	require.NoError(t, err)
	require.NoError(t, moved.Close())
	for _, content := range []string{string(sealed), `{"v":1}`} {
		put(strings.Repeat("b", 64), content)
		b.forged = nil
		require.NoError(t, b.pass.Run(ctx))
		require.NoError(t, b.pass.Run(ctx))
		require.Equal(t, []bool{true, true}, b.forged)
		state, _, current := b.stateOf(bad)
		require.Equal(t, "checked", state)
		require.True(t, current)
	}
	state, _, _ := b.stateOf(good)
	require.Equal(t, "blocked", state)

	// It does not stand in the way of a real block, which takes its place.
	require.NoError(t, b.blocks.Keep(ctx, store.Block{Digest: digestOf("b"), Reason: "y", By: "usr_c", At: 2}))
	b.forged = nil
	require.NoError(t, b.pass.Run(ctx))
	require.Equal(t, []bool{false}, b.forged)
	state, _, _ = b.stateOf(bad)
	require.Equal(t, "blocked", state)

	// A name that is no digest is forged, and one record that cannot be read keeps no other from its effect.
	put("readme", "x")
	first, last := b.add("one", "c"), b.add("one", "d")
	for _, letter := range []string{"c", "d"} {
		require.NoError(t, b.blocks.Keep(ctx, store.Block{Digest: digestOf(letter), Reason: "x", By: "usr_c", At: 1}))
	}
	b.broken, b.forged = "cc", nil
	require.Error(t, b.pass.Run(ctx))
	require.Equal(t, []bool{true}, b.forged)
	state, _, _ = b.stateOf(first)
	require.Equal(t, "checked", state)
	state, _, _ = b.stateOf(last)
	require.Equal(t, "blocked", state)
	require.NoError(t, objects.Delete(ctx, "blocked/readme"))
	b.forged = nil
	require.Error(t, b.pass.Run(ctx))
	require.Empty(t, b.forged, "nobody knows what the record that cannot be read is")
	b.broken = ""
	require.NoError(t, b.pass.Run(ctx))
	require.Equal(t, []bool{false}, b.forged)
}

func TestCallBack_AWriteSentTwiceUndoesNothing(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	entries := &store.Entries{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	first, second := b.add("one", "a"), b.add("one", "b")
	between := func() {
		e, _, err := entries.ByName(ctx, "one")
		require.NoError(t, err)
		require.Nil(t, e.Current)
		now, _, err := entries.Choose(ctx, e, first.Number, []string{domain.Checked})
		require.NoError(t, err)
		require.Equal(t, first.Number, *now.Current)
	}
	relay := func(f func()) *store.Versions {
		return &store.Versions{DB: b.twice(t, f), Tenant: b.stack.Tenant, Clock: clock.System{}}
	}
	v, err := relay(between).Withdraw(ctx, second, "usr_a", "x")
	require.NoError(t, err)
	require.Equal(t, domain.Withdrawn, v.State)
	_, _, current := b.stateOf(first)
	require.True(t, current)

	_, err = b.versions.Withdraw(ctx, second, "usr_c", "y")
	require.ErrorIs(t, err, store.ErrState)
	third := b.add("one", "c")
	_, err = relay(between).Block(ctx, third.Digest, "usr_b", "x")
	require.NoError(t, err)
	state, by, _ := b.stateOf(third)
	require.Equal(t, []string{"blocked", "usr_b"}, []string{state, by})
	_, _, current = b.stateOf(first)
	require.True(t, current)

	// Somebody blocks the files while another offers them in a second entry.
	_, _, err = b.versions.Add(ctx, domain.Version{ID: "bkv_x", EntryID: "bke_two", Digest: third.Digest, Facts: json.RawMessage("{}"),
		Origin: domain.Upload, Publisher: "usr_a"}, true)
	require.ErrorIs(t, err, store.ErrBlocked)
}

func TestPass_ManyBlocks(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	fill := func(from, to int) {
		_, err := b.db.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_version (id, entry_id, number, digest, files, bytes, label, agent_description, file_list, facts," +
			" origin, state, publisher, offered_at, called_back_by, called_back_at, reason, tenant_id) WITH RECURSIVE n(i) AS (SELECT ? UNION ALL" +
			" SELECT i + 1 FROM n WHERE i < ?) SELECT 'bkv_' || i, 'bke_' || i, 1, 'sha256:' || printf('%064d', i), 1, 1, '', '', '', '{}', '{}', 'blocked'," +
			" 'usr_a', 0, 'usr_b', 1, 'x', ? FROM n", Args: []any{from, to, b.stack.Tenant}})
		require.NoError(t, err)
	}
	// More rows than one look at the database gives, and more records than one list or one pass takes.
	fill(1, 1100)
	require.NoError(t, b.pass.Run(ctx))
	found, err := b.blocks.List(ctx, "")
	require.NoError(t, err)
	require.Len(t, found, 1000)
	left, err := b.blocks.List(ctx, found[999].Key)
	require.NoError(t, err)
	require.Len(t, left, 100)
	require.Equal(t, []bool{false}, b.many)

	// After a start, a forged record at the end is found in a later pass, and until then nobody says that there is none.
	require.NoError(t, b.stack.Blob(product).Put(ctx, "blocked/"+strings.TrimPrefix(left[99].Key, "sha256:"), strings.NewReader("x"), 1))
	b.forged = nil
	later := b.fresh()
	for range 3 {
		require.NoError(t, later.Run(ctx))
	}
	require.Equal(t, []bool{true}, b.forged)

	count, _, err := b.versions.Blocked(ctx, "")
	require.NoError(t, err)
	require.Equal(t, int64(1100), count)
}
