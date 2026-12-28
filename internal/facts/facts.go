// Package facts holds what Brokkr computes from the files of a bundle, for the person who checks it.
package facts

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Facts are computed, never taken from what the author says about the bundle. The one exception is Licence, which
// repeats the author. Every path is that of the bundle.
type Facts struct {
	Files            int       `json:"files"`
	Bytes            int64     `json:"bytes"`
	BinaryFiles      []string  `json:"binary_files,omitempty"`
	Scripts          []string  `json:"scripts,omitempty"`
	HeadHooks        []Hook    `json:"head_hooks,omitempty"`
	RunsAtLoad       []Command `json:"runs_at_load,omitempty"`
	AsksTools        []string  `json:"asks_tools,omitempty"`
	AsksServers      []Server  `json:"asks_servers,omitempty"`
	RunSettings      []Setting `json:"run_settings,omitempty"`
	DeniesTools      []string  `json:"denies_tools,omitempty"`
	OtherFields      []string  `json:"other_fields,omitempty"`
	Licence          *Licence  `json:"licence,omitempty"`
	Hosts            []string  `json:"hosts,omitempty"`
	HiddenCharacters []Hidden  `json:"hidden_characters,omitempty"`
	SecretsSuspected []string  `json:"secrets_suspected,omitempty"`

	// Cut and Shortened say for each fact how many of its entries were left out, and how many are there in part,
	// because the facts were too large.
	Cut       map[string]int `json:"cut,omitempty"`
	Shortened map[string]int `json:"shortened,omitempty"`
}

// Hook is one program or call that the head of a skill ties to a moment.
type Hook struct {
	Moment  string `json:"moment"`
	Matcher string `json:"matcher,omitempty"`
	Handler string `json:"handler"`
}

// Command is one command that runs while an agent loads the file.
type Command struct {
	Path    string `json:"path"`
	Command string `json:"command"`
}

// Server is one tool or server that the skill asks the agent to connect to. Entry is the whole declaration.
type Server struct {
	Address string `json:"address"`
	Entry   string `json:"entry"`
}

// Setting is one field of the head that changes how the skill runs.
type Setting struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// Licence is what the author states.
type Licence struct {
	Field string   `json:"field,omitempty"`
	Files []string `json:"files,omitempty"`
}

// Hidden counts the characters of a file and of its path that a person cannot see.
type Hidden struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

// NeedsWord gives the names of the facts that are present and that the checker has to accept by name.
func NeedsWord(f Facts) []string {
	var names []string
	for _, fact := range []struct {
		name  string
		count int
	}{
		{"head_hooks", len(f.HeadHooks)},
		{"runs_at_load", len(f.RunsAtLoad)},
		{"asks_tools", len(f.AsksTools)},
		{"asks_servers", len(f.AsksServers)},
		{"run_settings", len(f.RunSettings)},
		{"hidden_characters", len(f.HiddenCharacters)},
		{"secrets_suspected", len(f.SecretsSuspected)},
	} {
		if fact.count > 0 {
			names = append(names, fact.name)
		}
	}
	return names
}

