package bundle

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Rule names the rule that a bundle breaks. The names are part of the interface and do not change.
type Rule string

const (
	PathTooLong     Rule = "path_too_long"
	PathNotUTF8     Rule = "path_not_utf8"
	PathControl     Rule = "path_control"
	PathBackslash   Rule = "path_backslash"
	PathAbsolute    Rule = "path_absolute"
	PathPart        Rule = "path_part"
	PathNotPortable Rule = "path_not_portable"
	PathNotNFC      Rule = "path_not_nfc"
	PathsEqual      Rule = "paths_equal"
	PathIsFolder    Rule = "path_is_folder"
	NotPlainFile    Rule = "not_plain_file"
	RunsNoScript    Rule = "runs_no_script"
	TooManyFiles    Rule = "too_many_files"
	TooManyBytes    Rule = "too_many_bytes"
	Empty           Rule = "empty"
	ArchiveBroken   Rule = "archive_broken"
	DigestDiffers   Rule = "digest_differs"
)

const maxPath = 255

// Refusal says which rule a bundle breaks and at which path. The path is empty when the rule is about the whole
// bundle. It comes from the bundle, so show it only quoted.
type Refusal struct {
	Path string
	Rule Rule
}

func (r *Refusal) Error() string {
	if r.Path == "" {
		return fmt.Sprintf("the bundle is refused: %s", r.Rule)
	}
	return fmt.Sprintf("the bundle is refused at %q: %s", r.Path, r.Rule)
}

// refuse keeps the path of a refusal short and valid, because the path itself can be the fault.
func refuse(path string, rule Rule) error {
	if len(path) > maxPath {
		end := maxPath
		for end > maxPath-utf8.UTFMax && !utf8.RuneStart(path[end]) {
			end--
		}
		path = path[:end]
	}
	return &Refusal{Path: strings.ToValidUTF8(path, "\uFFFD"), Rule: rule}
}
