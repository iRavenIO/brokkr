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
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/testkit"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

// The answer and the event follow from whether this choice was stored, and not from what is current when it is answered.
func TestChoose_ToldOnceWhenStored(t *testing.T) {
	authz.RegisterRole("admin", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check")
	for name, c := range map[string]struct {
		// changed is what the write says, and noted whether an earlier sending of it was stored.
		changed, noted int
		// current and revision are those of the entry after the write. Before it, nothing is current at revision 1.
		current  any
		revision int
		code     string
		events   int
	}{
		"stored":                          {1, 1, 2, 2, "", 1},
		"stored, and changed since":       {1, 1, 1, 3, "", 1},
		"sent twice, and changed between": {0, 1, 1, 3, "", 1},
		"somebody else chose the same":    {0, 0, 2, 2, "", 0},
		"somebody was faster":             {0, 0, 1, 2, "version_conflict", 0},
		"another state":                   {0, 0, nil, 1, "version_state", 0},
	} {
		wrote := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			answer := func(all ...any) { _ = json.NewEncoder(w).Encode(map[string]any{"results": all}) }
			if strings.HasPrefix(r.URL.Path, "/db/execute") {
				wrote = true
				one := map[string]any{"rows_affected": c.changed}
				answer(one, one, one)
				return
			}
			row := []any{"bke_1", "forms", "skill", "other", `{"en":{"title":"x","description":""}}`, "[]", "[]", nil, 1, "other", 1, 1}
			switch sql := string(b); {
			case strings.Contains(sql, "FROM brokkr_entry_change"):
				row = []any{c.noted}
			case strings.Contains(sql, "FROM brokkr_owner"):
				row = []any{1}
			case strings.Contains(sql, "FROM brokkr_version"):
				row = []any{"bkv_2", "bke_1", 2, "sha256:0", 1, 1, "", "", "", "{}", `{"kind":"upload"}`, "checked", "other", 1, "x", 1, 0, "[]", nil, nil, ""}
			case wrote:
				row[7], row[8] = c.current, c.revision
			}
			answer(map[string]any{"columns": make([]string, len(row)), "types": make([]string, len(row)), "values": [][]any{row}})
		}))
		t.Cleanup(server.Close)
		db, err := rq.Open(server.URL)
		require.NoError(t, err)
		told := testkit.Queue("tnt_1", testkit.Clock(clock.System{}.Now()))
		s := &Service{Entries: &store.Entries{DB: db, Clock: clock.System{}}, Store: &store.Versions{DB: db}, Queue: told,
			Unchecked: func() bool { return false }, MayCheck: func(credential.Caller, domain.Version) (bool, error) { return false, nil },
			// The database of this test says yes to every question about the account.
			Account: func(context.Context, credential.Caller) (store.Act, error) {
				return store.Act{User: "me", Owner: true}, nil
			}}
		r := httptest.NewRequestWithContext(credential.With(t.Context(), credential.Caller{Kind: credential.User, User: "me", Role: "admin"}),
			http.MethodPost, "/", strings.NewReader(`{"version":2}`))
		r.SetPathValue("name", "forms")
		w := httptest.NewRecorder()
		err = s.choose(w, r)
		if c.code == "" {
			require.NoError(t, err, name)
			require.Equal(t, 200, w.Code, name)
		} else {
			require.Equal(t, c.code, known(t, err).Code, name)
		}
		require.Len(t, told.Sent(current), c.events, name)
	}
}
