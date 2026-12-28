// Package domain holds what Brokkr keeps, and the rules that need no store.
package domain

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxEntries bounds how many entries an installation has.
	MaxEntries = 10_000

	maxLanguages   = 20
	maxTitle       = 100
	maxDescription = 1000
	// maxTitles bounds the bytes of all titles as they are kept, so that a page of entries stays small.
	maxTitles   = 32 << 10
	maxKeywords = 8
	maxKeyword  = 32
	maxGroups   = 100

	allUsers = "all_users"
)

// Kinds are what an entry can be.
var Kinds = []string{"skill", "plugin", "app"}

// Entry is one thing under one name.
type Entry struct {
	ID       string
	Name     string
	Kind     string
	Owner    string
	Titles   Titles
	Keywords []string
	Read     Read
	// Current is the version that people get, or nil before there is one.
	Current              *int64
	Revision             int64
	CreatedBy            string
	CreatedAt, ChangedAt int64
}

// NameKey is the name without its hyphens. Two entries never have the same.
func NameKey(name string) string { return strings.ReplaceAll(name, "-", "") }

// Titles are what people read of an entry, by language.
type Titles map[string]Title

// Title is the text in one language.
type Title struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

var language = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// Valid says whether there is a title in at least one language and every text keeps to its bound.
func (t Titles) Valid() bool {
	if len(t) == 0 || len(t) > maxLanguages {
		return false
	}
	for code, text := range t {
		if !language.MatchString(code) || strings.TrimSpace(text.Title) == "" || !isText(text.Title, maxTitle, "") ||
			!isText(text.Description, maxDescription, "\n") {
			return false
		}
	}
	b, err := json.Marshal(t)
	return err == nil && len(b) <= maxTitles
}

func isText(s string, most int, but string) bool {
	return utf8.RuneCountInString(s) <= most && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && !strings.ContainsRune(but, r) || turnsText(r)
	})
}

// turnsText finds the characters that make a text read in another order than it is written.
func turnsText(r rune) bool { return r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 }

// ValidKeywords says whether there are at most eight, each in small letters and once.
func ValidKeywords(words []string) bool {
	if len(words) > maxKeywords {
		return false
	}
	for i, w := range words {
		if w == "" || w != strings.TrimSpace(w) || w != strings.ToLower(w) || !isText(w, maxKeyword, "") || slices.Contains(words[:i], w) {
			return false
		}
	}
	return true
}

// Read says who may see an entry, beside the members of the installation: everybody, or the people in some groups.
type Read struct {
	All    bool
	Groups []string
}

// MarshalJSON writes "all_users" or the list of the groups.
func (r Read) MarshalJSON() ([]byte, error) {
	if r.All {
		return json.Marshal(allUsers)
	}
	return json.Marshal(append([]string{}, r.Groups...))
}

// UnmarshalJSON reads what MarshalJSON writes, and nothing else.
func (r *Read) UnmarshalJSON(b []byte) error {
	*r = Read{}
	var word string
	if json.Unmarshal(b, &word) == nil && word == allUsers {
		r.All = true
		return nil
	}
	if len(b) == 0 || b[0] != '[' {
		return errors.New("domain: read is all_users or a list of groups")
	}
	var groups []*string
	if err := json.Unmarshal(b, &groups); err != nil {
		return err
	}
	r.Groups = []string{}
	for _, g := range groups {
		if g == nil {
			return errors.New("domain: a group is a text")
		}
		if !slices.Contains(r.Groups, *g) {
			r.Groups = append(r.Groups, *g)
		}
	}
	slices.Sort(r.Groups)
	if len(r.Groups) > maxGroups {
		return errors.New("domain: too many groups")
	}
	return nil
}

// Added names the groups of r that old does not name.
func (r Read) Added(old Read) []string {
	return slices.DeleteFunc(slices.Clone(r.Groups), func(g string) bool { return slices.Contains(old.Groups, g) })
}

// Wider says whether r shows the entry to people who could not see it by old.
func (r Read) Wider(old Read) bool {
	return !old.All && (r.All || len(r.Added(old)) > 0)
}

// Without is r without a group.
func (r Read) Without(group string) Read {
	r.Groups = slices.DeleteFunc(slices.Clone(r.Groups), func(g string) bool { return g == group })
	return r
}

// Close says whether two names differ by one or two characters: added, removed or changed.
func Close(a, b string) bool {
	const most = 2
	if a == b || len(a)-len(b) > most || len(b)-len(a) > most {
		return false
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal, least := row[0], i+1
		row[0] = i + 1
		for j := range len(b) {
			changed := diagonal
			if a[i] != b[j] {
				changed++
			}
			diagonal = row[j+1]
			row[j+1] = min(changed, row[j]+1, row[j+1]+1)
			least = min(least, row[j+1])
		}
		if least > most {
			return false
		}
	}
	return row[len(b)] <= most
}
