package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
)

// What each role may do: owner, admin, developer, reader.
func TestRoles(t *testing.T) {
	for permission, holds := range map[string][4]bool{
		"brokkr.index.read":       {true, true, true, true},
		"brokkr.entries.read":     {true, true, true, true},
		"brokkr.publish":          {true, true, true, false},
		"brokkr.entries.manage":   {true, true, false, false},
		"brokkr.check":            {true, true, false, false},
		"brokkr.block":            {true, true, false, false},
		"brokkr.inspect":          {true, true, false, false},
		"brokkr.epoch.start":      {true, false, false, false},
		"brokkr.accounts.confirm": {true, false, false, false},
		"brokkr.other":            {false, false, false, false},
	} {
		for i, role := range []string{"owner", "admin", "developer", "reader"} {
			require.Equal(t, holds[i], authz.RoleHolds(role, permission), "%s %s", role, permission)
		}
	}
}
