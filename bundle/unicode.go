package bundle

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// The rules on paths need Unicode normalization and case folding, which the standard library does not have. The
// tables in unicode_tables.go hold the data; this file holds the algorithms of the Unicode Standard, section 3.11
// (normalization) and 3.13 (folding).

const (
	hangulS, hangulL, hangulV, hangulT = 0xAC00, 0x1100, 0x1161, 0x11A7

	countL, countV, countT = 19, 21, 28
)

type mapping struct {
	from rune
	to   string
}

type class struct {
	from, to rune
	class    uint8
}

type pair struct {
	first, second, to rune
}

func isNFC(s string) bool {
	return isASCII(s) || normalize(s, false) == s
}

// caseless gives one text for all names that are equal after NFKC and full case folding, as the compatibility
// caseless match of the Unicode Standard says (D146). The marks must be in order before the first folding, because
// folding makes a letter of the iota below a Greek one. Folding can undo the normal form and the normal form can
// bring back a capital letter, so both are done again.
func caseless(s string) string {
	if isASCII(s) {
		return strings.ToLower(s)
	}
	s = string(decomposed(s, false))
	for range 3 {
		s = normalize(fold(s), true)
	}
	return s
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}

func fold(s string) string {
	var out strings.Builder
	for _, r := range s {
		if to, ok := find(foldings, r); ok {
			out.WriteString(to)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// normalize gives the form NFKC when compat is true, else NFC.
func normalize(s string, compat bool) string {
	return string(compose(decomposed(s, compat)))
}

func decomposed(s string, compat bool) []rune {
	var runes []rune
	for _, r := range s {
		runes = decompose(runes, r, compat)
	}
	order(runes)
	return runes
}

func decompose(out []rune, r rune, compat bool) []rune {
	if s := r - hangulS; s >= 0 && s < countL*countV*countT {
		out = append(out, hangulL+s/(countV*countT), hangulV+s%(countV*countT)/countT)
		if t := s % countT; t != 0 {
			out = append(out, hangulT+t)
		}
		return out
	}
	if compat {
		if to, ok := find(compatible, r); ok {
			return append(out, []rune(to)...)
		}
	}
	if to, ok := find(canonical, r); ok {
		return append(out, []rune(to)...)
	}
	return append(out, r)
}

// order sorts each run of marks by its class and leaves marks of one class as they stand.
func order(runes []rune) {
	for i := 0; i < len(runes); i++ {
		start := i
		for i < len(runes) && classOf(runes[i]) != 0 {
			i++
		}
		slices.SortStableFunc(runes[start:i], func(a, b rune) int { return int(classOf(a)) - int(classOf(b)) })
	}
}

func compose(runes []rune) []rune {
	out := runes[:0]
	starter := -1
	last := uint8(0)
	for _, r := range runes {
		c := classOf(r)
		if starter >= 0 && (starter == len(out)-1 || last != 0 && last < c) {
			if to, ok := join(out[starter], r); ok {
				out[starter] = to
				continue
			}
		}
		if c == 0 {
			starter = len(out)
		}
		last = c
		out = append(out, r)
	}
	return out
}

func join(first, second rune) (rune, bool) {
	if l, v := first-hangulL, second-hangulV; l >= 0 && l < countL && v >= 0 && v < countV {
		return hangulS + (l*countV+v)*countT, true
	}
	if s, t := first-hangulS, second-hangulT; s >= 0 && s < countL*countV*countT && s%countT == 0 && t > 0 && t < countT {
		return first + t, true
	}
	i, ok := slices.BinarySearchFunc(compositions, pair{first: first, second: second}, func(a, b pair) int {
		if a.first != b.first {
			return int(a.first - b.first)
		}
		return int(a.second - b.second)
	})
	if !ok {
		return 0, false
	}
	return compositions[i].to, true
}

func classOf(r rune) uint8 {
	i, ok := slices.BinarySearchFunc(classes, r, func(c class, r rune) int {
		switch {
		case c.to < r:
			return -1
		case c.from > r:
			return 1
		}
		return 0
	})
	if !ok {
		return 0
	}
	return classes[i].class
}

func find(table []mapping, r rune) (string, bool) {
	i, ok := slices.BinarySearchFunc(table, r, func(m mapping, r rune) int { return int(m.from - r) })
	if !ok {
		return "", false
	}
	return table[i].to, true
}
