package states

import (
	"slices"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

func init() {
	errs.Register("version_state", 409, "The state of this version does not allow it.")
}

// from names the states that lead to each state of a version that was called back. Nothing leads back.
var from = map[string][]string{
	domain.Withdrawn: {domain.Offered, domain.Checked},
	domain.Blocked:   {domain.Offered, domain.Checked, domain.Withdrawn},
}

func move(v domain.Version, to string) error {
	if !slices.Contains(from[to], v.State) {
		return errs.New("version_state", map[string]any{"state": v.State})
	}
	return nil
}

// MayWithdraw refuses a caller who neither published the version nor checks versions.
func MayWithdraw(c credential.Caller, v domain.Version) error {
	if authz.RoleHolds(c.Role, "brokkr.check") || c.User == v.Publisher && (IsMember(c) || IsGuest(c)) {
		return nil
	}
	return errs.New("forbidden")
}

// Withdraw gives the state of a version that the caller withdraws, or refuses. may is the rule on who may.
func Withdraw(c credential.Caller, v domain.Version, may func(credential.Caller, domain.Version) error) (string, error) {
	if err := may(c, v); err != nil {
		return "", err
	}
	return domain.Withdrawn, move(v, domain.Withdrawn)
}

// Block refuses a caller who may not block the version, and a version that is blocked.
func Block(c credential.Caller, v domain.Version) error {
	if !authz.RoleHolds(c.Role, "brokkr.block") {
		return errs.New("forbidden")
	}
	return move(v, domain.Blocked)
}

// MayInspect says whether the caller gets the files of a blocked version.
func MayInspect(c credential.Caller) bool { return authz.RoleHolds(c.Role, "brokkr.inspect") }
