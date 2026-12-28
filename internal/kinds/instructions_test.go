package kinds

import (
	"strings"
	"testing"

	"github.com/iRavenIO/brokkr/bundle"
)

func TestStandingInstructionsAreRefused(t *testing.T) {
	for _, name := range []string{
		"CLAUDE.md", "claude.MD", "CLAUDE.local.md", "AGENTS.md", "AGENTS.override.md", "GEMINI.md", ".cursorrules",
		".windsurfrules", ".windsurf/rules/x.md", ".devin/rules/x.md", ".github/copilot-instructions.md",
		".GitHub/copilot-instructions.md", ".github/instructions/go.instructions.md",
		".github/instructions/deep/go.instructions.md",
	} {
		for _, folder := range []string{"", "assets/deep/"} {
			path := folder + name
			files := []bundle.File{skill(plainHead, ""), {Path: path}}
			wantRefusal(t, Skill{}.Validate(files, ""), Refusal{Path: path, Rule: "agent_instructions"})

			inside := []bundle.File{{Path: "skills/hello/SKILL.md", Content: files[0].Content}, {Path: "skills/hello/" + path}}
			wantRefusal(t, Skill{}.Validate(inside, "skills/hello"), Refusal{Path: "skills/hello/" + path, Rule: "agent_instructions"})
			beside := []bundle.File{inside[0], {Path: path}, {Path: "skills/" + path}}
			if err := (Skill{}).Validate(beside, "skills/hello"); err != nil {
				t.Errorf("%s beside the skill: %v", path, err)
			}
		}
	}
	for _, path := range []string{
		"CLAUDE.md.template", "MY-CLAUDE.md", "references/agents.txt", ".github/workflows/x.yml",
		".github/instructions/notes.md", "copilot-instructions.md", "windsurf/x",
	} {
		if err := (Skill{}).Validate([]bundle.File{skill(plainHead, ""), {Path: path}}, ""); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	err := Skill{}.Validate([]bundle.File{skill(plainHead, ""), {Path: "CLAUDE.md"}}, "")
	if !strings.Contains(err.Error(), "CLAUDE.md.template") {
		t.Errorf("the message names no way out: %v", err)
	}
}
