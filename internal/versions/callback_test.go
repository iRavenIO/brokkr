package versions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/blob"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/testkit"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

// bucket takes objects, or is away.
type bucket struct {
	store.BlockObjects
	away bool
	kept []string
}

func (b *bucket) PutIfAbsent(_ context.Context, key string, r io.Reader, _ int64) (bool, error) {
	if b.away {
		return false, errs.New("store_unavailable", map[string]any{"store": "object"})
	}
	_, err := io.Copy(io.Discard, r)
	b.kept = append(b.kept, key)
	return true, err
}

func (b *bucket) List(context.Context, string, string) ([]blob.Object, error) { return nil, nil }

func (b *bucket) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, errs.New("not_found")
}

type open struct{}

func (open) Seal(_ context.Context, _ string, plain []byte, _ string) (string, error) {
	return string(plain), nil
}
func (open) Open(_ context.Context, _, sealed, _ string) ([]byte, error) { return []byte(sealed), nil }

func TestCallBack_WhatStopsIt(t *testing.T) {
	authz.RegisterRole("owner", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check", "brokkr.block")
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	db, writes := oneVersion(t)
	at := testkit.Clock(clock.System{}.Now())
	told, objects := testkit.Queue("tnt_1", at), &bucket{}
	s := &Service{Entries: &store.Entries{DB: db, Clock: at}, Store: &store.Versions{DB: db, Clock: at}, Queue: told, Clock: at,
		MayWithdraw: func(credential.Caller, domain.Version) error { return errs.New("forbidden") },
		Blocks:      &store.Blocks{Objects: func(context.Context) (store.BlockObjects, error) { return objects, nil }, Sealer: open{}, Key: "k", Tenant: "tnt_1"}}
	call := func(h func(http.ResponseWriter, *http.Request) error, user, role, body string) *errs.Error {
		t.Helper()
		r := httptest.NewRequestWithContext(credential.With(t.Context(), credential.Caller{Kind: credential.User, User: user, Role: role}),
			http.MethodPost, "/", strings.NewReader(body))
		r.SetPathValue("name", "forms")
		r.SetPathValue("number", "1")
		return known(t, h(httptest.NewRecorder(), r))
	}
	const why = `{"reason":"it deletes files"}`
	require.Equal(t, "forbidden", call(s.withdraw, "me", "owner", why).Code)
	require.Equal(t, "forbidden", call(s.block, "other", "developer", why).Code)
	for _, body := range []string{`{}`, `{"reason":" "}`, `{"reason":"` + strings.Repeat("x", 501) + `"}`} {
		require.Equal(t, "invalid_request", call(s.block, "me", "owner", body).Code)
	}
	objects.away = true
	require.Equal(t, "block_not_done", call(s.block, "me", "owner", why).Code)
	require.Zero(t, *writes)
	require.Empty(t, objects.kept)

	// The object store takes it and the database does not.
	objects.away = false
	e := call(s.block, "me", "owner", why)
	require.Equal(t, "block_recorded", e.Code)
	require.Equal(t, 503, e.Status)
	require.Contains(t, e.Message, "within a minute")
	require.NotZero(t, *writes)
	require.Equal(t, []string{"blocked/0"}, objects.kept)
	require.Empty(t, told.Sent(""))
}

// Nothing is published at the bound, and everything below it.
func TestOffer_AtTheBoundOfBlocks(t *testing.T) {
	kept := errors.New("the files are kept")
	for count, want := range map[int]string{domain.MaxBlocked - 1: "", domain.MaxBlocked: "too_many_blocked"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			row := []any{0}
			if strings.Contains(string(b), "state = 'blocked'") {
				row = []any{count, 0}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{
				map[string]any{"columns": make([]string, len(row)), "types": make([]string, len(row)), "values": [][]any{row}}}})
		}))
		t.Cleanup(server.Close)
		db, err := rq.Open(server.URL)
		require.NoError(t, err)
		s := &Service{Store: &store.Versions{DB: db},
			Blocks:  &store.Blocks{Objects: func(context.Context) (store.BlockObjects, error) { return &bucket{}, nil }, Sealer: open{}},
			Bundles: &store.Bundles{Objects: func(context.Context) (store.Objects, error) { return nil, kept }}}
		_, _, err = s.offer(t.Context(), store.Act{}, domain.Version{Digest: "sha256:0"}, nil)
		if want == "" {
			require.ErrorIs(t, err, kept)
			continue
		}
		require.Equal(t, want, known(t, err).Code)
	}
}
