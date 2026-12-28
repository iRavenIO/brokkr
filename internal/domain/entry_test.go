package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClose(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"pdf-forms", "pdf-forms", false},
		{"pdf-forms", "pdf-form", true},
		{"pdf-forms", "pdf-farms", true},
		{"pdf-forms", "pdf-fromss", false},
		{"pdf-forms", "pdf-froms", true},
		{"pdf-forms", "xpdf-formsx", true},
		{"pdf-forms", "pdf-forms123", false},
		{"pdf-forms", "docx-tables", false},
		{"a", "bc", true},
		{"a", "bcd", false},
	} {
		require.Equal(t, c.want, Close(c.a, c.b), "%s %s", c.a, c.b)
		require.Equal(t, c.want, Close(c.b, c.a), "%s %s", c.b, c.a)
	}
}

func TestRead_Form(t *testing.T) {
	for text, want := range map[string]Read{
		`"all_users"`:       {All: true},
		`[]`:                {Groups: []string{}},
		`["grp_b","grp_a"]`: {Groups: []string{"grp_a", "grp_b"}},
		`["grp_a","grp_a"]`: {Groups: []string{"grp_a"}},
	} {
		var got Read
		require.NoError(t, json.Unmarshal([]byte(text), &got), text)
		require.Equal(t, want, got, text)
		b, err := json.Marshal(got)
		require.NoError(t, err)
		var again Read
		require.NoError(t, json.Unmarshal(b, &again))
		require.Equal(t, got, again)
	}
	for _, text := range []string{`"all"`, `"grp_a"`, `null`, `{}`, `true`, `[1]`, `[null]`, `[` + many(101) + `]`} {
		require.Error(t, json.Unmarshal([]byte(text), new(Read)), text)
	}
}

func many(n int) string {
	var all []string
	for i := range n {
		all = append(all, `"`+strings.Repeat("g", i+1)+`"`)
	}
	return strings.Join(all, ",")
}

func TestRead_Wider(t *testing.T) {
	all, none := Read{All: true}, Read{}
	one, two := Read{Groups: []string{"a"}}, Read{Groups: []string{"a", "b"}}
	for _, c := range []struct {
		now, old Read
		wider    bool
		added    []string
	}{
		{all, one, true, nil}, {one, all, false, []string{"a"}}, {all, all, false, nil}, {none, all, false, nil},
		{two, one, true, []string{"b"}}, {one, two, false, nil}, {one, none, true, []string{"a"}},
		{Read{Groups: []string{"b"}}, one, true, []string{"b"}},
	} {
		require.Equal(t, c.wider, c.now.Wider(c.old), "%v %v", c.now, c.old)
		require.ElementsMatch(t, c.added, c.now.Added(c.old), "%v %v", c.now, c.old)
	}
	require.Equal(t, one, two.Without("b"))
	require.Equal(t, []string{"a", "b"}, two.Groups)
}

func TestTitlesAndKeywords(t *testing.T) {
	good := Title{Title: "Forms", Description: "Fills forms.\nAsks first."}
	require.True(t, Titles{"en": good, "de-CH": good, "fa": {Title: "فرم\u200cها"}}.Valid())
	many := Titles{}
	for i := range 20 {
		many["e"+string(rune('a'+i))] = Title{Title: "a", Description: strings.Repeat("<", 1000)}
	}
	for name, wrong := range map[string]Titles{
		"all together": many,
		"none":         {}, "language": {"EN": good}, "no title": {"en": {Description: "x"}}, "spaces": {"en": {Title: "  "}},
		"long": {"en": {Title: strings.Repeat("ä", 101)}}, "line": {"en": {Title: "a\nb"}}, "turned": {"en": {Title: "a\u202eb"}},
		"long description": {"en": {Title: "a", Description: strings.Repeat("a", 1001)}}, "escape": {"en": {Title: "a", Description: "\x1b[2J"}},
	} {
		require.False(t, wrong.Valid(), name)
	}
	eight := []string{"a", "b", "c", "d", "e", "f", "g", strings.Repeat("ä", 32)}
	require.True(t, ValidKeywords(eight))
	require.True(t, ValidKeywords(nil))
	for name, wrong := range map[string][]string{"nine": append(eight, "i"), "capital": {"PDF"}, "empty": {""}, "twice": {"a", "a"},
		"long": {strings.Repeat("a", 33)}, "space": {" a"}} {
		require.False(t, ValidKeywords(wrong), name)
	}
}
