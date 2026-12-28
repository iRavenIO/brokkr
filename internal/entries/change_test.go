package entries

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
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

type heard struct {
	subjects []string
	gone     bool
}

func (h *heard) Publish(ctx context.Context, subject string, _ queue.Actor, _ any) error {
	h.subjects = append(h.subjects, subject)
	h.gone = h.gone || ctx.Err() != nil
	return nil
}

// always is a database in which every read gives the next of the rows, or the last one, and every write finds that
// somebody was faster while lost is true.
func always(t *testing.T, lost bool, rows ...[]any) *rq.DB {
	t.Helper()
	at := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		answer := map[string]any{"rows_affected": 1}
		if lost {
			answer["rows_affected"] = 0
		}
		if strings.HasPrefix(r.URL.Path, "/db/query") {
			answer = map[string]any{"columns": make([]string, len(rows[at])), "types": make([]string, len(rows[at])), "values": [][]any{rows[at]}}
			at = min(at+1, len(rows)-1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{answer}})
	}))
	t.Cleanup(s.Close)
	db, err := rq.Open(s.URL)
	require.NoError(t, err)
	return db
}

func row(owner string, revision int) []any {
	return []any{"bke_1", "forms", "skill", owner, `{"en":{"title":"x","description":""}}`, "[]", "[]", nil, revision, owner, 1, 1}
}

// The rights are asked again of the entry as somebody else left it.
func TestChange_WhenSomebodyWasFaster(t *testing.T) {
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	me, other := ids.New("usr"), ids.New("usr")
	member := credential.Caller{Kind: credential.User, User: me, Role: "developer"}
	guest := credential.Caller{Kind: credential.User, User: me, Attrs: map[string]string{"brokkr_publish": "true"}}
	for name, c := range map[string]struct {
		caller credential.Caller
		lost   bool
		rows   [][]any
		code   string
	}{
		"nobody was":              {member, false, [][]any{row(me, 1), row(me, 2)}, ""},
		"a member lost the entry": {member, true, [][]any{row(me, 1), row(other, 2)}, "forbidden"},
		"a guest lost the entry":  {guest, true, [][]any{row(me, 1), row(other, 2)}, "not_found"},
		"somebody is every time":  {member, true, [][]any{row(me, 1), row(me, 5)}, "version_conflict"},
	} {
		told := &heard{}
		s := &Service{Store: &store.Entries{DB: always(t, c.lost, c.rows...), Tenant: "tnt_1", Clock: clock.System{}}, Queue: told}
		ctx, leave := context.WithCancel(credential.With(t.Context(), c.caller))
		defer leave()
		r := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/brokkr/v1/entries/forms", strings.NewReader(`{"keywords":["a"]}`))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("name", "forms")
		w := httptest.NewRecorder()
		err := s.change(w, r)
		if c.code == "" {
			require.NoError(t, err, name)
			require.Equal(t, []string{changed}, told.subjects, name)
			continue
		}
		var e *errs.Error
		require.ErrorAs(t, err, &e, name)
		require.Equal(t, c.code, e.Code, name)
		require.Empty(t, told.subjects, name)
	}
}

func TestTell_WhenTheCallerIsGone(t *testing.T) {
	told := &heard{}
	ctx, leave := context.WithCancel(t.Context())
	leave()
	(&Service{Queue: told}).tell(ctx, changed, queue.Actor{}, domain.Entry{})
	require.Equal(t, []string{changed}, told.subjects)
	require.False(t, told.gone)
}

// With a current version, whoever may not check it shows the entry to nobody else.
func TestMayCheck_StopsWidening(t *testing.T) {
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	entry := row("me", 1)
	entry[7] = 3
	version := []any{"bkv_3", "bke_1", 3, "sha256:0", 1, 1, "", "", "", "{}", `{"kind":"upload"}`, "checked", "me", 1, "other", 1, 0, "[]"}
	told, asked := &heard{}, 0
	db := always(t, false, entry, version, entry)
	s := &Service{Store: &store.Entries{DB: db, Tenant: "tnt_1", Clock: clock.System{}}, Versions: &store.Versions{DB: db, Tenant: "tnt_1"}, Queue: told,
		MayCheck: func(_ credential.Caller, v domain.Version) (bool, error) {
			asked++
			require.Equal(t, int64(3), v.Number)
			return true, errs.New("self_check")
		}}
	r := httptest.NewRequestWithContext(credential.With(t.Context(), credential.Caller{Kind: credential.User, User: "me", Role: "developer"}),
		http.MethodPatch, "/", strings.NewReader(`{"read":"all_users"}`))
	r.SetPathValue("name", "forms")
	var e *errs.Error
	require.ErrorAs(t, s.change(httptest.NewRecorder(), r), &e)
	require.Equal(t, "self_check", e.Code)
	require.Equal(t, 1, asked)
	require.Empty(t, told.subjects)
}
