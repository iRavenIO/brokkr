package states

import (
	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// MayPublish refuses a caller who may not add a version to the entry. An entry that the caller may not see is not found.
func MayPublish(c credential.Caller, e domain.Entry) error {
	if err := MayMake(c); err != nil {
		return err
	}
	if !MaySee(c, e) {
		return errs.New("not_found")
	}
	return nil
}

// MayRead says whether the caller may read a version and its files. Nobody has checked one that is offered, so only its
// publisher and those who check get it, also after it was called back. One that was checked is for every member.
func MayRead(c credential.Caller, v domain.Version) bool {
	return authz.RoleHolds(c.Role, "brokkr.check") || v.CheckedAt != nil && IsMember(c) || c.User == v.Publisher && (IsMember(c) || IsGuest(c))
}
