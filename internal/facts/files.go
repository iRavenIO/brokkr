package facts

import (
	"bytes"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/iRavenIO/brokkr/bundle"
)

// File is a file of a bundle with its place below the root of the thing that is looked at.
type File struct {
	bundle.File
	Place string

	// Encoded is the part of the content that an agent reads through a parser, and Decoded the texts that the
	// parser gives. An escape can stand in the one for a character of the other.
	Encoded, Decoded string
}

// Below gives the files under the root. An empty root is the bundle itself.
func Below(files []bundle.File, root string) []File {
	if root != "" {
		root += "/"
	}
	var out []File
	for _, f := range files {
		if place, ok := strings.CutPrefix(f.Path, root); ok {
			out = append(out, File{File: f, Place: place})
		}
	}
	return out
}

var scriptEndings = []string{
	".awk", ".applescript", ".bash", ".bat", ".cjs", ".cmd", ".command", ".csh", ".cts", ".fish", ".js", ".jsx", ".ksh", ".lua", ".mjs",
	".mts", ".php", ".pl", ".ps1", ".psm1", ".py", ".pyw", ".r", ".rb", ".scpt", ".sh", ".swift", ".tcl", ".ts",
	".tsx", ".vbs", ".wsf", ".zsh",
}

var licenceFile = regexp.MustCompile(`(?i)^((un)?licen[cs]es?|copying|copyright|notice)([^a-z]|$)`)

var secretForms = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY` +
	`|\b(AKIA|ASIA)[0-9A-Z]{16}\b` +
	`|\bgh[oprsu]_[0-9A-Za-z]{36}` +
	`|\bgithub_pat_[0-9A-Za-z_]{22}` +
	`|\bglpat-[0-9A-Za-z_-]{20}` +
	`|\bAIza[0-9A-Za-z_-]{35}` +
	`|\bnpm_[0-9A-Za-z]{36}` +
	`|\bxox[abeoprs]-[0-9A-Za-z-]{10}` +
	`|\b[rs]k_live_[0-9A-Za-z]{16}` +
	`|\bsk-[0-9A-Za-z_-]{20}` +
	`|\beyJ[0-9A-Za-z_-]{10,}\.eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10}`)

// textEndings are those of files that an agent reads as text, whatever bytes they hold.
var textEndings = []string{
	".cfg", ".conf", ".css", ".csv", ".htm", ".html", ".ini", ".json", ".markdown", ".md", ".rst", ".svg", ".text",
	".toml", ".tsv", ".txt", ".xml", ".yaml", ".yml",
}

// Common gives the facts that hold for any set of files.
func Common(files []File) Facts {
	var f Facts
	var licences []string
	hosts := map[string]bool{}
	for _, file := range files {
		f.Files++
		f.Bytes += int64(len(file.Content))
		script := isScript(file)
		text := utf8.Valid(file.Content)
		if !text {
			f.BinaryFiles = append(f.BinaryFiles, file.Path)
		}
		if script {
			f.Scripts = append(f.Scripts, file.Path)
		}
		if licenceFile.MatchString(path.Base(file.Place)) {
			licences = append(licences, file.Path)
		}
		if secretForms.Match(file.Content) || secretForms.MatchString(file.Decoded) {
			f.SecretsSuspected = append(f.SecretsSuspected, file.Path)
		}
		hidden := countHidden(file.Path)
		// One wrong byte does not hide what a text says.
		if text || script || bytes.IndexByte(file.Content, 0) < 0 || hasEnding(file.Place, textEndings) {
			hidden += countHidden(string(file.Content)) + max(0, countHidden(file.Decoded)-countHidden(file.Encoded))
			addHosts(hosts, string(file.Content))
			addHosts(hosts, file.Decoded)
		}
		if hidden > 0 {
			f.HiddenCharacters = append(f.HiddenCharacters, Hidden{Path: file.Path, Count: hidden})
		}
	}
	for host := range hosts {
		f.Hosts = append(f.Hosts, host)
	}
	slices.Sort(f.Hosts)
	if licences != nil {
		f.Licence = &Licence{Files: licences}
	}
	return f
}

func isScript(f File) bool {
	return f.Runs() || strings.HasPrefix(strings.ToLower(f.Place), "scripts/") || hasEnding(f.Place, scriptEndings)
}

func hasEnding(place string, endings []string) bool {
	return slices.Contains(endings, strings.ToLower(path.Ext(place)))
}

// The readers of web addresses also take no slash, one, more than two, and backslashes.
var addressStart = regexp.MustCompile(`(?i)(https?|wss?|ftp):[/\\]*|[a-z][0-9a-z+.-]*://`)

var percentCode = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