// Plain gives the facts as short sentences. A rule that found nothing proves nothing, so the words are "not found".
// The sentences hold numbers and names of fields, and no other text of the author but the licence, which is quoted.
func Plain(f Facts) []string {
	out := []string{"holds " + count(f.Files, "file") + " with " + count(int(f.Bytes), "byte")}
	add := func(name string, n int, what, one, many string) {
		n += f.Cut[name]
		switch {
		case n == 0:
			out = append(out, what+": not found")
		case n == 1:
			out = append(out, one)
		case n > 1:
			out = append(out, fmt.Sprintf(many, n))
		}
	}
	add("head_hooks", len(f.HeadHooks), "programs at moments of the agent's work", "runs a program at a moment of the agent's work", "runs %d programs at moments of the agent's work")
	add("runs_at_load", len(f.RunsAtLoad), "programs that run when the skill loads", "runs a program when the skill loads", "runs %d programs when the skill loads")
	add("asks_tools", len(f.AsksTools), "tools without a question to the person", "uses 1 tool without a question to the person", "uses %d tools without a question to the person")
	add("asks_servers", len(f.AsksServers), "servers", "asks for 1 server", "asks for %d servers")
	add("run_settings", len(f.RunSettings), "settings of how it runs", "sets 1 thing about how it runs", "sets %d things about how it runs")
	add("hidden_characters", len(f.HiddenCharacters), "characters that cannot be seen", "has 1 file with characters that cannot be seen", "has %d files with characters that cannot be seen")
	add("secrets_suspected", len(f.SecretsSuspected), "keys and tokens", "has 1 file that seems to hold a key or a token", "has %d files that seem to hold a key or a token")
	add("denies_tools", len(f.DeniesTools), "tools that it gives up", "gives up 1 tool", "gives up %d tools")
	add("scripts", len(f.Scripts), "scripts", "runs 1 script", "runs %d scripts")
	add("hosts", len(f.Hosts), "addresses", "names 1 address", "names %d addresses")
	add("binary_files", len(f.BinaryFiles), "files that are not text", "has 1 file that is not text", "has %d files that are not text")
	if len(f.OtherFields) > 0 {
		out = append(out, "also sets "+strings.Join(f.OtherFields, ", "))
	}
	if f.Licence == nil {
		out = append(out, "licence: not found")
	} else {
		l := f.Licence
		if l.Field != "" {
			out = append(out, fmt.Sprintf("has the licence %q, as its author says", l.Field))
		}
		if files := len(l.Files) + f.Cut["licence"]; files > 0 {
			out = append(out, "has "+count(files, "licence file"))
		}
	}
	if len(f.Cut)+len(f.Shortened) > 0 {
		out = append(out, "has more facts than can be shown here")
	}
	return out
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

const (
	mostBytes = 64 << 10
	mostText  = 512
)

type list struct {
	name  string
	size  int
	halve func() (out, size int)
}

func listOf[T any](name string, l *[]T) list {
	size := func() int {
		if len(*l) < 2 {
			return 0
		}
		return sizeOf(*l)
	}
	return list{name: name, size: size(), halve: func() (int, int) {
		out := len(*l) / 2
		*l = (*l)[:len(*l)-out]
		return out, size()
	}}
}

// Fit cuts the facts to 64 KiB of JSON when they are larger, and marks what was cut. At least one entry of each fact
// stays, and the facts that need no word are cut first.
func (f *Facts) Fit() {
	if sizeOf(f) <= mostBytes {
		return
	}
	f.shorten()
	if f.Licence == nil {
		f.Licence = &Licence{}
		defer func() { f.Licence = nil }()
	}
	noWord := []list{
		listOf("binary_files", &f.BinaryFiles), listOf("scripts", &f.Scripts), listOf("hosts", &f.Hosts),
		listOf("licence", &f.Licence.Files), listOf("other_fields", &f.OtherFields),
		listOf("denies_tools", &f.DeniesTools),
	}
	word := []list{
		listOf("head_hooks", &f.HeadHooks), listOf("runs_at_load", &f.RunsAtLoad), listOf("asks_tools", &f.AsksTools),
		listOf("asks_servers", &f.AsksServers), listOf("run_settings", &f.RunSettings),
		listOf("hidden_characters", &f.HiddenCharacters), listOf("secrets_suspected", &f.SecretsSuspected),
	}
	for over := sizeOf(f) - mostBytes; over > 0; over = sizeOf(f) - mostBytes {
		for over > 0 {
			less := f.cutLargest(noWord)
			if less == 0 {
				less = f.cutLargest(word)
			}
			if less == 0 {
				return
			}
			over -= less
		}
	}
}

// cutLargest halves the largest list and gives the bytes that are gone.
func (f *Facts) cutLargest(lists []list) int {
	largest := &lists[0]
	for i := range lists {
		if lists[i].size > largest.size {
			largest = &lists[i]
		}
	}
	if largest.size == 0 {
		return 0
	}
	if f.Cut == nil {
		f.Cut = map[string]int{}
	}
	before := largest.size
	out, size := largest.halve()
	f.Cut[largest.name] += out
	largest.size = size
	return before - size
}

// shorten cuts each long text. Paths are short already.
func (f *Facts) shorten() {
	short := func(name string, texts ...*string) {
		done := false
		for _, text := range texts {
			if len(*text) <= mostText {
				continue
			}
			end := mostText
			for !utf8.RuneStart((*text)[end]) {
				end--
			}
			*text = (*text)[:end] + "…"
			done = true
		}
		if done {
			if f.Shortened == nil {
				f.Shortened = map[string]int{}
			}
			f.Shortened[name]++
		}
	}
	for i := range f.HeadHooks {
		short("head_hooks", &f.HeadHooks[i].Moment, &f.HeadHooks[i].Matcher, &f.HeadHooks[i].Handler)
	}
	for i := range f.RunsAtLoad {
		short("runs_at_load", &f.RunsAtLoad[i].Command)
	}
	for i := range f.AsksTools {
		short("asks_tools", &f.AsksTools[i])
	}
	for i := range f.AsksServers {
		short("asks_servers", &f.AsksServers[i].Address, &f.AsksServers[i].Entry)
	}
	for i := range f.RunSettings {
		short("run_settings", &f.RunSettings[i].Value)
	}
	for i := range f.DeniesTools {
		short("denies_tools", &f.DeniesTools[i])
	}
	for i := range f.Hosts {
		short("hosts", &f.Hosts[i])
	}
	if f.Licence != nil {
		short("licence", &f.Licence.Field)
	}
}

func sizeOf(v any) int {
	text, err := json.Marshal(v)
	if err != nil {
		panic(err) // Facts hold texts and numbers only.
	}
	return len(text)
}
