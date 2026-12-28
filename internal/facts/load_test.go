package facts

import (
	"slices"
	"strings"
	"testing"
)

func TestRunsAtLoad(t *testing.T) {
	for text, want := range map[string][]string{
		"!`a` and !`b`":                   {"a", "b"},
		"x!`a`":                           {"a"},
		"!``a `b` c``":                    {"a `b` c"},
		"!`a\nb`":                         {"a\nb"},
		"!`a":                             {"a"},
		"!``a !`b`\n!`c`":                 {"a !`b`\n!`c`"},
		"Look! `a`":                       nil,
		"!``":                             nil,
		"```!\na\n```\n!`b`\n":            {"a", "b"},
		"```bash!\na\n```":                {"a"},
		"````!\na\n```\nb\n````\nc":       {"a\n```\nb"},
		"~~~!\na\n~~~":                    {"a"},
		"```! \r\na\r\n```\r\n":           {"a"},
		"x\r```!\ra\r```\r":               {"a"},
		"> - ```!\n>   a\n>   ```":        {">   a\n>"},
		"1. ```!\n   a\n   ```\n!`b`":     {"a", "b"},
		"```!\na":                         {"a"},
		"```sh\necho hi!\n```":            nil,
		"<!-- !`a` -->":                   {"a"},
		"````md\n```!\na\n```\n````\nx\n": {"a"},
		"```! a\n```":                     {"a"},
		"```! a ```":                      {"a"},
		"Look: ```!\na\n``` b":            {"a"},
		"```!\u00a0\na\n```":              {"a"},
		"```!\u2028a\n```":                {"a"},
		"```!$ARGUMENTS\na\n```":          {"$ARGUMENTS\na"},
		"```!\necho '```'\nb\n```\nc":     {"echo '```'\nb"},
		"!`a\n" + strings.Repeat(" ", 70_000) + "b`": {"a\n" + strings.Repeat(" ", 70_000) + "b"},
	} {
		var got []string
		for _, c := range RunsAtLoad("commands/look.md", text) {
			if c.Path != "commands/look.md" {
				t.Errorf("%q: the path is %q", text, c.Path)
			}
			got = append(got, c.Command)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