const (
	endOfHost  = " \t\r\n\f\v/?#"
	besideHost = "\\\"'<>`(){}|,;"
	// betweenHosts also ends a host for a person, and a colon begins the port.
	betweenHosts = "\\\"'<>`(){}|:"
	mostHost     = 255
)

// addHosts names every host that a reader of the address could go to. What stands before an "@" is a user, whatever
// it looks like; but where a character ends the address for some readers and not for others, both hosts are named.
func addHosts(hosts map[string]bool, text string) {
	ends := finder{text: text, chars: endOfHost}
	besides := finder{text: text, chars: besideHost}
	ats := finder{text: text, chars: "@"}
	// Many addresses can have one host, behind the last "@". It is read once.
	read := map[int]bool{}
	for _, found := range addressStart.FindAllStringIndex(text, -1) {
		start := found[1]
		bare := text[start-1] == ':'
		if bare && found[0] > 0 && isPlainWord(text[found[0]-1]) {
			continue // Such as rows:x, which is no address.
		}
		add := func(from, to int) {
			if !read[from] {
				read[from] = true
				addHost(hosts, text[from:to], bare && from == start)
			}
		}
		end := ends.next(start)
		stop := min(besides.next(start), end)
		// The user ends at the last "@", so each one before it is passed over once for all that starts before it.
		first := ats.next(start)
		if first >= end {
			add(start, end)
			continue
		}
		add(ats.last(start, end)+1, end)
		if first > stop {
			add(start, stop)
		} else if stop < end {
			add(ats.last(start, stop)+1, stop)
		}
	}
}

// finder looks for characters from places that only go forward, and reads each part of the text once.
type finder struct {
	text, chars string
	from, at    int
	lasts       map[int]int
}

// next gives the place of the first of the characters from start on, or the end of the text.
func (f *finder) next(start int) int {
	if f.from > 0 && f.at >= start {
		return f.at
	}
	f.from, f.at = start, len(f.text)
	if n := strings.IndexAny(f.text[start:], f.chars); n >= 0 {
		f.at = start + n
	}
	return f.at
}

// last gives the place of the last of the characters before end. There is one after start.
func (f *finder) last(start, end int) int {
	if at, ok := f.lasts[end]; ok {
		return at
	}
	if f.lasts == nil {
		f.lasts = map[int]int{}
	}
	f.lasts[end] = start + strings.LastIndexAny(f.text[start:end], f.chars)
	return f.lasts[end]
}

func isPlainWord(b byte) bool {
	return b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z'
}

// isPort finds the number in http:80, which is no host.
func isPort(host string) bool {
	return len(host) <= 5 && strings.Trim(host, "0123456789") == ""
}

// addHost takes the text from the start of a host to where it ends for every reader. Bare is a host without a slash
// before it.
func addHost(hosts map[string]bool, text string, bare bool) {
	if strings.HasPrefix(text, "[") {
		text = text[:min(len(text), mostHost)]
		if end := strings.IndexByte(text, ']'); end > 0 {
			keepHost(hosts, text[:end+1])
			return
		}
		text = text[1:]
	}
	if n := strings.IndexAny(text, betweenHosts); n >= 0 {
		text = text[:n]
	}
	host, rest := text, ""
	if n := strings.IndexAny(text, ",;"); n >= 0 {
		host, rest = text[:n], text[n:]
	}
	host = strings.TrimRight(readHost(host), ".!*_]")
	if !bare || !isPort(host) {
		keepHost(hosts, host)
	}
	// A comma is a part of the host for some readers, and stands between two things for a person.
	if whole := strings.TrimRight(readHost(text), ".!*_],;"); strings.Contains(strings.TrimLeft(readHost(rest), ",;."), ".") && len(whole) > len(host) {
		keepHost(hosts, whole)
	}
}

func keepHost(hosts map[string]bool, host string) {
	host = strings.ToValidUTF8(strings.ToLower(strings.ReplaceAll(host, "\u0130", "i\u0307")), "\uFFFD")
	if len(host) > mostHost {
		host = strings.ToValidUTF8(host[:mostHost], "") + "…"
	}
	if host != "" {
		hosts[host] = true
	}
}

// notInHost are the characters that end or break a host for every reader.
const notInHost = " #/:<>?@[\\]^|%"

// readHost gives a host as a reader of addresses understands it, or as it stands when that can be no host.
func readHost(host string) string {
	plain := percentCode.ReplaceAllStringFunc(host, func(code string) string {
		b, _ := hex.DecodeString(code[1:])
		return string(b)
	})
	if !utf8.ValidString(plain) {
		return host
	}
	plain = norm.NFKC.String(strings.Map(func(r rune) rune {
		if unicode.Is(ignorable, r) {
			return -1
		}
		return r
	}, plain))
	plain = strings.ReplaceAll(plain, "\u3002", ".")
	if strings.ContainsFunc(plain, unicode.IsControl) || strings.ContainsAny(plain, notInHost) {
		return host
	}
	return plain
}

