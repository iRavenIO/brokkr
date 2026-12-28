package kinds

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/facts"
)

const skillFile = "SKILL.md"

// Skill is a folder in the form of the Agent Skills specification.
type Skill struct{}

var _ Kind = Skill{}

func (Skill) Name() string { return "skill" }

var (
	skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	odinKey   = regexp.MustCompile(`odk_[0-9a-hjkmnp-tv-z]{26}_[A-Za-z0-9_-]{43}`)
)

func (Skill) Validate(files []bundle.File, root string) error {
	if err := checkRoot(root); err != nil {
		return err
	}
	below := facts.Below(files, root)
	head, err := headOf(below, root)
	if err != nil {
		return err
	}
	at := path.Join(root, skillFile)
	for _, f := range head {
		if !slices.Contains(wordFields, f.name) && !slices.Contains(quietFields, f.name) {
			return &Refusal{Path: at, Rule: "field_unknown", Field: f.name}
		}
	}
	name, ok := textOf(head, "name")
	switch {
	case !ok:
		return &Refusal{Path: at, Rule: "name_missing"}
	case !ValidName(name):
		return &Refusal{Path: at, Rule: "name_invalid"}
	}
	description, ok := textOf(head, "description")
	switch {
	case !ok || strings.TrimSpace(description) == "":
		return &Refusal{Path: at, Rule: "description_missing"}
	case utf8.RuneCountInString(description) > 1024:
		return &Refusal{Path: at, Rule: "description_too_long"}
	}
	var f facts.Facts
	if err := addHead(&f, head, at); err != nil {
		return err
	}
	if _, err := serversOf(below); err != nil {
		return err
	}
	for _, file := range below {
		parts := foldedParts(file.Place)
		switch {
		case root == "" && isOfPlugin(parts):
			return &Refusal{Path: file.Path, Rule: "not_a_skill_file"}
		case isOfAgent(parts):
			return &Refusal{Path: file.Path, Rule: "agent_folder"}
		case isInstructions(parts):
			return &Refusal{Path: file.Path, Rule: ruleInstructions}
		case parts[len(parts)-1] == "skill.md" && file.Place != skillFile:
			return &Refusal{Path: file.Path, Rule: "second_skill"}
		}
		if odinKey.Match(file.Content) || odinKey.MatchString(file.Decoded) {
			return &Refusal{Path: file.Path, Rule: "holds_odin_key"}
		}
	}
	return nil
}

func (Skill) Facts(files []bundle.File, root string) (facts.Facts, error) {
	if err := checkRoot(root); err != nil {
		return facts.Facts{}, err
	}
	below := facts.Below(files, root)
	head, err := headOf(below, root)
	if err != nil {
		return facts.Facts{}, err
	}
	servers, err := serversOf(below)
	if err != nil {
		return facts.Facts{}, err
	}
	f := facts.Common(below)
	f.AsksServers = servers
	if err := addHead(&f, head, path.Join(root, skillFile)); err != nil {
		return facts.Facts{}, err
	}
	for _, file := range below {
		if file.Place == skillFile {
			f.RunsAtLoad = facts.RunsAtLoad(file.Path, string(file.Content))
		}
	}
	f.Fit()
	return f, nil
}

func (Skill) GivenName(files []bundle.File, root string) (string, error) {
	return ofHead(files, root, "name", "name_missing")
}

func (Skill) Description(files []bundle.File, root string) (string, error) {
	return ofHead(files, root, "description", "description_missing")
}

func ofHead(files []bundle.File, root, field, missing string) (string, error) {
	if err := checkRoot(root); err != nil {
		return "", err
	}
	head, err := headOf(facts.Below(files, root), root)
	if err != nil {
		return "", err
	}
	text, ok := textOf(head, field)
	if !ok {
		return "", &Refusal{Path: path.Join(root, skillFile), Rule: missing}
	}
	return text, nil
}

