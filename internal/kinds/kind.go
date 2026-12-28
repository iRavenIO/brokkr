// Package kinds holds the checks of each kind of bundle.
package kinds

import (
	"fmt"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/facts"
)

// Kind is one form that a bundle can have. The root is a folder in the bundle, because one kind can hold another; it
// is empty when the bundle itself has this form. Paths in refusals and facts are those of the bundle.
type Kind interface {
	Name() string
	// Validate gives a *Refusal, or a *bundle.Refusal for a root that is not a path in a bundle.
	Validate(files []bundle.File, root string) error
	// What follows is for files that Validate took.
	Facts(files []bundle.File, root string) (facts.Facts, error)
	// GivenName is the name that the bundle gives itself.
	GivenName(files []bundle.File, root string) (string, error)
	// Description is what an agent reads of the bundle before it opens it, or empty for a kind without one.
	Description(files []bundle.File, root string) (string, error)
}

// For gives the kind with a name, or false for one that this program does not know.
func For(name string) (Kind, bool) {
	for _, k := range []Kind{Skill{}} {
		if k.Name() == name {
			return k, true
		}
	}
	return nil, false
}

// Refusal says which rule of a kind a bundle breaks. Path and Field come from the bundle, so show them only quoted.
type Refusal struct {
	Path  string
	Rule  string
	Field string
}

const ruleInstructions = "agent_instructions"

// hints say what an author can do.
var hints = map[string]string{
	"head_invalid":   `every reader of YAML must read the head alike: no tab, no "---" inside it, no key twice, and no value that goes on at the start of a line`,
	ruleInstructions: "agents obey a file with this name; give a template another one, such as CLAUDE.md.template",
}

func (r *Refusal) Error() string {
	text := fmt.Sprintf("the bundle is refused at %q: %s", r.Path, r.Rule)
	if r.Field != "" {
		text += fmt.Sprintf(" %q", r.Field)
	}
	if hint := hints[r.Rule]; hint != "" {
		text += ": " + hint
	}
	return text
}

func checkRoot(root string) error {
	if root == "" {
		return nil
	}
	_, err := bundle.ListOf([]bundle.File{{Path: root}})
	return err
}
