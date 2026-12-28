package entries

import (
	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// publishAttribute lets a user without a role publish, for groups the user is in.
const publishAttribute = "brokkr_publish"

func isMember(c credential.Caller) bool { return authz.RoleHolds(c.Role, "brokkr.entries.read") }

// isGuest says whether the caller has no role but may publish.
func isGuest(c credential.Caller) bool { return c.Role == "" && c.Attrs[publishAttribute] == "true" }

func mayPublish(c credential.Caller) bool {
	return authz.RoleHolds(c.Role, "brokkr.publish") || isGuest(c)
}

func maySee(c credential.Caller, e domain.Entry) bool {
	return isMember(c) || isGuest(c) && c.User == e.Owner
}

func mayChange(c credential.Caller, e domain.Entry) bool {
	return maySee(c, e) && (c.User == e.Owner || authz.RoleHolds(c.Role, "brokkr.entries.manage"))
}

// mayWiden says whether the caller may show the entry to more people. Nobody has checked it for them, so once it has a
// version this takes more than being its owner.
func mayWiden(c credential.Caller, e domain.Entry) bool {
	return e.Current == nil && c.User == e.Owner && mayPublish(c)
}
