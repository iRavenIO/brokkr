package domain

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

const (
	// MaxVersions bounds how many versions an entry has.
	MaxVersions = 1000
	// Offered is the state of a version that nobody has checked.
	Offered = "offered"
	// Checked is the state of a version that a second person has checked.
	Checked = "checked"
	// Withdrawn is the state of a version that was a mistake. Nobody installs it anew.
	Withdrawn = "withdrawn"
	// Blocked is the state of a version that does harm. Nobody uses it any more.
	Blocked = "blocked"
	// MaxBlocked is the number of blocked digests at which nothing more is published. A block is never refused.
	MaxBlocked = 10_000
	// ManyBlocked is the number of blocked digests at which the owner is told.
	ManyBlocked = 8000

	maxLabel   = 64
	maxAddress = 500
	maxReason  = 500
)

// Version is one bundle under one entry. Its files are named by the digest and never change.
type Version struct {
	ID      string
	EntryID string
	Number  int64
	Digest  string
	Files   int
	Bytes   int64
	// Label is the author's own word for the version, for people to read.
	Label string
	// AgentDescription is what an agent reads of the skill before it opens it.
	AgentDescription string
	// List is the list of the files, as the digest is made of it.
	List      string
	Facts     json.RawMessage
	Origin    Origin
	State     string
	Publisher string
	OfferedAt int64
	// Checker and CheckedAt are nil before the check.
	Checker   *string
	CheckedAt *int64
	// SelfChecked says that the publisher was the checker.
	SelfChecked bool
	// Accepted names the facts that the checker took by name.
	Accepted []string
	// CalledBackBy and CalledBackAt are nil before the version is withdrawn or blocked. Reason is empty until then.
	CalledBackBy *string
	CalledBackAt *int64
	Reason       string
}

// ValidReason says whether a call back says why, in a text that shows as it is written.
func ValidReason(reason string) bool {
	return strings.TrimSpace(reason) != "" && isText(reason, maxReason, "\n")
}

// ValidLabel says whether a label is short and shows as it is written. It can be empty.
func ValidLabel(label string) bool { return isText(label, maxLabel, "") }

// Origin says where a version came from. That of the kind git is what the publisher says, and nobody looked.
type Origin struct {
	Kind    string `json:"kind"`
	Address string `json:"address,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Path    string `json:"path,omitempty"`
}

// Upload is the origin of a folder that a person sent.
var Upload = Origin{Kind: "upload"}

var commit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// ValidGit says whether o names one commit of a repository that anybody could ask for, and a folder in it. An address can
// hold a password, and this one is shown to others, so one with a user is refused.
func (o Origin) ValidGit() bool {
	if o.Kind != "git" || len(o.Address) > maxAddress || !isText(o.Address, maxAddress, "") || !commit.MatchString(o.Commit) {
		return false
	}
	u, err := url.Parse(o.Address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(o.Address, "?# ") {
		return false
	}
	return o.Path == "" || validFolder(o.Path)
}

func validFolder(path string) bool {
	if len(path) > 255 || !isText(path, 255, "") || strings.Contains(path, `\`) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
