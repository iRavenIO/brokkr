package pass

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/blob"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/sealer"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

// world is a database with some blocked digests and one version that is not blocked, a bucket of records, and a key service.
type world struct {
	blocked int
	open    string
	names   []string
	noKey   bool
	opened  int
}

func digestOf(n int) string { return fmt.Sprintf("sha256:%064d", n) }

func (w *world) ServeHTTP(to http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	rows, width := [][]any{}, 1
	switch sql := string(b); {
	case strings.Contains(sql, "COUNT(DISTINCT"):
		rows, width = [][]any{{w.blocked, 0}}, 2
	case strings.Contains(sql, "SELECT DISTINCT digest") && w.open != "":
		rows = [][]any{{w.open}}
	}
	_ = json.NewEncoder(to).Encode(map[string]any{"results": []any{
		map[string]any{"columns": make([]string, width), "types": make([]string, width), "values": rows}}})
}

type bucket struct {
	store.BlockObjects
	w *world
}

func (b bucket) List(_ context.Context, prefix, after string) (out []blob.Object, err error) {
	for _, name := range b.w.names {
		if key := prefix + strings.TrimPrefix(name, "sha256:"); key > after && len(out) < listed {
			out = append(out, blob.Object{Key: key})
		}
	}
	return out, nil
}

func (b bucket) Get(_ context.Context, key string) (io.ReadCloser, error) {
	b.w.opened++
	return io.NopCloser(strings.NewReader(`{"v":1,"digest":"sha256:` + strings.TrimPrefix(key, "blocked/") + `"}`)), nil
}

type keys struct {
	store.Sealer
	w *world
}

func (k keys) Open(_ context.Context, _, sealed, _ string) ([]byte, error) {
	if k.w.noKey {
		return nil, sealer.ErrOpen
	}
	return []byte(sealed), nil
}

type said struct {
	blocked      []string
	forged, many []bool
}

func passOf(t *testing.T, w *world) (*Pass, *said) {
	t.Helper()
	s := httptest.NewServer(w)
	t.Cleanup(s.Close)
	db, err := rq.Open(s.URL)
	require.NoError(t, err)
	out := &said{}
	return &Pass{Versions: &store.Versions{DB: db}, Blocks: &store.Blocks{Sealer: keys{w: w},
		Objects: func(context.Context) (store.BlockObjects, error) { return bucket{w: w}, nil }},
		Block: func(_ context.Context, b store.Block) error {
			require.Equal(t, By, b.By)
			out.blocked = append(out.blocked, b.Digest)
			return nil
		},
		Forged: func(_ context.Context, on bool) { out.forged = append(out.forged, on) },
		Many:   func(_ context.Context, on bool) { out.many = append(out.many, on) }}, out
}

func TestRun_TellsOfManyAtTheBound(t *testing.T) {
	w := &world{}
	p, told := passOf(t, w)
	for _, w.blocked = range []int{0, domain.ManyBlocked - 1, domain.ManyBlocked, domain.ManyBlocked + 1} {
		require.NoError(t, p.Run(t.Context()))
	}
	require.Equal(t, []bool{false, false, true, true}, told.many)
}

// A key service that lacks its key for a while makes no record a forged one for good.
func TestRun_TheKeyComesBack(t *testing.T) {
	w := &world{noKey: true, open: digestOf(150)}
	for n := range 151 {
		w.names = append(w.names, digestOf(n))
	}
	p, told := passOf(t, w)
	require.NoError(t, p.Run(t.Context()))
	require.Empty(t, told.blocked)
	require.Equal(t, 151, w.opened)

	w.noKey = false
	require.NoError(t, p.Run(t.Context()))
	require.Equal(t, []string{digestOf(150)}, told.blocked)
	require.Equal(t, 151+1+again, w.opened)
	require.NoError(t, p.Run(t.Context()))
	require.Equal(t, []bool{true, true, false}, told.forged)

	// What opened is not opened again, but for the one that a version waits for.
	w.opened = 0
	require.NoError(t, p.Run(t.Context()))
	require.Equal(t, 1, w.opened)
}

// More records than one pass opens. Those that do not open keep no other from its look.
func TestRun_GoesOnInTheNextPass(t *testing.T) {
	w := &world{noKey: true}
	for n := range looks + 1 {
		w.names = append(w.names, digestOf(n))
	}
	p, told := passOf(t, w)
	require.NoError(t, p.Run(t.Context()))
	require.Equal(t, looks, w.opened)
	require.NoError(t, p.Run(t.Context()))
	require.Equal(t, looks+again+1, w.opened)
	require.Equal(t, []bool{true, true}, told.forged)
}
