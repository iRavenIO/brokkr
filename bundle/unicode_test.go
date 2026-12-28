package bundle

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func TestTablesAreOfTheVersionOfTheCases(t *testing.T) {
	if got := readCases(t).Unicode; got != unicodeVersion {
		t.Fatalf("cases.json names Unicode %s, the tables %s", got, unicodeVersion)
	}
}

func TestEveryCharacterAsTheReference(t *testing.T) {
	if norm.Version != unicodeVersion {
		t.Skipf("the reference has Unicode %s", norm.Version)
	}
	folding := cases.Fold()
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		s := string(r)
		if got, want := normalize(s, false), norm.NFC.String(s); got != want {
			t.Fatalf("NFC of %U: got %+q, want %+q", r, got, want)
		}
		if got, want := normalize(s, true), norm.NFKC.String(s); got != want {
			t.Fatalf("NFKC of %U: got %+q, want %+q", r, got, want)
		}
		want := folding.String(s)
		if unicode.Is(unicode.Cherokee, r) {
			want = string(unicode.ToUpper(r))
		}
		if got := fold(s); got != want {
			t.Fatalf("folding of %U: got %+q, want %+q", r, got, want)
		}
	}
}

func TestMixedTextAsTheReference(t *testing.T) {
	if norm.Version != unicodeVersion {
		t.Skipf("the reference has Unicode %s", norm.Version)
	}
	var letters []rune
	for _, m := range canonical {
		letters = append(letters, m.from)
		letters = append(letters, []rune(m.to)...)
	}
	for _, c := range classes {
		letters = append(letters, c.from, c.to)
	}
	for _, m := range compatible {
		letters = append(letters, m.from)
	}
	for _, m := range foldings {
		letters = append(letters, m.from)
	}
	letters = append(letters, 0x1100, 0x1161, 0x11A8, 0xAC00, 0xAC01, 'a', 'e', '/')
	random := rand.New(rand.NewPCG(1, 2))
	for range 50_000 {
		var text strings.Builder
		for range 1 + random.IntN(6) {
			text.WriteRune(letters[random.IntN(len(letters))])
		}
		s := text.String()
		if got, want := normalize(s, false), norm.NFC.String(s); got != want {
			t.Fatalf("NFC of %+q: got %+q, want %+q", s, got, want)
		}
		if got, want := normalize(s, true), norm.NFKC.String(s); got != want {
			t.Fatalf("NFKC of %+q: got %+q, want %+q", s, got, want)
		}
		match := norm.NFKD.String(fold(norm.NFKD.String(fold(norm.NFD.String(s)))))
		if got, want := caseless(s), norm.NFKC.String(match); got != want {
			t.Fatalf("caseless form of %+q: got %+q, want %+q", s, got, want)
		}
	}
}

func TestCaselessSettles(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if once := caseless(string(r)); caseless(once) != once {
			t.Errorf("%U still changes", r)
		}
	}
}

// Two characters that differ only in case for the standard library are equal here too.
func TestCaselessHoldsEveryPairOfTheStandardLibrary(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		other := unicode.SimpleFold(r)
		if utf8.ValidRune(r) && other != r && caseless(string(r)) != caseless(string(other)) {
			t.Errorf("%U and %U are not equal", r, other)
		}
	}
}

func TestCaselessOfAPathIsThatOfItsParts(t *testing.T) {
	for _, path := range []string{"a/\u0338b", "Å/\u0301x", "ﬁ/ß"} {
		var parts []string
		for part := range strings.SplitSeq(path, "/") {
			parts = append(parts, caseless(part))
		}
		if got, want := strings.Join(parts, "/"), caseless(path); got != want {
			t.Errorf("%+q: got %+q, want %+q", path, got, want)
		}
	}
}
