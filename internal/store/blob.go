package store

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"strings"

	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/logx"

	"github.com/iRavenIO/brokkr/bundle"
)

// An object is the mark of its form, the length of the sealed key in two bytes, the sealed key, and the tar of the files
// in pieces. Each piece is sealed with AES-256-GCM. What binds it is the name of the object, its number, and whether it is
// the last. The key serves one write, so the number alone makes the nonce.
const (
	bundleForm = "ODB1"
	pieceSize  = 1 << 20
	tagSize    = 16
	keySize    = 32
	maxSealed  = 4 << 10
)

// ErrCorrupt is an object that does not open: changed, cut, moved or written by somebody else.
var ErrCorrupt = errors.New("store: the object of a bundle does not open")

// Objects is what Brokkr asks of the object store.
type Objects interface {
	PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (bool, error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
}

// Sealer is the key service.
type Sealer interface {
	Seal(ctx context.Context, key string, plaintext []byte, aad string) (string, error)
	Open(ctx context.Context, key, sealed, aad string) ([]byte, error)
}

// Bundles keeps the files of each bundle once, encrypted, under the digest.
type Bundles struct {
	Objects func(ctx context.Context) (Objects, error)
	Sealer  Sealer
	Key     string
	Tenant  string
}

func (b *Bundles) names(digest string) (key, bound string) {
	key = "bundle/" + strings.TrimPrefix(digest, "sha256:")
	return key, b.Tenant + "/brokkr/" + key
}

// Put keeps the files of a bundle, unless they are there. Those that are there are read, so that nobody is told that a
// bundle is kept which cannot be given back.
func (b *Bundles) Put(ctx context.Context, digest string, files []bundle.File) error {
	key, bound := b.names(digest)
	objects, err := b.Objects(ctx)
	if err != nil {
		return err
	}
	secret := make([]byte, keySize)
	defer clear(secret)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	sealed, err := b.Sealer.Seal(ctx, b.Key, secret, bound)
	if err != nil {
		return err
	}
	if len(sealed) > maxSealed {
		return errors.New("store: the sealed key is too long")
	}
	gcm, err := cipherOf(secret)
	if err != nil {
		return err
	}
	var size count
	if err := writeTar(&size, files); err != nil {
		return err
	}
	head := binary.BigEndian.AppendUint16([]byte(bundleForm), uint16(len(sealed)))
	head = append(head, sealed...)
	pieces := (int64(size) + pieceSize - 1) / pieceSize

	from, to := io.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		w := &sealing{to: to, gcm: gcm, name: bound}
		err := writeTar(w, files)
		if err == nil {
			err = w.end()
		}
		_ = to.CloseWithError(err)
	}()
	fresh, err := objects.PutIfAbsent(ctx, key, io.MultiReader(bytes.NewReader(head), from), int64(len(head))+int64(size)+pieces*tagSize)
	_ = from.CloseWithError(io.ErrClosedPipe)
	<-ended
	if err != nil || fresh {
		return err
	}
	kept, err := b.Get(ctx, digest)
	if err != nil {
		return err
	}
	defer func() { _ = kept.Close() }()
	_, err = io.Copy(io.Discard, kept)
	return err
}

// Get gives the files of a bundle as a tar. The first piece is opened already, so an object that is missing or wrong at its
// start is known here. The caller closes it.
func (b *Bundles) Get(ctx context.Context, digest string) (io.ReadCloser, error) {
	key, bound := b.names(digest)
	objects, err := b.Objects(ctx)
	if err != nil {
		return nil, err
	}
	object, err := objects.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	r, err := b.open(ctx, object, bound)
	if err != nil {
		_ = object.Close()
		return nil, err
	}
	return r, nil
}

func (b *Bundles) open(ctx context.Context, object io.ReadCloser, bound string) (io.ReadCloser, error) {
	r := &opening{ctx: ctx, from: bufio.NewReader(object), object: object, name: bound}
	head := make([]byte, len(bundleForm)+2)
	if err := r.whole(head); err != nil {
		return nil, err
	}
	length := int(binary.BigEndian.Uint16(head[len(bundleForm):]))
	if string(head[:len(bundleForm)]) != bundleForm || length > maxSealed {
		return nil, r.corrupt()
	}
	sealed := make([]byte, length)
	if err := r.whole(sealed); err != nil {
		return nil, err
	}
	secret, err := b.Sealer.Open(ctx, b.Key, string(sealed), bound)
	if err != nil {
		var known *errs.Error
		if errors.As(err, &known) {
			return nil, err
		}
		return nil, r.corrupt()
	}
	defer clear(secret)
	if len(secret) != keySize {
		return nil, r.corrupt()
	}
	if r.gcm, err = cipherOf(secret); err != nil {
		return nil, err
	}
	if r.next(); r.err != nil && r.err != io.EOF {
		return nil, r.err
	}
	return r, nil
}

