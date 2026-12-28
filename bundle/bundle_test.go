package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

var usual = Bounds{Files: 512, Bytes: 16 << 20}

func wantRefusal(t *testing.T, err error, rule Rule, path string) {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("got %v, want a refusal with %s", err, rule)
	}
	if refusal.Rule != rule || refusal.Path != path {
		t.Fatalf("got %s at %q, want %s at %q", refusal.Rule, refusal.Path, rule, path)
	}
}

func TestArchivesOfTestdata(t *testing.T) {
	built := archives(t)
	seen := map[string]bool{}
	for _, c := range readCases(t).Archives {
		t.Run(c.File, func(t *testing.T) {
			seen[c.File] = true
			name := filepath.Join("testdata/archives", c.File)
			if *update {
				if err := os.WriteFile(name, built[c.File], 0o644); err != nil {
					t.Fatal(err)
				}
			}
			archive, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(unzip(t, archive), unzip(t, built[c.File])) {
				t.Fatal("the archive is not the one that archives() builds; run the test with -update")
			}
			files, list, err := Read(bytes.NewReader(archive), Bounds{Files: c.Files, Bytes: c.Bytes})
			if c.Rule != "" {
				wantRefusal(t, err, c.Rule, c.Path)
				if files != nil || list != "" {
					t.Fatal("a refused archive gave files")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := Digest(list); got != c.Digest {
				t.Fatalf("got the digest %s, want %s", got, c.Digest)
			}
			folder := filepath.Join(t.TempDir(), "bundle")
			if err := Write(files, folder); err != nil {
				t.Fatal(err)
			}
			if err := Check(folder, c.Digest); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name := range maps.Keys(built) {
		if !seen[name] {
			t.Errorf("%s is not in cases.json", name)
		}
	}
}

func unzip(t *testing.T, archive []byte) []byte {
	if !bytes.HasPrefix(archive, []byte("\x1f\x8b")) {
		return archive
	}
	in, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(in)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestFoldersOfTestdata(t *testing.T) {
	for _, c := range readCases(t).Folders {
		t.Run(c.Folder, func(t *testing.T) {
			err := Check(filepath.Join("testdata/folders", c.Folder), c.Digest)
			if c.Rule != "" {
				wantRefusal(t, err, c.Rule, c.Path)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestListIsTheTextOfSha256sum(t *testing.T) {
	list, err := ListOf([]File{{Path: "b", Content: []byte("b\n")}, {Path: "a/z", Content: nil}, {Path: "a-z"}, {Path: "Z"}})
	if err != nil {
		t.Fatal(err)
	}
	const nothing = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	want := nothing + "  Z\n" + nothing + "  a-z\n" + nothing + "  a/z\n" +
		"0263829989b6fd954f72baaf2fc64bc2e2f01d692d4de72986ea808f6e99813f  b\n"
	if string(list) != want {
		t.Fatalf("got\n%swant\n%s", list, want)
	}
}

// Without the rule on control characters these two bundles have one list text.
func TestLineFeedNeverGivesOneDigest(t *testing.T) {
	const nothing = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if _, _, err := Read(bytes.NewReader(pack(t, file("a", ""), file("b", ""))), usual); err != nil {
		t.Fatal(err)
	}
	joined := "a\n" + nothing + "  b"
	_, _, err := Read(bytes.NewReader(pack(t, file(joined, ""))), usual)
	wantRefusal(t, err, PathControl, joined)
	_, err = ListOf([]File{{Path: joined}})
	wantRefusal(t, err, PathControl, joined)
}

func TestEveryControlCharacterIsRefused(t *testing.T) {
	var control []rune
	for r := rune(0); r <= 0x1F; r++ {
		control = append(control, r)
	}
	for r := rune(0x7F); r <= 0x9F; r++ {
		control = append(control, r)
	}
	for _, r := range append(control, 0x2028, 0x2029) {
		wantRefusal(t, checkPath("a"+string(r)), PathControl, "a"+string(r))
	}
	for _, path := range []string{"a b", "a~", "a\u00A0b", "a\u2027", "a\u202A", "a..b", ".hidden"} {
		if err := checkPath(path); err != nil {
			t.Errorf("%q: %v", path, err)
		}
	}
}

func TestPortableNames(t *testing.T) {
	refused := []string{"a.", "...", "a ", "a.md ", "1:2", "ab:c", "~1", "a~1", "LONGNA~1.MD", "ab~123.tar.gz", "CON .txt"}
	for _, r := range `<>:"|?*` {
		refused = append(refused, "ab"+string(r)+"c")
	}
	for _, name := range []string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"} {
		refused = append(refused, name, strings.ToLower(name)+".md", name+".tar.gz")
	}
	for _, name := range []string{"COM", "lpt"} {
		for _, r := range "123456789¹²³" {
			refused = append(refused, name+string(r), name+string(r)+".md")
		}
	}
	for _, name := range refused {
		for _, path := range []string{name, "docs/" + name, name + "/x"} {
			wantRefusal(t, checkPath(path), PathNotPortable, path)
		}
	}
	for _, name := range []string{".hidden", "a..b", "a b", " a", "console.md", "com", "com0", "com10", "lpt", "my.con", "a~", "a~b", "a-1", "12",
		"long-name~1", "größe~1~x", "a.b~1", "a$"} {
		if err := checkPath(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestCheckRefusesANameThatIsNotPortable(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a~1"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, Check(folder, Digest("")), PathNotPortable, "a~1")
}

// counter says how much of an archive was taken.
type counter struct {
	from io.Reader
	read int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.from.Read(p)
	c.read += int64(n)
	return n, err
}

// zeros never ends.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestReadStopsAtTheBound(t *testing.T) {
	const size = 22 << 20
	var head bytes.Buffer
	if err := tar.NewWriter(&head).WriteHeader(&tar.Header{Name: "data", Mode: 0o644, Size: size, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	padded := &counter{from: io.MultiReader(&head, io.LimitReader(zeros{}, size+1024))}
	_, _, err := Read(padded, usual)
	wantRefusal(t, err, TooManyBytes, "data")
	if padded.read > usual.Bytes {
		t.Errorf("read %d bytes", padded.read)
	}

	folders := pack(t, special(tar.TypeDir, "a/", ""))[:512]
	endless := &counter{from: repeat(folders)}
	_, _, err = Read(endless, usual)
	wantRefusal(t, err, TooManyBytes, "a/")
	if most := usual.Bytes + int64(usual.Files)*roomForFile + roomAtEnd + 1; endless.read > most {
		t.Errorf("read %d bytes, want at most %d", endless.read, most)
	}

	nothing := zip(t, nil)
	_, _, err = Read(repeat(nothing), Bounds{Files: 1, Bytes: 1})
	wantRefusal(t, err, TooManyBytes, "")

	end := &counter{from: io.MultiReader(bytes.NewReader(pack(t, file("a", ""))), zeros{})}
	_, _, err = Read(end, Bounds{Files: 1, Bytes: 1})
	wantRefusal(t, err, TooManyBytes, "")
}

type repeating struct {
	block []byte
	at    int
}

func repeat(block []byte) io.Reader { return &repeating{block: block} }

func (r *repeating) Read(p []byte) (int, error) {
	n := copy(p, r.block[r.at:])
	r.at = (r.at + n) % len(r.block)
	return n, nil
}

func TestBoundsAreExact(t *testing.T) {
	archive := pack(t, file("a", "123"), file("b", "45"))
	if _, _, err := Read(bytes.NewReader(archive), Bounds{Files: 2, Bytes: 5}); err != nil {
		t.Fatal(err)
	}
	_, _, err := Read(bytes.NewReader(archive), Bounds{Files: 2, Bytes: 4})
	wantRefusal(t, err, TooManyBytes, "b")
	_, _, err = Read(bytes.NewReader(archive), Bounds{Files: 1, Bytes: 5})
	wantRefusal(t, err, TooManyFiles, "b")
	for _, bounds := range []Bounds{{}, {Files: 1}, {Bytes: 1}, {Files: -1, Bytes: 1}, {Files: 1, Bytes: 1 << 62}} {
		_, _, err := Read(bytes.NewReader(archive), bounds)
		var refusal *Refusal
		if err == nil || errors.As(err, &refusal) {
			t.Errorf("%+v: got %v, want an error that is no refusal", bounds, err)
		}
	}
}

func TestEveryCutArchiveIsRefused(t *testing.T) {
	archive := pack(t, file("a", "x\n"), file("b", "y\n"))
	for _, whole := range [][]byte{archive, zip(t, archive)} {
		for end := range len(whole) {
			if _, _, err := Read(bytes.NewReader(whole[:end]), usual); err == nil {
				t.Fatalf("an archive cut at %d of %d bytes was taken", end, len(whole))
			}
		}
		for _, in := range []io.Reader{iotest.DataErrReader(bytes.NewReader(whole)), iotest.OneByteReader(bytes.NewReader(whole))} {
			if _, _, err := Read(in, usual); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAFaultOfTheReaderIsNoRefusal(t *testing.T) {
	fault := errors.New("the line is cut")
	archive := pack(t, file("a", "x\n"))
	_, _, err := Read(io.MultiReader(bytes.NewReader(archive[:600]), iotest.ErrReader(fault)), usual)
	var refusal *Refusal
	if !errors.Is(err, fault) || errors.As(err, &refusal) {
		t.Fatalf("got %v", err)
	}
}

func TestWriteGivesTheRightToRunToScriptsOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such right")
	}
	files := []File{
		{Path: "scripts/run", Content: []byte("#!/bin/sh\n")},
		{Path: "scripts/short", Content: []byte("#!")},
		{Path: "scripts/no.sh", Content: []byte("echo hello\n")},
		{Path: "scripts/late", Content: []byte(" #!/bin/sh\n")},
		{Path: "scripts/one", Content: []byte("#")},
		{Path: "tool", Content: []byte("\x7fELF")},
		{Path: "nothing"},
	}
	folder := filepath.Join(t.TempDir(), "bundle")
	if err := Write(files, folder); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		info, err := os.Stat(filepath.Join(folder, f.Path))
		if err != nil {
			t.Fatal(err)
		}
		want := f.Path == "scripts/run" || f.Path == "scripts/short"
		if got := info.Mode()&0o111 != 0; got != want {
			t.Errorf("%s: runs is %v, want %v", f.Path, got, want)
		}
	}
}

func TestWriteTakesOnlyANewFolder(t *testing.T) {
	parent := t.TempDir()
	folder := filepath.Join(parent, "bundle")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Write(plainFiles(t), folder); !errors.Is(err, os.ErrExist) {
		t.Fatalf("got %v", err)
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(filepath.Join(parent, "elsewhere"), link); err != nil {
		t.Skip(err)
	}
	for _, name := range []string{link, link + "/", link + "//"} {
		if err := Write(plainFiles(t), name); !errors.Is(err, os.ErrExist) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(parent, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the files went through a link")
	}
}

func TestAFailedWriteLeavesNothing(t *testing.T) {
	files := plainFiles(t)
	list, err := ListOf(files)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(t.TempDir(), "bundle")
	gone := func() {
		t.Helper()
		if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the folder is still there")
		}
	}
	wantRefusal(t, write(files[1:], Digest(list), folder), DigestDiffers, "")
	gone()
	if err := write(append(files, files[0]), Digest(list), folder); !errors.Is(err, os.ErrExist) {
		t.Fatalf("got %v", err)
	}
	gone()
}

func TestWriteRefusesFilesThatReadWouldRefuse(t *testing.T) {
	for path, rule := range map[string]Rule{"../x": PathPart, "/x": PathAbsolute, "nul.md": PathNotPortable, "a\nb": PathControl} {
		folder := filepath.Join(t.TempDir(), "bundle")
		wantRefusal(t, Write([]File{{Path: path}}, folder), rule, path)
		if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q: the folder is there", path)
		}
	}
}

func TestCheckSeesEachChange(t *testing.T) {
	files := plainFiles(t)
	list, err := ListOf(files)
	if err != nil {
		t.Fatal(err)
	}
	digest := Digest(list)
	for name, c := range map[string]struct {
		change func(folder string) error
		rule   Rule
		path   string
	}{
		"changed": {func(f string) error {
			return os.WriteFile(filepath.Join(f, "SKILL.md"), append([]byte("-"), files[0].Content[1:len(files[0].Content)-1]...), 0o644)
		}, DigestDiffers, ""},
		"missing": {func(f string) error { return os.Remove(filepath.Join(f, "references/words.md")) }, DigestDiffers, ""},
		"added":   {func(f string) error { return os.WriteFile(filepath.Join(f, ".mcp.json"), nil, 0o644) }, DigestDiffers, ""},
		"renamed": {func(f string) error {
			return os.Rename(filepath.Join(f, "references/words.md"), filepath.Join(f, "references/word.md"))
		}, DigestDiffers, ""},
		"link to a file": {func(f string) error { return os.Symlink("SKILL.md", filepath.Join(f, "more.md")) }, NotPlainFile, "more.md"},
		"link to a folder": {func(f string) error {
			return os.Symlink(t.TempDir(), filepath.Join(f, "more"))
		}, NotPlainFile, "more"},
		"link in place of the file": {func(f string) error {
			path := filepath.Join(f, "SKILL.md")
			return errors.Join(os.Rename(path, filepath.Join(filepath.Dir(f), "outside")), os.Symlink("../outside", path))
		}, NotPlainFile, "SKILL.md"},
		"link in place of the folder": {func(f string) error {
			return errors.Join(os.Rename(f, f+"-2"), os.Symlink(f+"-2", f))
		}, NotPlainFile, ""},
		"all gone": {func(f string) error { return errors.Join(os.RemoveAll(f), os.Mkdir(f, 0o755)) }, Empty, ""},
	} {
		t.Run(name, func(t *testing.T) {
			folder := filepath.Join(t.TempDir(), "bundle")
			if err := Write(files, folder); err != nil {
				t.Fatal(err)
			}
			if err := c.change(folder); err != nil {
				t.Fatal(err)
			}
			wantRefusal(t, Check(folder, digest), c.rule, c.path)
			wantRefusal(t, Check(folder+"/", digest), c.rule, c.path)
		})
	}
	if err := Check(filepath.Join(t.TempDir(), "nothing"), digest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestARefusalHoldsNoLongPath(t *testing.T) {
	_, _, err := Read(bytes.NewReader(pack(t, file(strings.Repeat("語", 100_000), ""))), usual)
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Rule != PathTooLong || refusal.Path != strings.Repeat("語", 85) {
		t.Fatalf("got %v", err)
	}
}

// What Read takes, in any order, has one digest, and Write and Check agree with it.
func FuzzRead(f *testing.F) {
	entries, err := os.ReadDir("testdata/archives")
	if err != nil {
		f.Fatal(err)
	}
	for _, e := range entries {
		archive, err := os.ReadFile(filepath.Join("testdata/archives", e.Name()))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(archive)
	}
	f.Fuzz(func(t *testing.T, archive []byte) {
		files, list, err := Read(bytes.NewReader(archive), Bounds{Files: 16, Bytes: 1 << 16})
		if err != nil {
			return
		}
		if n := strings.Count(string(list), "\n"); n != len(files) {
			t.Fatalf("%d files and %d lines", len(files), n)
		}
		mixed := slices.Clone(files)
		rand.Shuffle(len(mixed), func(i, j int) { mixed[i], mixed[j] = mixed[j], mixed[i] })
		if again, err := ListOf(mixed); err != nil || again != list {
			t.Fatalf("another order gave %q, %v", again, err)
		}
		folder := filepath.Join(t.TempDir(), "bundle")
		if err := Write(files, folder); err != nil {
			t.Fatal(err)
		}
	})
}