func countHidden(text string) int {
	n := 0
	before := rune(-1)
	for i, r := range text {
		if r >= 0x7F || r < ' ' {
			_, size := utf8.DecodeRuneInString(text[i:])
			after, size := utf8.DecodeRuneInString(text[i+size:])
			if size == 0 {
				after = -1
			}
			if isHidden(r, before, after) {
				n++
			}
		}
		before = r
	}
	return n
}

// ignorable are the characters that Unicode lists as ignored when they are shown (Default_Ignorable_Code_Point),
// and with them the separators of lines and the marks of notes.
var ignorable = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00AD, Hi: 0x00AD, Stride: 1}, {Lo: 0x034F, Hi: 0x034F, Stride: 1}, {Lo: 0x061C, Hi: 0x061C, Stride: 1},
		{Lo: 0x115F, Hi: 0x1160, Stride: 1}, {Lo: 0x17B4, Hi: 0x17B5, Stride: 1}, {Lo: 0x180B, Hi: 0x180F, Stride: 1},
		{Lo: 0x200B, Hi: 0x200F, Stride: 1}, {Lo: 0x2028, Hi: 0x202E, Stride: 1}, {Lo: 0x2060, Hi: 0x206F, Stride: 1},
		{Lo: 0x3164, Hi: 0x3164, Stride: 1}, {Lo: 0xFE00, Hi: 0xFE0F, Stride: 1}, {Lo: 0xFEFF, Hi: 0xFEFF, Stride: 1},
		{Lo: 0xFFA0, Hi: 0xFFA0, Stride: 1}, {Lo: 0xFFF0, Hi: 0xFFFB, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1BCA0, Hi: 0x1BCA3, Stride: 1}, {Lo: 0x1D173, Hi: 0x1D17A, Stride: 1}, {Lo: 0xE0000, Hi: 0xE0FFF, Stride: 1},
	},
	LatinOffset: 1,
}

// isHidden leaves out a character that its neighbours need. Before and after are -1 at the ends of the text.
func isHidden(r, before, after rune) bool {
	if unicode.Is(unicode.Cc, r) {
		return r != '\t' && r != '\n' && r != '\r' && r != '\f'
	}
	if unicode.Is(unicode.Co, r) {
		return true
	}
	if !unicode.Is(ignorable, r) {
		return false
	}
	switch {
	case r == 0xFEFF: // At the start of a file it names the encoding.
		return before >= 0
	case r == 0x200C:
		return !joins(before) && !joins(after) || !isWord(before) || !isWord(after)
	case r == 0x200D:
		return (!joins(before) || !joins(after)) && (!isEmoji(before) || !isEmoji(after))
	case r == 0xFE0E || r == 0xFE0F:
		return !takesEmojiSelector(before)
	case r >= 0xFE00 && r <= 0xFE0D:
		return !unicode.In(before, unicode.Han, unicode.Sm, unicode.Myanmar, unicode.Phags_Pa)
	case r >= 0x180B && r <= 0x180D || r == 0x180F:
		return !unicode.Is(unicode.Mongolian, before) || unicode.Is(ignorable, before)
	case r >= 0xE0100 && r <= 0xE01EF:
		return !unicode.Is(unicode.Han, before)
	}
	return true
}

func isWord(r rune) bool {
	return !unicode.Is(ignorable, r) && (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r))
}

// joins finds the letters and signs whose shape a joiner beside them changes.
func joins(r rune) bool {
	return r >= 0x064B && r <= 0x0655 || r == 0x0670 || !unicode.Is(ignorable, r) && unicode.In(r,
		unicode.Arabic, unicode.Syriac, unicode.Nko, unicode.Mongolian, unicode.Devanagari, unicode.Bengali,
		unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada,
		unicode.Malayalam, unicode.Sinhala, unicode.Khmer, unicode.Myanmar, unicode.Tibetan)
}

func isEmoji(r rune) bool {
	return r == 0xFE0F || r >= 0x1F3FB && r <= 0x1F3FF || r >= 0x80 && takesEmojiSelector(r)
}

func takesEmojiSelector(r rune) bool {
	if r < 0x80 {
		return r == '#' || r == '*' || r >= '0' && r <= '9'
	}
	switch r {
	case 0x203C, 0x2049, 0x2139, 0x3030:
		return true
	}
	return unicode.In(r, unicode.So, unicode.Sm)
}
