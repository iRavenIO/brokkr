package entries

import (
	"bytes"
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

// What the writes of a database find.
const (
	first    = iota // nobody was faster
	faster          // somebody was faster
	repeated        // the write was sent twice, and the first one is stored
)

// always is a database in which every read of an entry or a version gives the next of the rows, or the last one.
func always(t *testing.T, writes int, rows ...[]any) *rq.DB {
	t.Helper()
	at := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/db/execute") {
			var sent []any
			_ = json.Unmarshal(body, &sent)
			results := []any{}
			for range sent {
				results = append(results, map[string]any{"rows_affected": map[bool]int{true: 1}[writes == first]})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
			return
		}
		var answer map[string]any
		if bytes.Contains(body, []byte("brokkr_entry_change")) {
			answer = map[string]any{"columns": []string{""}, "types": []string{""}, "values": [][]any{{map[bool]int{true: 1}[writes == repeated]}}}
		} else {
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
		writes int
		rows   [][]any
		code   string
	}{
		"nobody was":                                                  {member, first, [][]any{row(me, 1), row(me, 2)}, ""},
		"a member lost the entry":                                     {member, faster, [][]any{row(me, 1), row(other, 2)}, "forbidden"},
		"a guest lost the entry":                                      {guest, faster, [][]any{row(me, 1), row(other, 2)}, "not_found"},
		"somebody is every time":                                      {member, faster, [][]any{row(me, 1), row(me, 5)}, "version_conflict"},
		"it was sent twice, and somebody changed it since":            {member, repeated, [][]any{row(me, 1), row(me, 3)}, ""},
		"it was sent twice, and somebody took it from a member":       {member, repeated, [][]any{row(me, 1), row(other, 3)}, ""},
		"it was sent twice, and somebody took the entry from a guest": {guest, repeated, [][]any{row(me, 1), row(other, 3)}, "not_found"},
	} {
		told := &heard{}
		s := &Service{Store: &store.Entries{DB: always(t, c.writes, c.rows...), Tenant: "tnt_1", Clock: clock.System{}}, Queue: told}
		ctx, leave := context.WithCancel(credential.With(t.Context(), c.caller))
		defer leave()
		r := httptest.NewRequestWithContext(ctx, http.MethodPatch, "/brokkr/v1/entries/forms", strings.NewReader(`{"keywords":["a"]}`))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("name", "forms")
		w := httptest.NewRecorder()
		err := s.change(w, r)
		if c.writes == faster {
			require.Empty(t, told.subjects, name)
		} else {
			require.Equal(t, []string{changed}, told.subjects, name)
		}
		if c.code == "" {
			require.NoError(t, err, name)
			continue
		}
		var e *errs.Error
		require.ErrorAs(t, err, &e, name)
		require.Equal(t, c.code, e.Code, name)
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
	version := []any{"bkv_3", "bke_1", 3, "sha256:0", 1, 1, "", "", "", "{}", `{"kind":"upload"}`, "checked", "me", 1, "other", 1, 0, "[]", nil, nil, ""}
	told, asked := &heard{}, 0
	db := always(t, first, entry, version, entry)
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
