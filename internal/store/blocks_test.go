package store

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/blob"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/sealer"
)

func (m memory) Put(_ context.Context, key string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	m[key] = b
	return err
}

func (m memory) List(_ context.Context, prefix, after string) ([]blob.Object, error) {
	var out []blob.Object
	for _, key := range slices.Sorted(maps.Keys(m)) {
		if strings.HasPrefix(key, prefix) && key > after {
			out = append(out, blob.Object{Key: key})
		}
	}
	return out, nil
}

// service is a key service that says what the real one says.
type service struct {
	words
	err error
}

func (s service) Open(ctx context.Context, key, sealed, aad string) ([]byte, error) {
	plain, err := s.words.Open(ctx, key, sealed, aad)
	if s.err != nil {
		return nil, s.err
	}
	if err != nil {
		return nil, sealer.ErrOpen
	}
	return plain, nil
}

func blocksOf(m memory, err error) *Blocks {
	return &Blocks{Objects: func(context.Context) (BlockObjects, error) { return m, nil }, Sealer: service{err: err}, Key: "k", Tenant: "tnt_1"}
}

func TestBlocks_KeptOnceAndNotMadeByOthers(t *testing.T) {
	ctx, m := t.Context(), memory{}
	blocks := blocksOf(m, nil)
	a, b := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	_, err := blocks.Get(ctx, a)
	require.True(t, errs.Is(err, "not_found"))
	has, err := blocks.Has(ctx, a)
	require.NoError(t, err)
	require.False(t, has)

	// The longest reason fits, also when each letter is written in the longest way.
	first := Block{Digest: a, Reason: strings.Repeat("\U0001F525", 500), By: "usr_1", At: 1}
	require.NoError(t, blocks.Keep(ctx, first))
	require.NoError(t, blocks.Keep(ctx, Block{Digest: a, Reason: "later", By: "usr_2", At: 2}))
	kept, err := blocks.Get(ctx, a)
	require.NoError(t, err)
	first.V = 1
	require.Equal(t, first, kept)
	require.Contains(t, m, "blocked/"+strings.Repeat("a", 64))

	// A record of another digest, a text that nobody sealed, and one without an end.
	for name, content := range map[string]string{"moved": string(m["blocked/"+strings.Repeat("a", 64)]), "not sealed": `{"v":1,"digest":"` + b + `"}`,
		"long": strings.Repeat("x", maxBlock+1), "empty": ""} {
		m["blocked/"+strings.Repeat("b", 64)] = []byte(content)
		_, err = blocks.Get(ctx, b)
		require.ErrorIs(t, err, ErrForged, name)
		has, err = blocks.Has(ctx, b)
		require.NoError(t, err)
		require.False(t, has, name)
	}
	found, err := blocks.List(ctx, a)
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, b, found[0].Key)

	// A forged object keeps no digest from being blocked. A key service that is away does not make a record a forged one.
	for _, away := range []error{sealer.ErrRefused, errs.New("key_service_unavailable"), errors.New("other")} {
		before := string(m["blocked/"+strings.Repeat("a", 64)])
		require.ErrorIs(t, blocksOf(m, away).Keep(ctx, Block{Digest: a}), away)
		require.Equal(t, before, string(m["blocked/"+strings.Repeat("a", 64)]))
		_, err = blocksOf(m, away).Has(ctx, a)
		require.ErrorIs(t, err, away)
	}
	require.NoError(t, blocks.Keep(ctx, Block{Digest: b, Reason: "x"}))
	has, err = blocks.Has(ctx, b)
	require.NoError(t, err)
	require.True(t, has)
}
