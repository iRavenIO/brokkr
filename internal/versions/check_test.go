package versions

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

// oneVersion is a database with one entry that has one offered version. It does not take a write, and counts them.
func oneVersion(t *testing.T) (*rq.DB, *int) {
	t.Helper()
	writes := 0
	entry := []any{"bke_1", "forms", "skill", "other", `{"en":{"title":"x","description":""}}`, "[]", "[]", nil, 1, "other", 1, 1}
	version := []any{"bkv_1", "bke_1", 1, "sha256:0", 1, 1, "", "", "", "{}", `{"kind":"upload"}`, "offered", "other", 1, nil, nil, 0, "[]", nil, nil, ""}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.HasPrefix(r.URL.Path, "/db/query") {
			writes++
			_, _ = w.Write([]byte(`{"results":[{"error":"no"}]}`))
			return
		}
		row := entry
		if strings.Contains(string(b), "FROM brokkr_version") {
			row = version
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{
			map[string]any{"columns": make([]string, len(row)), "types": make([]string, len(row)), "values": [][]any{row}}}})
	}))
	t.Cleanup(s.Close)
	db, err := rq.Open(s.URL)
	require.NoError(t, err)
	return db, &writes
}

func TestMayCheck_StopsTheCheckAndTheChoice(t *testing.T) {
	authz.RegisterRole("admin", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check")
	errs.Register("account_unconfirmed", 403, "The account is not confirmed.")
	db, writes := oneVersion(t)
	asked := 0
	s := &Service{Entries: &store.Entries{DB: db, Clock: clock.System{}}, Store: &store.Versions{DB: db, Clock: clock.System{}},
		Unchecked: func() bool { return true }, MayCheck: func(_ credential.Caller, v domain.Version) (bool, error) {
			asked++
			require.Equal(t, "bkv_1", v.ID)
			return false, errs.New("self_check")
		}}
	both := func(code string) {
		t.Helper()
		for body, h := range map[string]func(http.ResponseWriter, *http.Request) error{`{"accept":[]}`: s.check, `{"version":1}`: s.choose} {
			r := httptest.NewRequestWithContext(credential.With(t.Context(), credential.Caller{Kind: credential.User, User: "me", Role: "admin"}),
				http.MethodPost, "/", strings.NewReader(body))
			r.SetPathValue("name", "forms")
			r.SetPathValue("number", "1")
			require.Equal(t, code, known(t, h(httptest.NewRecorder(), r)).Code, body)
		}
	}
	both("self_check")
	// The account is asked for too, and stops both.
	s.MayCheck = func(credential.Caller, domain.Version) (bool, error) { return false, nil }
	s.Account = func(context.Context, credential.Caller) (store.Act, error) {
		return store.Act{}, errs.New("account_unconfirmed")
	}
	both("account_unconfirmed")
	require.Equal(t, 2, asked)
	require.Zero(t, *writes)
}

func TestCompare(t *testing.T) {
	of := func(number int64, facts string, all ...string) domain.Version {
		var files []bundle.File
		for i := 0; i < len(all); i += 2 {
			files = append(files, bundle.File{Path: all[i], Content: []byte(all[i+1])})
		}
		list, err := bundle.ListOf(files)
		require.NoError(t, err)
		return domain.Version{Number: number, List: string(list), Facts: json.RawMessage(facts)}
	}
	first := of(1, `{"files":3,"hosts":["a"],"scripts":["x"]}`, "same", "1", "changed", "1", "gone", "1")
	second := of(2, `{"files":3,"hosts":["a","b"]}`, "same", "1", "changed", "2", "new", "1")
	d, err := compare(first, second)
	require.NoError(t, err)
	require.Equal(t, int64(1), *d.From)
	require.Equal(t, int64(2), d.To)
	require.Len(t, d.Added, 1)
	require.Equal(t, "new", d.Added[0].Path)
	require.Len(t, d.Removed, 1)
	require.Equal(t, "gone", d.Removed[0].Path)
	require.Len(t, d.Changed, 1)
	require.Equal(t, "changed", d.Changed[0].Path)
	require.NotEqual(t, d.Changed[0].From, d.Changed[0].To)
	require.Equal(t, map[string]changedFact{"hosts": {json.RawMessage(`["a"]`), json.RawMessage(`["a","b"]`)},
		"scripts": {json.RawMessage(`["x"]`), nil}}, d.Facts)

	d, err = compare(domain.Version{}, first)
	require.NoError(t, err)
	require.Nil(t, d.From)
	require.Len(t, d.Added, 3)
	require.Len(t, d.Facts, 3)
}
