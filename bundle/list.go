package bundle

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode/utf8"
)

// File is one file of a bundle. Its path is relative and has "/" between its parts.
type File struct {
	Path    string
	Content []byte
}

// Runs says whether the file is written with the right to run. Only its content decides.
func (f File) Runs() bool {
	return len(f.Content) >= 2 && f.Content[0] == '#' && f.Content[1] == '!'
}

// List is the text that names the files of a bundle: for each file the SHA-256 in hex, two spaces, the path and a
// line feed, sorted by the bytes of the path.
type List string

// ListOf gives the list of the files, in whatever order they come.
func ListOf(files []File) (List, error) {
	lines := make([]line, len(files))
	for i, f := range files {
		lines[i] = line{path: f.Path, sum: sha256.Sum256(f.Content)}
	}
	return listOf(lines)
}

// Digest names the bundle that has this list.
func Digest(list List) string {
	sum := sha256.Sum256([]byte(list))
	return "sha256:" + hex.EncodeToString(sum[:])
}

type line struct {
	path string
	sum  [sha256.Size]byte
}

func listOf(lines []line) (List, error) {
	if len(lines) == 0 {
		return "", refuse("", Empty)
	}
	slices.SortFunc(lines, func(a, b line) int { return cmp.Compare(a.path, b.path) })
	names := names{}
	var text strings.Builder
	for _, l := range lines {
		if err := checkPath(l.path); err != nil {
			return "", err
		}
		if err := names.add(l.path); err != nil {
			return "", err
		}
		text.WriteString(hex.EncodeToString(l.sum[:]))
		text.WriteString("  ")
		text.WriteString(l.path)
		text.WriteByte('\n')
	}
	return List(text.String()), nil
}

func checkPath(path string) error {
	switch {
	case len(path) > maxPath:
		return refuse(path, PathTooLong)
	case !utf8.ValidString(path):
		return refuse(path, PathNotUTF8)
	case strings.ContainsFunc(path, isControl):
		return refuse(path, PathControl)
	case strings.Contains(path, `\`):
		return refuse(path, PathBackslash)
	case strings.HasPrefix(path, "/"), hasDrive(path):
		return refuse(path, PathAbsolute)
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return refuse(path, PathPart)
		}
	}
	for part := range strings.SplitSeq(path, "/") {
		if !isPortable(part) {
			return refuse(path, PathNotPortable)
		}
	}
	if !isNFC(path) {
		return refuse(path, PathNotNFC)
	}
	return nil
}

func isControl(r rune) bool {
	return r <= 0x1F || r >= 0x7F && r <= 0x9F || r == 0x2028 || r == 0x2029
}

// hasDrive finds a path such as C:/x, which is absolute on Windows.
func hasDrive(path string) bool {
	return len(path) >= 2 && path[1] == ':' && (path[0]|0x20 >= 'a' && path[0]|0x20 <= 'z')
}

// isPortable says whether every usual file system can hold the name of a file or a folder as it is written.
func isPortable(part string) bool {
	if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsAny(part, `<>:"|?*`) {
		return false
	}
	name, _, _ := strings.Cut(part, ".")
	return !isDevice(strings.TrimRight(name, " ")) && !isShort(name)
}

// isDevice finds the names that Windows keeps for devices, whatever ending follows.
func isDevice(name string) bool {
	switch name = strings.ToUpper(name); name {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	number, found := strings.CutPrefix(name, "COM")
	if !found {
		number, found = strings.CutPrefix(name, "LPT")
	}
	return found && utf8.RuneCountInString(number) == 1 && strings.Contains("123456789¹²³", number)
}

// isShort finds the form of the names that Windows makes for longer ones, such as LONGNA~1.
func isShort(name string) bool {
	if utf8.RuneCountInString(name) > 8 {
		return false
	}
	start := strings.TrimRight(name, "0123456789")
	return start != name && strings.HasSuffix(start, "~")
}

// names holds each file and each folder above it, by the form in which a file system may compare them.
type names map[string]name

type name struct {
	path string
	file bool
}

func (n names) add(path string) error {
	key, start := "", 0
	for {
		end := strings.IndexByte(path[start:], '/')
		here := name{path: path, file: end < 0}
		if !here.file {
			here.path = path[:start+end]
		}
		key += "/" + caseless(here.path[start:])
		before, found := n[key]
		switch {
		case !found:
			n[key] = here
		case before.path != here.path, before.file && here.file:
			return refuse(path, PathsEqual)
		case before.file != here.file:
			return refuse(path, PathIsFolder)
		}
		if here.file {
			return nil
		}
		start += end + 1
	}
}
