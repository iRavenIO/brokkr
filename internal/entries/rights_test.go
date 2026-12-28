package entries

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"

	"github.com/iRavenIO/brokkr/internal/domain"
)

func TestRights(t *testing.T) {
	// The program registers these for its roles.
	for role, permissions := range map[string][]string{
		"admin":     {"brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage"},
		"developer": {"brokkr.entries.read", "brokkr.publish"},
		"reader":    {"brokkr.entries.read"},
	} {
		authz.RegisterRole(role, permissions...)
	}
	user := func(role, attribute string) credential.Caller {
		c := credential.Caller{Kind: credential.User, User: "me", Role: role}
		if attribute != "" {
			c.Attrs = map[string]string{publishAttribute: attribute}
		}
		return c
	}
	version := int64(1)
	mine, others := domain.Entry{Owner: "me"}, domain.Entry{Owner: "other"}
	checked := domain.Entry{Owner: "me", Current: &version}
	for name, c := range map[string]struct {
		caller                                                                        credential.Caller
		publish, seeMine, seeOthers, changeMine, changeOthers, widenMine, widenOthers bool
	}{
		"admin":                    {user("admin", ""), true, true, true, true, true, true, false},
		"developer":                {user("developer", ""), true, true, true, true, false, true, false},
		"reader":                   {user("reader", ""), false, true, true, true, false, false, false},
		"reader with attribute":    {user("reader", "true"), false, true, true, true, false, false, false},
		"manager with attribute":   {user("manager", "true"), false, false, false, false, false, false, false},
		"guest":                    {user("", "true"), true, true, false, true, false, true, false},
		"nobody":                   {user("", ""), false, false, false, false, false, false, false},
		"attribute in other words": {user("", "True"), false, false, false, false, false, false, false},
	} {
		require.Equal(t, c.publish, mayPublish(c.caller), name)
		require.Equal(t, c.seeMine, maySee(c.caller, mine), name)
		require.Equal(t, c.seeOthers, maySee(c.caller, others), name)
		require.Equal(t, c.changeMine, mayChange(c.caller, mine), name)
		require.Equal(t, c.changeOthers, mayChange(c.caller, others), name)
		require.Equal(t, c.widenMine, mayWiden(c.caller, mine), name)
		require.Equal(t, c.widenOthers, mayWiden(c.caller, others), name)
		require.False(t, mayWiden(c.caller, checked), name)
	}
}