// headOf also keeps in the file what the head says to a parser.
func headOf(files []facts.File, root string) ([]field, error) {
	at := path.Join(root, skillFile)
	for i, f := range files {
		if f.Place != skillFile {
			continue
		}
		if !utf8.Valid(f.Content) {
			return nil, &Refusal{Path: at, Rule: "skill_not_utf8"}
		}
		text, head, err := readHead(string(f.Content))
		if err != nil {
			return nil, &Refusal{Path: at, Rule: "head_invalid"}
		}
		files[i].Encoded, files[i].Decoded = text, textsOf(head)
		return head, nil
	}
	return nil, &Refusal{Path: at, Rule: "skill_missing"}
}

// ValidName says whether a skill, and so an entry of the library, may have this name.
func ValidName(name string) bool {
	return len(name) <= 64 && skillName.MatchString(name) && !isOldBool(name)
}

func textOf(head []field, name string) (string, bool) {
	for _, f := range head {
		if f.name == name && isText(f.value) {
			return f.value.Value, true
		}
	}
	return "", false
}

// isOldBool finds a word that YAML 1.1 reads as true or false, so that some agents see no name.
func isOldBool(name string) bool {
	return slices.Contains([]string{"y", "n", "yes", "no", "on", "off"}, name)
}

// foldedParts gives the parts of a path as a file system without case would compare them.
func foldedParts(place string) []string {
	return strings.Split(cases.Fold().String(norm.NFKC.String(place)), "/")
}

// isOfPlugin finds a file that an agent may run or load by itself.
func isOfPlugin(parts []string) bool {
	last := len(parts) - 1
	for _, folder := range parts[:last] {
		switch folder {
		case ".claude-plugin", ".codex-plugin", ".cursor-plugin", "monitors":
			return true
		}
	}
	switch parts[last] {
	case "plugin.json", ".mcp.json":
		return true
	case "hooks.json":
		return last > 0 && parts[last-1] == "hooks"
	}
	return strings.HasSuffix(parts[last], ".mcpb")
}

// isOfAgent finds a file in a folder where an agent keeps its settings.
func isOfAgent(parts []string) bool {
	return slices.ContainsFunc(parts[:len(parts)-1], func(folder string) bool {
		return folder == ".claude" || folder == ".codex" || folder == ".cursor"
	})
}

// The fields of agents/openai.yaml: https://learn.chatgpt.com/docs/build-skills
var openaiFields = map[string][]string{
	"interface":    {"brand_color", "default_prompt", "display_name", "icon_large", "icon_small", "short_description"},
	"policy":       {"allow_implicit_invocation"},
	"dependencies": {"tools"},
}

// serversOf reads agents/openai.yaml, where a skill asks Codex for tools and servers. It also keeps in the file what
// the file says to a parser.
func serversOf(files []facts.File) ([]facts.Server, error) {
	var servers []facts.Server
	for i, file := range files {
		if strings.Join(foldedParts(file.Place), "/") != "agents/openai.yaml" {
			continue
		}
		invalid := &Refusal{Path: file.Path, Rule: "openai_yaml_invalid"}
		text := strings.ReplaceAll(string(file.Content), "\r\n", "\n")
		if !utf8.ValidString(text) {
			return nil, invalid
		}
		fields, err := readYAML(text)
		if err != nil {
			return nil, invalid
		}
		files[i].Encoded, files[i].Decoded = text, textsOf(fields)
		for _, field := range fields {
			known, ok := openaiFields[field.name]
			if !ok {
				return nil, &Refusal{Path: file.Path, Rule: "field_unknown", Field: field.name}
			}
			if field.value.Kind != yaml.MappingNode {
				return nil, invalid
			}
			for j := 0; j < len(field.value.Content); j += 2 {
				name, value := field.value.Content[j].Value, field.value.Content[j+1]
				if !slices.Contains(known, name) {
					return nil, &Refusal{Path: file.Path, Rule: "field_unknown", Field: field.name + "." + name}
				}
				if name != "tools" {
					if value.Kind != yaml.ScalarNode {
						return nil, invalid
					}
					continue
				}
				found, ok := toolEntries(value)
				if !ok {
					return nil, invalid
				}
				servers = append(servers, found...)
			}
		}
	}
	return servers, nil
}

