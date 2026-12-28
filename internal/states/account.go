package states

import (
	"slices"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
)

func init() {
	errs.Register("sign_in_stronger", 403, "Sign in with a passkey, a provider or a time-based code to approve.")
}

// MayApprove refuses a caller who signed in with a mailed code alone, or nobody knows how: whoever reads a person's mail could
// be that caller.
func MayApprove(c credential.Caller) error {
	has := func(method string) bool { return slices.Contains(c.AMR, method) }
	if has("otp") && !has("mfa") || !slices.ContainsFunc([]string{"otp", "passkey", "sso", "pwd"}, has) {
		return errs.New("sign_in_stronger")
	}
	return nil
}

// HoldsRight says whether an account with this role and these attributes may publish or check.
func HoldsRight(role string, attrs map[string]string) bool {
	return authz.RoleHolds(role, "brokkr.publish") || authz.RoleHolds(role, "brokkr.check") || role == "" && attrs[publishAttribute] == "true"
}
