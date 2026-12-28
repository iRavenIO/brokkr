package states

import (
	"time"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// freshSignIn is how old the sign-in of somebody who checks their own version may be.
const freshSignIn = 5 * time.Minute

func init() {
	errs.Register("self_check", 403, "You published this version, so another person has to check it. If there is no other person, "+
		"the owner of the installation can switch on the setting brokkr.check.self.")
	errs.Register("sign_in_again", 403, "This needs a sign-in of the last 5 minutes. Sign in again.")
}

// Checks holds the rule on who may give a version to other people: by checking it, by making it current, or by showing its
// entry to more of them.
type Checks struct {
	// Self is the setting that lets a person check their own version.
	Self  func() bool
	Clock clock.Clock
	// SignedIn gives the time at which the caller signed in, or false when it is not known.
	SignedIn func(credential.Caller) (time.Time, bool)
}

// MayCheck refuses a caller who may not, and says whether the version is the caller's own.
func (k Checks) MayCheck(c credential.Caller, v domain.Version) (self bool, err error) {
	if !authz.RoleHolds(c.Role, "brokkr.check") {
		return false, errs.New("forbidden")
	}
	if err := MayApprove(c); err != nil {
		return false, err
	}
	switch {
	case c.User != v.Publisher:
		return false, nil
	case !k.Self():
		return true, errs.New("self_check")
	}
	return true, k.Fresh(c)
}

// Fresh refuses a caller whose sign-in is older than 5 minutes, or not known.
func (k Checks) Fresh(c credential.Caller) error {
	at, known := k.SignedIn(c)
	// A time ahead of the clock is no proof of a fresh sign-in.
	if age := k.Clock.Now().Sub(at); !known || age < -time.Minute || age > freshSignIn {
		return errs.New("sign_in_again")
	}
	return nil
}

// SignedIn gives the time of the sign-in that the caller's token carries. A Heimdall that does not write it, and a token of
// another application, leave it not known.
func SignedIn(c credential.Caller) (time.Time, bool) { return c.SignedInAt, !c.SignedInAt.IsZero() }