func toolEntries(n *yaml.Node) ([]facts.Server, bool) {
	var tools []map[string]any
	if n.Kind != yaml.SequenceNode || n.Decode(&tools) != nil {
		return nil, false
	}
	var servers []facts.Server
	for _, tool := range tools {
		entry, err := json.Marshal(tool)
		if err != nil || len(tool) == 0 {
			return nil, false
		}
		address, _ := tool["url"].(string)
		servers = append(servers, facts.Server{Address: address, Entry: string(entry)})
	}
	return servers, true
}

// addHead adds the facts of the head, and refuses a field whose form it does not know.
func addHead(f *facts.Facts, head []field, at string) error {
	for _, field := range head {
		ok := true
		switch field.name {
		case "name", "description":
			continue
		case "hooks":
			f.HeadHooks, ok = hooksOf(field.value)
		case "allowed-tools":
			f.AsksTools, ok = toolsOf(field.value)
		case "disallowed-tools":
			f.DeniesTools, ok = toolsOf(field.value)
		case "license":
			if ok = isText(field.value); ok && field.value.Value != "" {
				if f.Licence == nil {
					f.Licence = &facts.Licence{}
				}
				f.Licence.Field = field.value.Value
			}
		default:
			if slices.Contains(runFields, field.name) {
				ok = field.value.Kind == yaml.ScalarNode
				f.RunSettings = append(f.RunSettings, facts.Setting{Field: field.name, Value: field.value.Value})
			} else {
				f.OtherFields = append(f.OtherFields, field.name)
			}
		}
		if !ok {
			return &Refusal{Path: at, Rule: "field_invalid", Field: field.name}
		}
	}
	slices.Sort(f.OtherFields)
	return nil
}

// hooksOf reads moment, then groups with a matcher and a list "hooks", then the handlers. A handler is given whole.
func hooksOf(n *yaml.Node) ([]facts.Hook, bool) {
	var moments map[string][]struct {
		Matcher string           `yaml:"matcher"`
		Hooks   []map[string]any `yaml:"hooks"`
	}
	if n.Kind != yaml.MappingNode || !hasForm(n) || n.Decode(&moments) != nil {
		return nil, false
	}
	var out []facts.Hook
	for i := 0; i < len(n.Content); i += 2 {
		moment := n.Content[i].Value
		for _, group := range moments[moment] {
			for _, handler := range group.Hooks {
				text, err := json.Marshal(handler)
				if err != nil {
					return nil, false
				}
				out = append(out, facts.Hook{Moment: moment, Matcher: group.Matcher, Handler: string(text)})
			}
		}
	}
	return out, true
}

func hasForm(moments *yaml.Node) bool {
	for i := 1; i < len(moments.Content); i += 2 {
		groups := moments.Content[i]
		if groups.Kind != yaml.SequenceNode {
			return false
		}
		for _, group := range groups.Content {
			if group.Kind != yaml.MappingNode {
				return false
			}
			handlers := false
			for j := 0; j < len(group.Content); j += 2 {
				value := group.Content[j+1]
				switch group.Content[j].Value {
				case "matcher":
					if !isText(value) {
						return false
					}
				case "hooks":
					handlers = value.Kind == yaml.SequenceNode
					for _, handler := range value.Content {
						handlers = handlers && handler.Kind == yaml.MappingNode
					}
				default:
					return false
				}
			}
			if !handlers {
				return false
			}
		}
	}
	return true
}

// toolsOf takes a list, or a text with spaces or commas between the tools. A space in brackets belongs to a tool.
func toolsOf(n *yaml.Node) ([]string, bool) {
	var tools []string
	if n.Kind == yaml.SequenceNode {
		for _, tool := range n.Content {
			if !isText(tool) {
				return nil, false
			}
			tools = append(tools, tool.Value)
		}
		return tools, true
	}
	if !isText(n) {
		return nil, false
	}
	depth := 0
	return strings.FieldsFunc(n.Value, func(r rune) bool {
		switch r {
		case '(':
			depth++
		case ')':
			depth = max(depth-1, 0)
		}
		return depth == 0 && (r == ' ' || r == ',' || r == '\n' || r == '\t')
	}), true
}
