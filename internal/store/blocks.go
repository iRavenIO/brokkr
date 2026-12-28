package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/iRavenIO/odin/pkg/blob"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/sealer"
)

const (
	blockedFolder = "blocked/"
	digestPrefix  = "sha256:"
	blockForm     = 1
	// maxBlock is more than the longest reason takes when it is written as JSON and sealed.
	maxBlock = 16 << 10
)

// ErrForged is an object among the blocks that does not open under the key, or that says something else than its name.
var ErrForged = errors.New("store: the object of a block does not open")

// Block is the record that a digest is blocked. By is who did it, and At is in milliseconds.
type Block struct {
	V      int    `json:"v"`
	Digest string `json:"digest"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     int64  `json:"at"`
}

// BlockObjects is what the blocks ask of the object store.
type BlockObjects interface {
	Objects
	Put(ctx context.Context, key string, r io.Reader, size int64) error
	List(ctx context.Context, prefix, after string) ([]blob.Object, error)
}

// Blocks keeps the record of each blocked digest beside the bundles, sealed, so that a block outlives the database, and nobody
// without the key service can make one.
type Blocks struct {
	Objects func(ctx context.Context) (BlockObjects, error)
	Sealer  Sealer
	Key     string
	Tenant  string
}

func (b *Blocks) names(digest string) (key, bound string) {
	key = blockedFolder + strings.TrimPrefix(digest, digestPrefix)
	return key, b.Tenant + "/brokkr/" + key
}

// Keep writes the record, unless there is one that opens. One that does not open says nothing, so it is written over: a
// forged object keeps no digest from being blocked.
func (b *Blocks) Keep(ctx context.Context, block Block) error {
	block.V = blockForm
	text, err := json.Marshal(block)
	if err != nil {
		return err
	}
	key, bound := b.names(block.Digest)
	sealed, err := b.Sealer.Seal(ctx, b.Key, text, bound)
	if err != nil {
		return err
	}
	objects, err := b.Objects(ctx)
	if err != nil {
		return err
	}
	size := int64(len(sealed))
	fresh, err := objects.PutIfAbsent(ctx, key, strings.NewReader(sealed), size)
	if err != nil || fresh {
		return err
	}
	if _, err = b.Get(ctx, block.Digest); errors.Is(err, ErrForged) {
		return objects.Put(ctx, key, strings.NewReader(sealed), size)
	}
	return err
}

// Get gives the record of a digest. It gives the error not_found when there is none, and ErrForged for one that is not ours.
func (b *Blocks) Get(ctx context.Context, digest string) (Block, error) {
	var block Block
	objects, err := b.Objects(ctx)
	if err != nil {
		return block, err
	}
	key, bound := b.names(digest)
	object, err := objects.Get(ctx, key)
	if err != nil {
		return block, err
	}
	defer func() { _ = object.Close() }()
	sealed, err := io.ReadAll(io.LimitReader(object, maxBlock+1))
	if err != nil {
		return block, broken(err)
	}
	if len(sealed) > maxBlock {
		return block, ErrForged
	}
	text, err := b.Sealer.Open(ctx, b.Key, string(sealed), bound)
	// Only this error speaks of the object. A key service that is away or refuses says nothing about it.
	if errors.Is(err, sealer.ErrOpen) {
		return block, ErrForged
	}
	if err != nil {
		return block, err
	}
	if json.Unmarshal(text, &block) != nil || block.V != blockForm || block.Digest != digest {
		return Block{}, ErrForged
	}
	return block, nil
}

// Has says whether a digest has a record that opens.
func (b *Blocks) Has(ctx context.Context, digest string) (bool, error) {
	_, err := b.Get(ctx, digest)
	if errs.Is(err, "not_found") || errors.Is(err, ErrForged) {
		return false, nil
	}
	return err == nil, err
}

// List gives up to 1,000 records after a digest, in the order of the digests. Key is the digest that the name says; nobody
// looked whether it is one, or whether the record opens.
func (b *Blocks) List(ctx context.Context, after string) ([]blob.Object, error) {
	objects, err := b.Objects(ctx)
	if err != nil {
		return nil, err
	}
	if after != "" {
		after = blockedFolder + strings.TrimPrefix(after, digestPrefix)
	}
	found, err := objects.List(ctx, blockedFolder, after)
	for i := range found {
		found[i].Key = digestPrefix + strings.TrimPrefix(found[i].Key, blockedFolder)
	}
	return found, err
}
