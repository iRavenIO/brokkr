//go:build integration

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/testkit"

	"github.com/iRavenIO/brokkr/internal/confirmed"
	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

func TestConfirmed_NobodyActsBeforeTheOwnerSaidYes(t *testing.T) {
	l, _ := openVersions(t, ids.New("grp"))
	raised := make(chan queue.Message, 100)
	require.NoError(t, l.queue.Follow(t.Context(), "odin.brokkr.alert.raised", func(m queue.Message) { raised <- m }))
	developer, admin := l.stranger("developer", nil), l.stranger("admin", nil)
	l.issuer.User(t, developer.id, map[string]any{"role": "developer"})
	l.issuer.User(t, admin.id, map[string]any{"role": "admin"})
	owner := func(claims map[string]any) person {
		all := map[string]any{"sub": l.owner, "role": "owner"}
		for k, v := range claims {
			all[k] = v
		}
		return person{id: l.owner, token: l.issuer.Token(t, all)}
	}
	now := time.Now()
	yes := owner(map[string]any{"auth_time": now.Unix()})
	l.done(yes, http.MethodPost, "/entries", body("forms", "skill", `[]`), 201)
	l.done(developer, http.MethodPost, "/entries", body("papers", "skill", `[]`), 201)
	const versions = "/entries/forms/versions"
	good := func(text string) []byte { return packed(t, "SKILL.md", headOfSkill("forms", ""), "a.md", text) }
	refused := func(p person, method, path, body string, status int, code string) {
		t.Helper()
		res, b := l.fetch(p, method, path, "", []byte(body))
		require.Equal(t, status, res.StatusCode, string(b))
		require.Contains(t, string(b), `"`+code+`"`)
	}
	alert := func(p person) {
		t.Helper()
		select {
		case m := <-raised:
			require.Contains(t, string(m.Data), `"brokkr.account.unconfirmed"`)
			require.Contains(t, string(m.Data), p.id)
		case <-time.After(time.Minute):
			require.Fail(t, "no alert in a minute")
		}
	}

	// The owner publishes and checks without a row.
	status, v := l.offer(yes, versions, "", good("1"))
	require.Equal(t, 201, status, v.Error)
	for range 2 {
		refused(developer, http.MethodPost, versions, string(good("2")), 403, "account_unconfirmed")
	}
	alert(developer)
	for _, step := range []string{versions + "/1/check", "/entries/forms/current"} {
		refused(admin, http.MethodPost, step, map[bool]string{true: `{"version":1}`, false: `{}`}[step == "/entries/forms/current"], 403, "account_unconfirmed")
	}
	refused(developer, http.MethodPatch, "/entries/papers", `{"read":"all_users"}`, 403, "account_unconfirmed")
	l.done(developer, http.MethodPatch, "/entries/papers", `{"keywords":["a"]}`, 200)
	alert(admin)
	require.Empty(t, raised)

	path := func(p person) string { return "/confirmed/" + p.id }
	refused(admin, http.MethodPut, path(developer), "", 403, "forbidden")
	refused(admin, http.MethodGet, "/confirmed", "", 403, "forbidden")
	refused(owner(nil), http.MethodPut, path(developer), "", 403, "sign_in_again")
	refused(owner(map[string]any{"auth_time": now.Add(-6 * time.Minute).Unix()}), http.MethodPut, path(developer), "", 403, "sign_in_again")
	refused(owner(map[string]any{"auth_time": now.Unix(), "amr": []string{"otp"}}), http.MethodPut, path(developer), "", 403, "sign_in_stronger")
	refused(yes, http.MethodPut, "/confirmed/"+l.owner, "", 400, "invalid_request")
	refused(yes, http.MethodPut, "/confirmed/"+ids.New("usr"), "", 404, "not_found")
	reader := l.stranger("reader", nil)
	l.issuer.User(t, reader.id, map[string]any{"role": "reader"})
	refused(yes, http.MethodPut, path(reader), "", 409, "right_missing")
	// Somebody whose token says owner, and whose record does not.
	other := person{id: ids.New("usr")}
	other.token = l.issuer.Token(t, map[string]any{"sub": other.id, "role": "owner", "auth_time": now.Unix()})
	l.issuer.User(t, other.id, map[string]any{"role": "admin"})
	refused(other, http.MethodPut, path(developer), "", 403, "forbidden")
	refused(other, http.MethodPost, versions, string(good("2")), 403, "account_unconfirmed")

	var said struct {
		ConfirmedAt *string `json:"confirmed_at"`
	}
	for _, p := range []person{admin, developer} {
		res, b := l.fetch(yes, http.MethodPut, path(p), "", nil)
		require.NoError(t, json.Unmarshal(b, &said))
		require.Equal(t, 200, res.StatusCode, string(b))
		require.Contains(t, string(b), "Ask the person whether they signed in themselves.")
	}
	status, v = l.offer(developer, versions, "", good("2"))
	require.Equal(t, 201, status, v.Error)
	status, v = l.step(admin, versions+"/2/check", `{}`)
	require.Equal(t, 200, status, v.Error)
	l.done(developer, http.MethodPatch, "/entries/papers", `{"read":"all_users"}`, 200)

	// What the token says of the identities of the account.
	token := func(changed any) person {
		claims := map[string]any{"sub": developer.id, "role": "developer"}
		if changed != nil {
			claims["identities_changed_at"] = changed
		}
		return person{id: developer.id, token: l.issuer.Token(t, claims)}
	}
	ms := func(at *string) int64 {
		t.Helper()
		when, err := time.Parse(time.RFC3339, *at)
		require.NoError(t, err)
		return when.UnixMilli()
	}
	refused(token(nil), http.MethodPost, versions, string(good("3")), 503, "identities_unknown")
	status, v = l.offer(token(ms(said.ConfirmedAt)-1), versions, "", good("3"))
	require.Equal(t, 201, status, v.Error)
	refused(token(ms(said.ConfirmedAt)), http.MethodPost, versions, string(good("4")), 403, "account_unconfirmed")
	alert(developer)

	res, b := l.fetch(yes, http.MethodGet, "/confirmed", "", nil)
	require.Equal(t, 200, res.StatusCode)
	var list struct {
		Accounts []struct {
			User        string  `json:"user"`
			ConfirmedAt *string `json:"confirmed_at"`
			AskedAt     *string `json:"asked_at"`
		} `json:"accounts"`
	}
	require.NoError(t, json.Unmarshal(b, &list))
	require.Len(t, list.Accounts, 2)
	waits := map[string]bool{}
	for _, a := range list.Accounts {
		require.NotNil(t, a.ConfirmedAt)
		waits[a.User] = a.AskedAt != nil
	}
	require.Equal(t, map[string]bool{developer.id: true, admin.id: false}, waits)

	status, v = l.step(yes, versions+"/3/check", `{}`)
	require.Equal(t, 200, status, v.Error)
	// A copy whose clock is ahead wrote the yes that the owner takes back.
	ahead := &store.Confirmed{DB: l.db, Tenant: l.stack.Tenant, Clock: testkit.Clock(time.Now().Add(time.Minute))}
	_, err := ahead.Confirm(t.Context(), ids.New("bka"), admin.id, l.owner)
	require.NoError(t, err)
	res, _ = l.fetch(yes, http.MethodDelete, path(admin), "", nil)
	require.Equal(t, 204, res.StatusCode)
	refused(admin, http.MethodPost, versions+"/3/check", `{}`, 403, "account_unconfirmed")
	status, v = l.step(admin, versions+"/3/withdraw", why)
	require.Equal(t, 200, status, v.Error)

	// The program hears that an identity was joined.
	require.NoError(t, l.queue.Publish(t.Context(), "odin.heimdall.identity.joined", queue.Actor{}, map[string]string{"user": developer.id, "role": "developer"}))
	require.Eventually(t, func() bool {
		return l.accounts.Allowed(context.Background(), store.Act{User: developer.id}) != nil
	}, time.Minute, 100*time.Millisecond)
}

