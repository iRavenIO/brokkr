package bundle

import (
	"archive/tar"
	"bufio"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Bounds are the most that Read takes: the number of files, and the sum of their sizes in bytes.
type Bounds struct {
	Files int
	Bytes int64
}

const (
	mostFiles = 1 << 20
	mostBytes = 1 << 40

	// The headers of an archive need room beside the files: for each file a few folders and long names, and once
	// the padding at the end.
	roomForFile = 8 << 10
	roomAtEnd   = 1 << 20
)

var errFull = errors.New("the archive is larger than its bound")

// Read takes the files out of a tar, or out of a tar in gzip, and gives them with their list, sorted by path. The
// error is a *Refusal when the archive breaks a rule. It reads no further than the bounds allow.
func Read(archive io.Reader, bounds Bounds) ([]File, List, error) {
	if bounds.Files < 1 || bounds.Files > mostFiles || bounds.Bytes < 1 || bounds.Bytes > mostBytes {
		return nil, "", fmt.Errorf("the bounds %+v are out of range", bounds)
	}
	room := bounds.Bytes + int64(bounds.Files)*roomForFile + roomAtEnd
	outer := &source{from: archive, left: room}
	inner := &source{from: outer, left: room}
	files, path, err := readAll(outer, inner, bounds)
	var refusal *Refusal
	switch {
	case err == nil:
	case errors.As(err, &refusal):
		return nil, "", err
	case outer.full || inner.full:
		return nil, "", refuse(path, TooManyBytes)
	case outer.err != nil:
		return nil, "", fmt.Errorf("read the archive: %w", outer.err)
	default:
		return nil, "", refuse(path, ArchiveBroken)
	}
	list, err := ListOf(files)
	if err != nil {
		return nil, "", err
	}
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
	return files, list, nil
}

// readAll also gives the path at which it stopped.
func readAll(outer, inner *source, bounds Bounds) (files []File, path string, err error) {
	start := bufio.NewReader(outer)
	inner.from = start
	if magic, _ := start.Peek(2); string(magic) == "\x1f\x8b" {
		if inner.from, err = gzip.NewReader(start); err != nil {
			return nil, "", err
		}
	}
	left := bounds.Bytes
	in := tar.NewReader(inner)
	for {
		head, err := in.Next()
		if err == io.EOF {
			return files, "", inner.end()
		}
		// ErrInsecurePath comes with a good header, and the rules on paths are stricter.
		if err != nil && !errors.Is(err, tar.ErrInsecurePath) {
			return nil, path, err
		}
		path = head.Name
		if head.Typeflag == tar.TypeDir && head.Size == 0 {
			if err := checkPath(strings.TrimSuffix(path, "/")); err != nil {
				return nil, path, err
			}
			continue
		}
		if err := checkPath(path); err != nil {
			return nil, path, err
		}
		if head.Typeflag != tar.TypeReg || isSparse(head) {
			return nil, path, refuse(path, NotPlainFile)
		}
		if len(files) == bounds.Files {
			return nil, path, refuse(path, TooManyFiles)
		}
		if head.Size > left {
			return nil, path, refuse(path, TooManyBytes)
		}
		content, err := io.ReadAll(in)
		if err != nil {
			return nil, path, err
		}
		left -= int64(len(content))
		file := File{Path: path, Content: content}
		if head.Mode&0o111 != 0 && !file.Runs() {
			return nil, path, refuse(path, RunsNoScript)
		}
		files = append(files, file)
	}
}

// isSparse finds a file whose holes are not in the archive.
func isSparse(head *tar.Header) bool {
	for key := range head.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return true
		}
	}
	return false
}

// source counts what is read and stops at its bound.
type source struct {
	from io.Reader
	left int64
	full bool
	done bool
	err  error
}

func (s *source) Read(p []byte) (int, error) {
	if s.full {
		return 0, errFull
	}
	if int64(len(p)) > s.left+1 {
		p = p[:s.left+1]
	}
	n, err := s.from.Read(p)
	if int64(n) > s.left {
		s.full = true
		return int(s.left), errFull
	}
	s.left -= int64(n)
	switch {
	case err == io.EOF && n > 0:
		return n, nil
	case err == io.EOF:
		s.done = true
	case err != nil:
		s.err = err
	}
	return n, err
}

// end is called where the tar reader stopped. An archive that was cut between two files has no end mark, and what
// follows the mark can only be padding: another program could read more files there.
func (s *source) end() error {
	if s.done {
		return io.ErrUnexpectedEOF
	}
	block := make([]byte, 4096)
	for {
		n, err := s.Read(block)
		for _, b := range block[:n] {
			if b != 0 {
				return tar.ErrHeader
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
