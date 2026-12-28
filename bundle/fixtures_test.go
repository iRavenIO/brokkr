package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "write the archives of testdata again")

// caseFile is testdata/cases.json, which a library in another language can use as it is.
type caseFile struct {
	Unicode  string        `json:"unicode"`
	Archives []archiveCase `json:"archives"`
	Folders  []folderCase  `json:"folders"`
}

type archiveCase struct {
	File   string `json:"file"`
	Files  int    `json:"max_files"`
	Bytes  int64  `json:"max_bytes"`
	Digest string `json:"digest,omitempty"`
	Rule   Rule   `json:"rule,omitempty"`
	Path   string `json:"path,omitempty"`
}

type folderCase struct {
	Folder string `json:"folder"`
	Digest string `json:"digest"`
	Rule   Rule   `json:"rule,omitempty"`
	Path   string `json:"path,omitempty"`
}

func readCases(t *testing.T) caseFile {
	t.Helper()
	text, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c caseFile
	in := json.NewDecoder(bytes.NewReader(text))
	in.DisallowUnknownFields()
	if err := in.Decode(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func plainFiles(t testing.TB) []File {
	t.Helper()
	var files []File
	for _, path := range []string{"SKILL.md", "references/words.md", "scripts/hello.sh"} {
		content, err := os.ReadFile(filepath.Join("testdata/folders/plain", path))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, File{Path: path, Content: content})
	}
	return files
}

type entry struct {
	tar.Header
	content string
}

func file(path, content string) entry {
	return entry{Header: tar.Header{Name: path, Mode: 0o644, Typeflag: tar.TypeReg}, content: content}
}

func special(kind byte, path, to string) entry {
	return entry{Header: tar.Header{Name: path, Linkname: to, Mode: 0o644, Typeflag: kind}}
}

func pack(t testing.TB, entries ...entry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		head := e.Header
		head.Size = int64(len(e.content))
		if err := w.WriteHeader(&head); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func zip(t testing.TB, content []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// rename puts another path into the header of the first entry, for paths that the tar writer does not write. Both
// must have the same length.
func rename(t testing.TB, archive []byte, from, to string) []byte {
	t.Helper()
	if len(from) != len(to) || !bytes.HasPrefix(archive, []byte(from)) {
		t.Fatalf("cannot rename %q to %q", from, to)
	}
	archive = slices.Clone(archive)
	copy(archive, to)
	return sign(archive)
}

// sign writes the check sum of the first header again.
func sign(archive []byte) []byte {
	copy(archive[148:156], "        ")
	sum := 0
	for _, b := range archive[:512] {
		sum += int(b)
	}
	digits := []byte("000000\x00 ")
	for i := 5; i >= 0; i-- {
		digits[i] = byte('0' + sum%8)
		sum /= 8
	}
	copy(archive[148:156], digits)
	return archive
}

// archives builds the archives of testdata.
func archives(t *testing.T) map[string][]byte {
	plain := plainFiles(t)
	skill, words, script := file("SKILL.md", string(plain[0].Content)), file("references/words.md", string(plain[1].Content)), file("scripts/hello.sh", string(plain[2].Content))
	script.Mode = 0o755

	other := []entry{script, words, skill}
	for i := range other {
		other[i].ModTime = time.Unix(1_700_000_000+int64(i), 0)
		other[i].Uname, other[i].Uid = "somebody", 1000+i
	}
	other = slices.Insert(other, 0, special(tar.TypeDir, "scripts/", ""), special(tar.TypeDir, "references/", ""))

	program := file("tool", "\x7fELF\x02\x01\x01")
	program.Mode = 0o755
	script.Mode = 0o644

	one := func(path string) []byte { return pack(t, skill, file(path, "x\n")) }
	two := func(a, b string) []byte { return pack(t, skill, file(a, "a\n"), file(b, "b\n")) }

	sparse := file("data", "x\n")
	sparse.Name, sparse.PAXRecords = "data", map[string]string{"BROKKR.sparse.xx": "1"}
	holes := bytes.Replace(pack(t, sparse), []byte("BROKKR.sparse.xx=1"), []byte("GNU.sparse.name=yy"), 1)

	many := []entry{skill}
	for i := range 8 {
		many = append(many, file("file-"+string(rune('0'+i)), ""))
	}

	return map[string][]byte{
		"plain.tar":                 pack(t, skill, words, script),
		"other-order.tar":           pack(t, other...),
		"plain.tar.gz":              zip(t, pack(t, skill, words, script)),
		"letters.tar":               pack(t, skill, file("references/größe-語.md", "x\n")),
		"path-absolute.tar":         one("/etc/passwd"),
		"path-drive.tar":            one("C:/x"),
		"path-parent.tar":           one("../x"),
		"path-parent-inside.tar":    one("a/../../x"),
		"path-dot.tar":              one("./x"),
		"path-empty-part.tar":       one("a//x"),
		"path-dot-at-end.tar":       one("a./x"),
		"path-space-at-end.tar":     one("a "),
		"path-colon.tar":            one("ab:c"),
		"path-device.tar":           one("docs/aux.md"),
		"path-short-name.tar":       one("LONGNA~1.MD"),
		"path-line-feed.tar":        one("a\n" + strings.Repeat("0", 64) + "  b"),
		"path-control-c1.tar":       one("a\u0085b"),
		"path-line-separator.tar":   one("a\u2028b"),
		"path-backslash.tar":        one(`a\b`),
		"path-not-nfc.tar":          one("e\u0301.md"),
		"path-not-utf8.tar":         rename(t, pack(t, file("a-b", "x\n")), "a-b", "a\xffb"),
		"path-too-long.tar":         one(strings.Repeat("a", 256)),
		"path-longest.tar":          one(strings.Repeat("a", 255)),
		"folder-parent.tar":         pack(t, skill, special(tar.TypeDir, "../x/", "")),
		"equal-twice.tar":           two("a", "a"),
		"equal-case.tar":            two("Readme.md", "README.md"),
		"equal-full-folding.tar":    two("straße", "STRASSE"),
		"equal-compatible.tar":      two("ﬁle", "file"),
		"path-angstrom.tar":         one("\u212Bk"),
		"equal-marks.tar":           two("\u1FB3\u0323", "\u03B1\u0323\u03B9"),
		"equal-folders.tar":         two("Docs/a", "docs/b"),
		"file-is-folder.tar":        two("a", "a/b"),
		"link-symbolic.tar":         pack(t, skill, special(tar.TypeSymlink, "x", "/etc/passwd")),
		"link-hard.tar":             pack(t, skill, special(tar.TypeLink, "x", "SKILL.md")),
		"device-character.tar":      pack(t, skill, special(tar.TypeChar, "x", "")),
		"device-block.tar":          pack(t, skill, special(tar.TypeBlock, "x", "")),
		"pipe.tar":                  pack(t, skill, special(tar.TypeFifo, "x", "")),
		"sparse.tar":                holes,
		"program.tar":               pack(t, skill, program),
		"empty.tar":                 pack(t),
		"empty-folder-only.tar":     pack(t, special(tar.TypeDir, "a/", "")),
		"too-many-files.tar":        pack(t, many...),
		"too-many-bytes.tar":        pack(t, skill, file("data", strings.Repeat("x", 4096))),
		"grows.tar.gz":              zip(t, pack(t, skill, file("data", strings.Repeat("\x00", 3<<20)))),
		"cut.tar":                   pack(t, skill)[:1024],
		"second-archive-behind.tar": append(pack(t, skill), pack(t, file("hidden", "x\n"))...),
		"not-an-archive.tar":        []byte(strings.Repeat("This is not an archive.\n", 64)),
	}
}
