package states

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"

	"github.com/iRavenIO/brokkr/internal/domain"
)

func TestMayCheck(t *testing.T) {
	authz.RegisterRole("admin", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check")
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	admin, developer := credential.Caller{User: "me", Role: "admin", AMR: []string{"pwd"}}, credential.Caller{User: "me", Role: "developer"}
	guest := credential.Caller{User: "me", Attrs: map[string]string{publishAttribute: "true"}}
	mine, others := domain.Version{Publisher: "me"}, domain.Version{Publisher: "other"}
	now := clock.System{}.Now()
	since := func(age time.Duration) func(credential.Caller) (time.Time, bool) {
		return func(credential.Caller) (time.Time, bool) { return now.Add(-age), true }
	}
	signed := func(age time.Duration) credential.Caller {
		return credential.Caller{User: "me", Role: "admin", AMR: []string{"pwd"}, SignedInAt: now.Add(-age)}
	}
	for name, c := range map[string]struct {
		caller   credential.Caller
		version  domain.Version
		self     bool
		signedIn func(credential.Caller) (time.Time, bool)
		own      bool
		code     string
	}{
		"own, token says it":   {signed(4 * time.Minute), mine, true, SignedIn, true, ""},
		"own, token says old":  {signed(6 * time.Minute), mine, true, SignedIn, true, "sign_in_again"},
		"another person":       {admin, others, false, SignedIn, false, ""},
		"developer":            {developer, others, true, since(0), false, "forbidden"},
		"developer, own":       {developer, mine, true, since(0), false, "forbidden"},
		"guest, own":           {guest, mine, true, since(0), false, "forbidden"},
		"own":                  {admin, mine, false, since(0), true, "self_check"},
		"own, allowed":         {admin, mine, true, since(4 * time.Minute), true, ""},
		"own, old sign-in":     {admin, mine, true, since(6 * time.Minute), true, "sign_in_again"},
		"own, sign-in to come": {admin, mine, true, since(-time.Hour), true, "sign_in_again"},
		"own, not known":       {admin, mine, true, SignedIn, true, "sign_in_again"},
	} {
		k := Checks{Self: func() bool { return c.self }, Clock: clock.System{}, SignedIn: c.signedIn}
		own, err := k.MayCheck(c.caller, c.version)
		require.Equal(t, c.own, own, name)
		require.Equal(t, c.code, code(err), name)
	}
	_, err := Checks{Self: func() bool { return false }}.MayCheck(admin, mine)
	require.ErrorContains(t, err, "brokkr.check.self")
}

func TestMayApprove(t *testing.T) {
	authz.RegisterRole("admin", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check")
	for _, c := range []struct {
		methods []string
		code    string
	}{
		{nil, "sign_in_stronger"}, {[]string{"otp"}, "sign_in_stronger"}, {[]string{"other"}, "sign_in_stronger"}, {[]string{"mfa"}, "sign_in_stronger"},
		{[]string{"otp", "mfa"}, ""}, {[]string{"passkey"}, ""}, {[]string{"sso"}, ""}, {[]string{"pwd"}, ""}, {[]string{"pwd", "mfa"}, ""},
	} {
		caller := credential.Caller{User: "me", Role: "admin", AMR: c.methods}
		require.Equal(t, c.code, code(MayApprove(caller)), c.methods)
		_, err := Checks{}.MayCheck(caller, domain.Version{Publisher: "other"})
		require.Equal(t, c.code, code(err), c.methods)
	}
}

func TestHoldsRight(t *testing.T) {
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	authz.RegisterRole("reader", "brokkr.entries.read")
	may := map[string]string{publishAttribute: "true"}
	require.True(t, HoldsRight("developer", nil))
	require.True(t, HoldsRight("", may))
	require.False(t, HoldsRight("reader", may))
	require.False(t, HoldsRight("", nil))
}
