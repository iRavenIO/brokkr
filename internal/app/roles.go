package app

import (
	"slices"

	"github.com/iRavenIO/odin/pkg/authz"
)

func init() {
	for role, permissions := range rolePermissions() {
		authz.RegisterRole(role, permissions...)
	}
}

// rolePermissions says what each role may do.
func rolePermissions() map[string][]string {
	reader := []string{"brokkr.index.read", "brokkr.entries.read"}
	developer := append(slices.Clone(reader), "brokkr.publish")
	admin := append(slices.Clone(developer), "brokkr.entries.manage", "brokkr.check", "brokkr.block", "brokkr.inspect")
	owner := append(slices.Clone(admin), "brokkr.epoch.start", "brokkr.accounts.confirm")
	return map[string][]string{"reader": reader, "developer": developer, "admin": admin, "owner": owner}
}