func TestConfirmed_EndsWithWhatHeimdallTells(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	accounts := &store.Confirmed{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	records := map[string]credential.Published{}
	s := &confirmed.Service{Store: accounts, Queue: b.stack.Queue(), Clock: clock.System{},
		User: func(_ context.Context, id string) (credential.Published, bool, error) {
			r, found := records[id]
			return r, found, nil
		}}
	first, second, user := ids.New("usr"), ids.New("usr"), ids.New("usr")
	hear := func(subject string, at time.Time, data map[string]string) {
		t.Helper()
		text, err := json.Marshal(data)
		require.NoError(t, err)
		require.NoError(t, s.Hear(ctx, queue.Message{ID: ids.New("evt"), At: at.UTC().Format("2006-01-02T15:04:05.000Z"), Type: "heimdall." + subject, Data: text}))
	}
	confirm := func(by string) time.Time {
		t.Helper()
		records[user] = credential.Published{Role: "developer"}
		// The times of the messages lie on both sides of the confirmation.
		time.Sleep(2 * time.Millisecond)
		a, err := accounts.Confirm(ctx, ids.New("bka"), user, by)
		require.NoError(t, err)
		require.NoError(t, accounts.Allowed(ctx, store.Act{User: user}))
		return time.UnixMilli(a.ConfirmedAt)
	}
	counts := func(want bool) {
		t.Helper()
		err := accounts.Allowed(ctx, store.Act{User: user})
		if want {
			require.NoError(t, err)
			return
		}
		require.ErrorIs(t, err, store.ErrUnconfirmed)
	}
	start := time.Now().Add(-time.Hour)
	hear("owner.changed", start, map[string]string{"before": ids.New("usr"), "after": first})
	_, err := accounts.Confirm(ctx, ids.New("bka"), user, second)
	require.ErrorIs(t, err, store.ErrUnconfirmed, "only the owner confirms")

	for _, c := range []struct {
		subject string
		data    map[string]string
		record  *credential.Published
	}{
		{"identity.joined", map[string]string{"user": user}, &credential.Published{Role: "developer"}},
		{"user.deleted", map[string]string{"user": user}, nil},
		{"member.role_changed", map[string]string{"user": user, "after": "reader"}, &credential.Published{Role: "developer"}},
		{"user.updated", map[string]string{"user": user}, &credential.Published{}},
		{"user.updated", map[string]string{"user": user}, nil},
	} {
		at := confirm(first)
		delete(records, user)
		if c.record != nil {
			records[user] = *c.record
		}
		hear(c.subject, at.Add(-time.Millisecond), c.data)
		counts(true)
		hear(c.subject, at.Add(time.Millisecond), c.data)
		counts(false)
		// The same message again, after the owner said yes anew.
		confirm(first)
		hear(c.subject, at.Add(time.Millisecond), c.data)
		counts(true)
	}
	at := confirm(first)
	hear("member.role_changed", at.Add(time.Second), map[string]string{"user": user, "before": "developer", "after": "admin"})
	hear("user.updated", at.Add(time.Second), map[string]string{"user": user})
	counts(true)

	// Only a change of a provider is shown, and who did it.
	shown := func() domain.Account {
		t.Helper()
		all, err := accounts.List(ctx, "", 10)
		require.NoError(t, err)
		require.Len(t, all, 1)
		return all[0]
	}
	hear("config.changed", at.Add(time.Second), map[string]string{"kind": "application", "by": second})
	hear("config.changed", at.Add(-time.Second), map[string]string{"kind": "provider", "by": second})
	require.Zero(t, shown().ProviderAt)
	hear("config.changed", at.Add(time.Second), map[string]string{"kind": "provider", "by": second})
	require.Equal(t, second, shown().ProviderBy)
	require.Equal(t, at.Add(time.Second).UnixMilli(), shown().ProviderAt)

	// The new owner says yes anew. The message about the owner before comes late and changes nothing.
	time.Sleep(2 * time.Millisecond)
	transfer := time.Now()
	hear("owner.changed", transfer, map[string]string{"before": first, "after": second})
	counts(false)
	confirm(second)
	hear("owner.changed", transfer, map[string]string{"before": first, "after": second})
	hear("owner.changed", start, map[string]string{"after": first})
	counts(true)
	is, err := accounts.Owner(ctx)
	require.NoError(t, err)
	require.Equal(t, second, is)

	// It goes to the first and back again, and the older of the two messages comes last.
	time.Sleep(2 * time.Millisecond)
	there := time.Now()
	hear("owner.changed", there.Add(time.Millisecond), map[string]string{"before": first, "after": second})
	counts(false)
	confirm(second)
	hear("owner.changed", there, map[string]string{"before": second, "after": first})
	counts(true)
	is, err = accounts.Owner(ctx)
	require.NoError(t, err)
	require.Equal(t, second, is)
}

// The confirmation ends between the look at it and the write.
func TestConfirmed_ReadInTheWrite(t *testing.T) {
	b := openBench(t)
	ctx := t.Context()
	accounts := &store.Confirmed{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	entries := &store.Entries{DB: b.db, Tenant: b.stack.Tenant, Clock: clock.System{}}
	_, err := accounts.SetOwner(ctx, "usr_owner", 1)
	require.NoError(t, err)
	act := store.Act{User: "usr_b"}
	offered := domain.Version{ID: "bkv_1", EntryID: "bke_one", Digest: digestOf("a"), Facts: json.RawMessage("{}"), Origin: domain.Upload, Publisher: "usr_a"}
	entry := func() domain.Entry {
		e, _, err := entries.ByName(ctx, "one")
		require.NoError(t, err)
		return e
	}
	_, _, err = b.versions.For(act).Add(ctx, offered, true)
	require.ErrorIs(t, err, store.ErrUnconfirmed)
	v, _, err := b.versions.For(store.Act{User: "usr_owner", Owner: true}).Add(ctx, offered, false)
	require.NoError(t, err)
	_, err = b.versions.For(act).Check(ctx, v, "usr_b", false, nil)
	require.ErrorIs(t, err, store.ErrUnconfirmed)
	_, _, err = entries.For(act).Choose(ctx, entry(), 1, []string{domain.Offered})
	require.ErrorIs(t, err, store.ErrUnconfirmed)
	_, _, err = entries.For(act).Change(ctx, entry())
	require.ErrorIs(t, err, store.ErrUnconfirmed)
	require.Nil(t, entry().Current)
	require.Equal(t, int64(1), entry().Revision)

	// The yes is sent twice, and the owner takes it back in between.
	twice := &store.Confirmed{DB: b.twice(t, func() {
		did, err := accounts.End(ctx, "usr_b", domain.Removed, time.Now().UnixMilli())
		require.NoError(t, err)
		require.True(t, did)
	}), Tenant: b.stack.Tenant, Clock: clock.System{}}
	_, err = twice.Confirm(ctx, "bka_1", "usr_b", "usr_owner")
	require.NoError(t, err)
	require.ErrorIs(t, accounts.Allowed(ctx, act), store.ErrUnconfirmed)

	_, err = accounts.Confirm(ctx, "bka_2", "usr_b", "usr_owner")
	require.NoError(t, err)
	_, err = accounts.Confirm(ctx, "bka_3", "usr_b", "usr_owner")
	require.NoError(t, err)
	var live int64
	require.NoError(t, b.db.QueryOne(ctx, rq.Strong, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_confirmed WHERE ended_at IS NULL"}, &live))
	require.Equal(t, int64(1), live)
	// The write commits, the confirmation ends, and the same write comes again: what was done stays done.
	ends := func() {
		_, err := accounts.End(ctx, "usr_b", domain.Removed, time.Now().UnixMilli())
		require.NoError(t, err)
	}
	checked, err := (&store.Versions{DB: b.twice(t, ends), Tenant: b.stack.Tenant, Clock: clock.System{}}).For(act).Check(ctx, v, "usr_b", false, nil)
	require.NoError(t, err)
	require.Equal(t, domain.Checked, checked.State)
	require.Equal(t, int64(1), *entry().Current)

	// The same for a version that becomes current when it is offered. Somebody goes back to version 1 in between.
	_, err = accounts.Confirm(ctx, "bka_4", "usr_b", "usr_owner")
	require.NoError(t, err)
	offered.ID, offered.Digest = "bkv_2", digestOf("b")
	v, fresh, err := (&store.Versions{DB: b.twice(t, func() {
		require.Equal(t, int64(2), *entry().Current)
		_, _, err := entries.Choose(ctx, entry(), 1, []string{domain.Checked})
		require.NoError(t, err)
		ends()
	}), Tenant: b.stack.Tenant, Clock: clock.System{}}).For(act).Add(ctx, offered, true)
	require.NoError(t, err)
	require.True(t, fresh)
	require.Equal(t, int64(2), v.Number)
	require.Equal(t, int64(1), *entry().Current)
}
