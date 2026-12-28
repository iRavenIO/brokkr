package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/bundle"
)

type memory map[string][]byte

func (m memory) PutIfAbsent(_ context.Context, key string, r io.Reader, size int64) (bool, error) {
	if _, found := m[key]; found {
		return false, nil
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return false, err
	}
	if int64(len(b)) != size {
		return false, errors.New("the size is not what was said")
	}
	m[key] = b
	return true, nil
}

func (m memory) Get(_ context.Context, key string) (io.ReadCloser, error) {
	b, found := m[key]
	if !found {
		return nil, errs.New("not_found")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// words is a key service that binds a value to its place and hides nothing.
type words struct{}

func (words) Seal(_ context.Context, key string, plain []byte, aad string) (string, error) {
	return key + "|" + aad + "|" + string(plain), nil
}

func (words) Open(_ context.Context, key, sealed, aad string) ([]byte, error) {
	plain, ok := strings.CutPrefix(sealed, key+"|"+aad+"|")
	if !ok {
		return nil, errors.New("not sealed for this place")
	}
	return []byte(plain), nil
}

func shelfOf(m memory) *Bundles {
	return &Bundles{Objects: func(context.Context) (Objects, error) { return m, nil }, Sealer: words{}, Key: "k", Tenant: "tnt_1"}
}

func digestOf(t *testing.T, files []bundle.File) string {
	t.Helper()
	list, err := bundle.ListOf(files)
	require.NoError(t, err)
	return bundle.Digest(list)
}

func TestBundles_ComeBackAsTheyWere(t *testing.T) {
	// A tar of one file is 512 bytes of head, the content filled up to 512, and 1024 bytes of end.
	const beside = 1536
	for _, size := range []int{0, 1, pieceSize - beside - 512, pieceSize - beside, pieceSize - beside + 1, 2*pieceSize - beside, 3*pieceSize + 7} {
		files := []bundle.File{{Path: "a", Content: bytes.Repeat([]byte{'x'}, size)}}
		m := memory{}
		digest := digestOf(t, files)
		require.NoError(t, shelfOf(m).Put(t.Context(), digest, files), size)
		require.Len(t, m, 1)
		r, err := shelfOf(m).Get(t.Context(), digest)
		require.NoError(t, err, size)
		back, list, err := bundle.Read(r, bundle.Bounds{Files: 1, Bytes: 8 << 20})
		require.NoError(t, err, size)
		require.Equal(t, digest, bundle.Digest(list), size)
		require.True(t, bytes.Equal(files[0].Content, back[0].Content), size)
	}
}

func TestBundles_NamesAndRights(t *testing.T) {
	files := []bundle.File{
		{Path: "SKILL.md", Content: []byte("---\nname: x\n")},
		{Path: strings.Repeat("a", 200) + "/ü.md", Content: []byte("x")},
		{Path: "scripts/run.sh", Content: []byte("#!/bin/sh\n")},
	}
	m, digest := memory{}, digestOf(t, files)
	require.NoError(t, shelfOf(m).Put(t.Context(), digest, files))
	r, err := shelfOf(m).Get(t.Context(), digest)
	require.NoError(t, err)
	_, list, err := bundle.Read(r, bundle.Bounds{Files: 3, Bytes: 1000})
	require.NoError(t, err)
	require.Equal(t, digest, bundle.Digest(list))
}

func TestBundles_AChangedObjectDoesNotOpen(t *testing.T) {
	files := []bundle.File{{Path: "secret.md", Content: bytes.Repeat([]byte("how the team works"), pieceSize/9)}}
	m, digest := memory{}, digestOf(t, files)
	shelf := shelfOf(m)
	require.NoError(t, shelf.Put(t.Context(), digest, files))
	key, _ := shelf.names(digest)
	good := m[key]
	require.NotContains(t, string(good), "how the team works")
	require.NotContains(t, string(good), "secret.md")

	all := func(b *Bundles, digest string) error {
		r, err := b.Get(t.Context(), digest)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r)
		return err
	}
	require.NoError(t, all(shelf, digest))
	head := len(bundleForm) + 2 + len("k|tnt_1/brokkr/bundle/|") + 64 + keySize
	piece := pieceSize + tagSize
	for name, wrong := range map[string][]byte{
		"empty":            {},
		"head cut":         good[:head-1],
		"only a head":      good[:head],
		"last piece gone":  good[:head+2*piece],
		"cut in a piece":   good[:len(good)-1],
		"longer":           append(bytes.Clone(good), 0),
		"pieces changed":   bytes.Join([][]byte{good[:head], good[head+piece : head+2*piece], good[head : head+piece], good[head+2*piece:]}, nil),
		"a piece twice":    bytes.Join([][]byte{good[:head+piece], good[head:]}, nil),
		"one bit at first": flipped(good, head),
		"one bit at last":  flipped(good, len(good)-1),
		"another form":     flipped(good, 3),
		"another key":      flipped(good, head-1),
		"a very long key":  append([]byte(bundleForm+"\xff\xff"), good[6:]...),
	} {
		m[key] = wrong
		require.ErrorIs(t, all(shelf, digest), ErrCorrupt, name)
		require.ErrorIs(t, shelf.Put(t.Context(), digest, files), ErrCorrupt, name)
	}

	other := digestOf(t, []bundle.File{{Path: "b"}})
	moved, _ := shelf.names(other)
	m[moved] = good
	require.ErrorIs(t, all(shelf, other), ErrCorrupt)
	m[key] = good
	elsewhere := shelfOf(m)
	elsewhere.Tenant = "tnt_2"
	require.ErrorIs(t, all(elsewhere, digest), ErrCorrupt)
}

func flipped(b []byte, at int) []byte {
	b = bytes.Clone(b)
	b[at] ^= 1
	return b
}

// breaks is a store whose connection breaks after some bytes.
type breaks struct {
	memory
	after int
	with  error
}

func (b breaks) Get(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(io.MultiReader(bytes.NewReader(b.memory[key][:b.after]), failing{b.with})), nil
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

func TestBundles_ABrokenConnectionIsNoEnd(t *testing.T) {
	files := []bundle.File{{Path: "a", Content: make([]byte, 2*pieceSize)}}
	m, digest := memory{}, digestOf(t, files)
	require.NoError(t, shelfOf(m).Put(t.Context(), digest, files))
	key, _ := shelfOf(m).names(digest)
	head := len(m[key]) - 2*pieceSize - 1536 - 3*tagSize
	for _, with := range []error{io.ErrUnexpectedEOF, errors.New("connection reset")} {
		for _, after := range []int{0, 5, head - 1, head, head + 100, head + pieceSize + tagSize, len(m[key]) - 1, len(m[key])} {
			b := shelfOf(m)
			b.Objects = func(context.Context) (Objects, error) { return breaks{m, after, with}, nil }
			r, err := b.Get(t.Context(), digest)
			if err == nil {
				_, err = io.Copy(io.Discard, r)
			}
			var known *errs.Error
			require.ErrorAs(t, err, &known, "%v after %d", with, after)
			require.Equal(t, "store_unavailable", known.Code)
		}
	}
}

type refusing struct{ memory }

func (refusing) PutIfAbsent(_ context.Context, _ string, r io.Reader, _ int64) (bool, error) {
	_, _ = r.Read(make([]byte, 1))
	return false, errs.New("store_unavailable")
}

// A store that stops reading leaves nothing that waits for it.
func TestBundles_AStoreThatRefuses(t *testing.T) {
	files := []bundle.File{{Path: "a", Content: make([]byte, 2*pieceSize)}}
	b := shelfOf(nil)
	b.Objects = func(context.Context) (Objects, error) { return refusing{}, nil }
	require.Error(t, b.Put(t.Context(), digestOf(t, files), files))
}