func cipherOf(secret []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// place gives the nonce of a piece and what the piece is bound to.
func place(name string, number uint64, last bool) (nonce, bound []byte) {
	nonce = binary.BigEndian.AppendUint64(make([]byte, 4, 12), number)
	bound = binary.BigEndian.AppendUint64([]byte(bundleForm+"\x00"+name+"\x00"), number)
	if last {
		return nonce, append(bound, 1)
	}
	return nonce, append(bound, 0)
}

// sealing seals what is written to it. A piece goes out when the next one begins, so the last one is known.
type sealing struct {
	to     io.Writer
	gcm    cipher.AEAD
	name   string
	number uint64
	piece  []byte
}

func (w *sealing) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if len(w.piece) == pieceSize {
			if err := w.out(false); err != nil {
				return 0, err
			}
		}
		part := p[:min(len(p), pieceSize-len(w.piece))]
		w.piece = append(w.piece, part...)
		p = p[len(part):]
	}
	return n, nil
}

func (w *sealing) out(last bool) error {
	nonce, bound := place(w.name, w.number, last)
	_, err := w.to.Write(w.gcm.Seal(nil, nonce, w.piece, bound))
	w.piece, w.number = w.piece[:0], w.number+1
	return err
}

func (w *sealing) end() error { return w.out(true) }

// opening gives out only what was opened and found right.
type opening struct {
	ctx    context.Context
	from   *bufio.Reader
	object io.Closer
	gcm    cipher.AEAD
	name   string
	number uint64
	buf    []byte
	piece  []byte
	err    error
}

func (r *opening) Close() error { return r.object.Close() }

func (r *opening) Read(p []byte) (int, error) {
	for len(r.piece) == 0 && r.err == nil {
		r.next()
	}
	if len(r.piece) == 0 {
		return 0, r.err
	}
	n := copy(p, r.piece)
	r.piece = r.piece[n:]
	return n, nil
}

func (r *opening) next() {
	if r.buf == nil {
		r.buf = make([]byte, pieceSize+tagSize)
	}
	n, last, err := fill(r.from, r.buf)
	if err == nil && !last {
		if _, err = r.from.Peek(1); err == io.EOF {
			last, err = true, nil
		}
	}
	if err != nil {
		r.err = broken(err)
		return
	}
	nonce, bound := place(r.name, r.number, last)
	piece, err := r.gcm.Open(r.buf[:0], nonce, r.buf[:n], bound)
	if err != nil {
		r.err = r.corrupt()
		return
	}
	r.piece, r.number = piece, r.number+1
	if last {
		r.err = io.EOF
	}
}

func (r *opening) corrupt() error {
	logx.Event(r.ctx, "bundles.corrupt", logx.ErrorKind("object"))
	return ErrCorrupt
}

// whole fills b, or says that the object is too short.
func (r *opening) whole(b []byte) error {
	n, _, err := fill(r.from, b)
	if err != nil {
		return broken(err)
	}
	if n < len(b) {
		return r.corrupt()
	}
	return nil
}

// fill reads until b is full or the object ends. Only a plain io.EOF is an end. A connection that broke gives another
// error, also io.ErrUnexpectedEOF, which io.ReadFull would make of a short end as well.
func fill(from io.Reader, b []byte) (n int, end bool, err error) {
	for n < len(b) {
		m, err := from.Read(b[n:])
		n += m
		if err == io.EOF {
			return n, true, nil
		}
		if err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

// broken is the error of a store that broke off. It says nothing about the object.
func broken(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return errs.New("store_unavailable", map[string]any{"store": "object"})
}

type count int64

func (c *count) Write(p []byte) (int, error) {
	*c += count(len(p))
	return len(p), nil
}

// writeTar writes the same bytes for the same files.
func writeTar(to io.Writer, files []bundle.File) error {
	out := tar.NewWriter(to)
	for _, f := range files {
		mode := int64(0o644)
		if f.Runs() {
			mode = 0o755
		}
		if err := out.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Path, Mode: mode, Size: int64(len(f.Content))}); err != nil {
			return err
		}
		if _, err := out.Write(f.Content); err != nil {
			return err
		}
	}
	return out.Close()
}
