package states

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

func code(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestVersions_WhoPublishesAndReads(t *testing.T) {
	authz.RegisterRole("admin", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check")
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	authz.RegisterRole("reader", "brokkr.entries.read")
	guest := func(attrs map[string]string) credential.Caller { return credential.Caller{User: "me", Attrs: attrs} }
	mine, others := domain.Entry{Owner: "me"}, domain.Entry{Owner: "other"}
	byMe, byOther := domain.Version{Publisher: "me", State: domain.Offered}, domain.Version{Publisher: "other", State: domain.Offered}
	for name, c := range map[string]struct {
		caller           credential.Caller
		toMine, toOthers string
		ownWork, allWork bool
	}{
		"admin":        {credential.Caller{User: "me", Role: "admin"}, "", "", true, true},
		"developer":    {credential.Caller{User: "me", Role: "developer"}, "", "", true, false},
		"reader":       {credential.Caller{User: "me", Role: "reader"}, "forbidden", "forbidden", true, false},
		"guest":        {guest(map[string]string{publishAttribute: "true"}), "", "not_found", true, false},
		"no attribute": {guest(map[string]string{"team": "a"}), "forbidden", "forbidden", false, false},
		"false":        {guest(map[string]string{publishAttribute: "false"}), "forbidden", "forbidden", false, false},
		"True":         {guest(map[string]string{publishAttribute: "True"}), "forbidden", "forbidden", false, false},
		"1":            {guest(map[string]string{publishAttribute: "1"}), "forbidden", "forbidden", false, false},
		"none at all":  {guest(nil), "attributes_missing", "attributes_missing", false, false},
	} {
		require.Equal(t, c.toMine, code(MayPublish(c.caller, mine)), name)
		require.Equal(t, c.toOthers, code(MayPublish(c.caller, others)), name)
		require.Equal(t, c.ownWork, MayRead(c.caller, byMe), name)
		require.Equal(t, c.allWork, MayRead(c.caller, byOther), name)
	}
}
