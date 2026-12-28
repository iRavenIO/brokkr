// Package states holds the rules on who may do what with an entry and its versions.
package states

import (
	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// publishAttribute lets a user without a role publish, for groups the user is in.
const publishAttribute = "brokkr_publish"

func init() {
	errs.Register("attributes_missing", 403,
		"Your sign-in carried no attributes, so Brokkr cannot see whether you may publish. They are left out when they are too large.")
}

// IsMember says whether the caller has a role that sees every entry.
func IsMember(c credential.Caller) bool { return authz.RoleHolds(c.Role, "brokkr.entries.read") }

// IsGuest says whether the caller has no role but may publish.
func IsGuest(c credential.Caller) bool { return c.Role == "" && c.Attrs[publishAttribute] == "true" }

// MayMake refuses a caller who may make no entry and publish nothing.
func MayMake(c credential.Caller) error {
	switch {
	case authz.RoleHolds(c.Role, "brokkr.publish") || IsGuest(c):
		return nil
	case c.Role == "" && len(c.Attrs) == 0:
		return errs.New("attributes_missing")
	}
	return errs.New("forbidden")
}

// MaySee says whether the caller may see the entry and its owner's work on it.
func MaySee(c credential.Caller, e domain.Entry) bool {
	return IsMember(c) || IsGuest(c) && c.User == e.Owner
}

// MayChange says whether the caller may change what can change of an entry.
func MayChange(c credential.Caller, e domain.Entry) bool {
	return MaySee(c, e) && (c.User == e.Owner || authz.RoleHolds(c.Role, "brokkr.entries.manage"))
}

// MayWiden says whether the caller may show the entry to more people. Nobody has checked it for them, so once it has a
// version this takes more than being its owner.
func MayWiden(c credential.Caller, e domain.Entry) bool {
	return e.Current == nil && c.User == e.Owner && MayMake(c) == nil
}
