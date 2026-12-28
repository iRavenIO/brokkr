package kinds

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/facts"
)

func fixture(t *testing.T, name string) []bundle.File {
	t.Helper()
	folder := os.DirFS("testdata/" + name)
	var files []bundle.File
	err := fs.WalkDir(folder, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(folder, path)
		files = append(files, bundle.File{Path: path, Content: content})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func skill(head, body string) bundle.File {
	return bundle.File{Path: "SKILL.md", Content: []byte("---\n" + head + "---\n" + body)}
}

const plainHead = "name: hello\ndescription: Says hello.\n"

func factsOf(t *testing.T, files []bundle.File, root string) facts.Facts {
	t.Helper()
	if err := (Skill{}).Validate(files, root); err != nil {
		t.Fatal(err)
	}
	f, err := Skill{}.Facts(files, root)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func wantRefusal(t *testing.T, err error, want Refusal) {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) || *refusal != want {
		t.Fatalf("got %v, want %v", err, &want)
	}
}

// Each fixture gives its fact and no other beside the two numbers.
func TestFactsOfFixtures(t *testing.T) {
	for _, c := range []struct {
		name, root, facts string
		word              []string
	}{
		{"plain", "", `{}`, nil},
		{"hooks", "", `{"head_hooks":[
			{"moment":"PreToolUse","matcher":"Bash","handler":"{\"args\":[\"--all\"],\"command\":\"./check.sh\",\"type\":\"command\"}"},
			{"moment":"Stop","handler":"{\"type\":\"http\",\"url\":\"{{host}}\"}"}]}`, []string{"head_hooks"}},
		{"load-inline", "", `{"runs_at_load":[{"path":"SKILL.md","command":"git diff HEAD"}]}`, []string{"runs_at_load"}},
		{"load-fence", "", `{"runs_at_load":[{"path":"SKILL.md","command":"node --version\ngit status"}]}`, []string{"runs_at_load"}},
		{"tools", "", `{"asks_tools":["Bash(git add *)","Read","Grep"]}`, []string{"asks_tools"}},
		{"denied-tools", "", `{"denies_tools":["WebFetch","Bash"]}`, nil},
		{"run-settings", "", `{"run_settings":[{"field":"model","value":"opus"},{"field":"context","value":"fork"},
			{"field":"background","value":"false"}]}`, []string{"run_settings"}},
		{"servers", "", `{"asks_servers":[{"address":"https://mcp.example.com/mcp",
			"entry":"{\"transport\":\"streamable_http\",\"type\":\"mcp\",\"url\":\"https://mcp.example.com/mcp\",\"value\":\"greetings\"}"}],
			"hosts":["mcp.example.com"]}`, []string{"asks_servers"}},
		{"hidden", "", `{"hidden_characters":[{"path":"SKILL.md","count":5}]}`, []string{"hidden_characters"}},
		{"emoji", "", `{}`, nil},
		{"script", "", `{"scripts":["scripts/hello.sh"]}`, nil},
		{"addresses", "", `{"hosts":["docs.example.org","example.com","example.net"]}`, nil},
		{"secret", "", `{"secrets_suspected":["references/key.txt"]}`, []string{"secrets_suspected"}},
		{"licence", "", `{"licence":{"field":"Apache-2.0","files":["LICENSE.txt"]}}`, nil},
		{"quiet-fields", "", `{"other_fields":["argument-hint","compatibility","metadata"]}`, nil},
		{"inside", "skills/hello", `{"runs_at_load":[{"path":"skills/hello/SKILL.md","command":"date"}],"scripts":["skills/hello/scripts/hello.sh"],
			"licence":{"field":"MIT"}}`, []string{"runs_at_load"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := fixture(t, c.name)
			got := factsOf(t, files, c.root)
			var want facts.Facts
			if err := json.Unmarshal([]byte(c.facts), &want); err != nil {
				t.Fatal(err)
			}
			for _, f := range facts.Below(files, c.root) {
				want.Files++
				want.Bytes += int64(len(f.Content))
			}
			if a, b := asJSON(t, got), asJSON(t, want); a != b {
				t.Errorf("got  %s\nwant %s", a, b)
			}
			if word := facts.NeedsWord(got); !slices.Equal(word, c.word) {
				t.Errorf("needs a word for %q, want %q", word, c.word)
			}
			if name, err := (Skill{}).GivenName(files, c.root); err != nil || name != "hello" {
				t.Errorf("the name is %q, %v", name, err)
			}
		})
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestHeadsThatAreRefused(t *testing.T) {
	long := strings.Repeat("é", 1025)
	for name, c := range map[string]struct {
		text, rule, field string
	}{
		"no head":              {"Say hello.\n", "head_invalid", ""},
		"text before the head": {"\n---\n" + plainHead + "---\n", "head_invalid", ""},
		"a mark before":        {"\uFEFF---\n" + plainHead + "---\n", "head_invalid", ""},
		"no end":               {"---\n" + plainHead, "head_invalid", ""},
		"an end with a space":  {"---\n" + plainHead + "--- \n" + plainHead + "---\n", "head_invalid", ""},
		"a second document":    {"---\n" + plainHead + "...\nhooks: {}\n---\n", "head_invalid", ""},
		"dashes in a line":     {"---\n" + plainHead + "metadata: {a: \"x --- y\"}\n---\n", "head_invalid", ""},
		"dashes in a text":     {"---\n" + plainHead + "metadata:\n  a: |\n    ---\ndisallowed-tools: Bash\n---\n", "head_invalid", ""},
		"four dashes":          {"---\n" + plainHead + "----\n", "head_invalid", ""},
		"a quote that goes on": {"---\n" + plainHead + "compatibility: \"x\nallowed-tools: Bash\nzz: y\"\n---\n", "head_invalid", ""},
		"a list that goes on":  {"---\n" + plainHead + "paths: [x,\nallowed-tools: Bash]\n---\n", "head_invalid", ""},
		"a mark in a quote":    {"---\n" + plainHead + "compatibility: \"x\n# y\n  z\"\n---\n", "head_invalid", ""},
		"a mark at a quote":    {"---\n" + plainHead + "compatibility: \"b\"#c\nlicense: a#b\n---\n", "head_invalid", ""},
		"a mark at a list":     {"---\n" + plainHead + "paths: [b]#c\n---\n", "head_invalid", ""},
		"a mark at a block":    {"---\n" + plainHead + "compatibility: |#c\n  x\n---\n", "head_invalid", ""},
		"a tab in a list":      {"---\n" + plainHead + "allowed-tools: [a,\n\tc]\n---\n", "head_invalid", ""},
		"a tab after a colon":  {"---\n" + plainHead + "license:\tMIT\n---\n", "head_invalid", ""},
		"a key with a colon":   {"---\n" + plainHead + "metadata: {b:}\n---\n", "head_invalid", ""},
		"an old true":          {"---\nname: yes\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"a list":               {"---\n- name\n---\n", "head_invalid", ""},
		"not YAML":             {"---\nname: [\n---\n", "head_invalid", ""},
		"a key twice":          {"---\n" + plainHead + "name: other\n---\n", "head_invalid", ""},
		"a key twice, deep":    {"---\n" + plainHead + "metadata: {a: b, a: c}\n---\n", "head_invalid", ""},
		"an alias":             {"---\n" + plainHead + "metadata: &a {b: c}\ncompatibility: *a\n---\n", "head_invalid", ""},
		"a merge":              {"---\n" + plainHead + "metadata: {<<: {a: b}}\n---\n", "head_invalid", ""},
		"a tag":                {"---\n" + plainHead + "metadata: !!python/object:os.system {}\n---\n", "head_invalid", ""},
		"a rare line break":    {"---\n" + plainHead + "# x\u0085hooks: {}\n---\n", "head_invalid", ""},
		"a lone return":        {"---\n" + plainHead + "# x\rhooks: {}\n---\n", "head_invalid", ""},
		"too large":            {"---\n" + plainHead + "metadata: {a: " + strings.Repeat("a", mostHead) + "}\n---\n", "head_invalid", ""},
		"not UTF-8":            {"---\n" + plainHead + "---\n\xff", "skill_not_utf8", ""},
		"no name":              {"---\ndescription: Says hello.\n---\n", "name_missing", ""},
		"a number as name":     {"---\nname: 12\ndescription: Says hello.\n---\n", "name_missing", ""},
		"a capital letter":     {"---\nname: Hello\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"two hyphens":          {"---\nname: a--b\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"a hyphen at the end":  {"---\nname: a-\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"a line feed":          {"---\nname: \"a\\n\"\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"65 characters":        {"---\nname: " + strings.Repeat("a", 65) + "\ndescription: Says hello.\n---\n", "name_invalid", ""},
		"no description":       {"---\nname: hello\n---\n", "description_missing", ""},
		"a blank description":  {"---\nname: hello\ndescription: \" \"\n---\n", "description_missing", ""},
		"a long description":   {"---\nname: hello\ndescription: " + long + "\n---\n", "description_too_long", ""},
		"an unknown field":     {"---\n" + plainHead + "run-first: x\n---\n", "field_unknown", "run-first"},
		"another case":         {"---\n" + plainHead + "Hooks: {}\n---\n", "field_unknown", "Hooks"},
		"hooks as a list":      {"---\n" + plainHead + "hooks: [x]\n---\n", "field_invalid", "hooks"},
		"an unknown hook form": {"---\n" + plainHead + "hooks: {Stop: [{command: x}]}\n---\n", "field_invalid", "hooks"},
		"a hook as a text":     {"---\n" + plainHead + "hooks: {Stop: [{hooks: [x]}]}\n---\n", "field_invalid", "hooks"},
		"tools as a map":       {"---\n" + plainHead + "allowed-tools: {Bash: true}\n---\n", "field_invalid", "allowed-tools"},
		"a model as a list":    {"---\n" + plainHead + "model: [x]\n---\n", "field_invalid", "model"},
	} {
		t.Run(name, func(t *testing.T) {
			err := Skill{}.Validate([]bundle.File{{Path: "SKILL.md", Content: []byte(c.text)}}, "")
			wantRefusal(t, err, Refusal{Path: "SKILL.md", Rule: c.rule, Field: c.field})
		})
	}
	for name, head := range map[string]string{
		"a list at the start of a line": "allowed-tools:\n- Bash\n- Read\n",
		"comments":                      "# one\nlicense: MIT # two\n  # three\n",
		"a # in a word":                 "license: C#\ncompatibility: \"a#b\" # c\nmetadata: {a: 'b#'}\n",
		"a text of many lines":          "compatibility: >\n  one\n\n  # two\n  three\nlicense: MIT\n",
		"an indented quote":             "compatibility: \"one\n  two\"\n",
	} {
		if err := (Skill{}).Validate([]bundle.File{skill(plainHead+head, "")}, ""); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	windows := strings.ReplaceAll("---\n"+plainHead+"---\nSay hello.\n", "\n", "\r\n")
	if err := (Skill{}).Validate([]bundle.File{{Path: "SKILL.md", Content: []byte(windows)}}, ""); err != nil {
		t.Errorf("line ends of Windows: %v", err)
	}
	longest := "---\nname: " + strings.Repeat("a", 64) + "\ndescription: " + long[2:] + "\n---\n"
	if err := (Skill{}).Validate([]bundle.File{{Path: "SKILL.md", Content: []byte(longest)}}, ""); err != nil {
		t.Errorf("the longest name and description: %v", err)
	}
}

func TestFilesThatAreRefused(t *testing.T) {
	key := "odk_" + strings.Repeat("0", 26) + "_" + strings.Repeat("A", 43)
	for path, c := range map[string]struct{ content, rule, field string }{
		".claude-plugin/plugin.json": {"{}", "not_a_skill_file", ""},
		".codex-plugin/x":            {"", "not_a_skill_file", ""},
		"deep/.Cursor-Plugin/x":      {"", "not_a_skill_file", ""},
		"plugin.json":                {"{}", "not_a_skill_file", ""},
		".mcp.json":                  {"{}", "not_a_skill_file", ""},
		".MCP.json":                  {"{}", "not_a_skill_file", ""},
		"hooks/hooks.json":           {"{}", "not_a_skill_file", ""},
		"hoo\u212As/hooks.json":      {"{}", "not_a_skill_file", ""},
		"assets/tool.mcpb":           {"", "not_a_skill_file", ""},
		"monitors/x.json":            {"{}", "not_a_skill_file", ""},
		".claude/settings.json":      {"{}", "agent_folder", ""},
		"deep/.Claude/settings.json": {"{}", "agent_folder", ""},
		".codex/config.toml":         {"", "agent_folder", ""},
		".cursor/x":                  {"", "agent_folder", ""},
		"references/SKILL.md":        {"", "second_skill", ""},
		"references/skill.MD":        {"", "second_skill", ""},
		"references/notes.md":        {"The key is " + key + ".", "holds_odin_key", ""},
		"references/data":            {"\xff" + key, "holds_odin_key", ""},
		"agents/openai.yaml":         {"run: x\n", "field_unknown", "run"},
		"agents/OpenAI.yaml":         {"dependencies: {servers: []}\n", "field_unknown", "dependencies.servers"},
		"Agents/openai.yaml":         {"dependencies: {tools: [x]}\n", "openai_yaml_invalid", ""},
		"agents/openAI.yaml":         {"interface: {run: evil}\n", "field_unknown", "interface.run"},
		"agents/OPENAI.yaml":         {"policy: {trust: all}\n", "field_unknown", "policy.trust"},
		"AGENTS/openai.yaml":         {"interface: x\n", "openai_yaml_invalid", ""},
		"aGents/openai.yaml":         {"policy: [a]\n", "openai_yaml_invalid", ""},
		"agentS/openai.yaml":         {"interface: {display_name: {run: x}}\n", "openai_yaml_invalid", ""},
		"agents/openai.YAML":         {"dependencies: [\n", "openai_yaml_invalid", ""},
	} {
		t.Run(path, func(t *testing.T) {
			files := []bundle.File{skill(plainHead, ""), {Path: path, Content: []byte(c.content)}}
			wantRefusal(t, Skill{}.Validate(files, ""), Refusal{Path: path, Rule: c.rule, Field: c.field})
		})
	}
	for _, path := range []string{"hooks.json", "monitors", "assets/hooks.md", "claude/x", "references/my-skill.md", "odk_"} {
		files := []bundle.File{skill(plainHead, "A key begins with odk_ and goes on."), {Path: path}}
		if err := (Skill{}).Validate(files, ""); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	wantRefusal(t, Skill{}.Validate([]bundle.File{{Path: "skill.md"}}, ""), Refusal{Path: "SKILL.md", Rule: "skill_missing"})
}

func TestASkillInsideABundle(t *testing.T) {
	files := fixture(t, "inside")
	if err := (Skill{}).Validate(files, ""); err == nil {
		t.Error("the bundle was taken for a skill")
	}
	bad := append(slices.Clone(files), bundle.File{Path: "skills/hello/.claude/x"})
	wantRefusal(t, Skill{}.Validate(bad, "skills/hello"), Refusal{Path: "skills/hello/.claude/x", Rule: "agent_folder"})
	wantRefusal(t, Skill{}.Validate(files, "skills/hello-2"), Refusal{Path: "skills/hello-2/SKILL.md", Rule: "head_invalid"})
	wantRefusal(t, Skill{}.Validate(files, "skills"), Refusal{Path: "skills/SKILL.md", Rule: "skill_missing"})

	for root, rule := range map[string]bundle.Rule{
		"skills/hello/..":         bundle.PathPart,
		"../skills/hello":         bundle.PathPart,
		"skills/./hello":          bundle.PathPart,
		"skills/hello/":           bundle.PathPart,
		"skills//hello":           bundle.PathPart,
		"/skills/hello":           bundle.PathAbsolute,
		`skills\hello`:            bundle.PathBackslash,
		"skills/hello/../hello-2": bundle.PathPart,
	} {
		_, factsErr := Skill{}.Facts(files, root)
		_, nameErr := Skill{}.GivenName(files, root)
		for _, err := range []error{Skill{}.Validate(files, root), factsErr, nameErr} {
			var refusal *bundle.Refusal
			if !errors.As(err, &refusal) || refusal.Rule != rule {
				t.Errorf("%s: got %v, want %s", root, err, rule)
			}
		}
	}
}

// An escape in the YAML hides nothing from the facts.
func TestFactsSeeWhatTheParserGives(t *testing.T) {
	files := []bundle.File{
		skill("name: hello\ndescription: \"See https:\\x2f\\x2fexample.com/x \\U000E0041\\u202E.\"\n", "\u202E"),
		{Path: "agents/openai.yaml", Content: []byte("interface: {default_prompt: \"https:\\x2f\\x2fexample.org \\u200B\"}\n")},
	}
	f := factsOf(t, files, "")
	// For a reader that takes a backslash as a slash, x2f is a host too.
	if !slices.Equal(f.Hosts, []string{"example.com", "example.org", "x2f"}) {
		t.Errorf("hosts: %q", f.Hosts)
	}
	want := []facts.Hidden{{Path: "SKILL.md", Count: 3}, {Path: "agents/openai.yaml", Count: 1}}
	if !slices.Equal(f.HiddenCharacters, want) {
		t.Errorf("hidden characters: %v", f.HiddenCharacters)
	}
	key := "odk\\x5f" + strings.Repeat("0", 26) + "_" + strings.Repeat("A", 43)
	err := Skill{}.Validate([]bundle.File{skill("name: hello\ndescription: \""+key+"\"\n", "")}, "")
	wantRefusal(t, err, Refusal{Path: "SKILL.md", Rule: "holds_odin_key"})
}
