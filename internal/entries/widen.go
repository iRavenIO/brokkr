package entries

import (
	"context"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
)

// mayWiden refuses a caller who may not show the entry to more people. They would get its current version, so where there is
// one the caller must be somebody who may check it. A current version that changes meanwhile changes the revision of the
// entry, so that the write fails and this is asked again.
func (s *Service) mayWiden(ctx context.Context, c credential.Caller, e domain.Entry) error {
	if e.Current == nil {
		if !states.MayWiden(c, e) {
			return errs.New("forbidden", map[string]any{"field": "read"})
		}
		return nil
	}
	v, found, err := s.Versions.ByNumber(ctx, e.ID, *e.Current)
	if err != nil {
		return err
	}
	if !found {
		return errs.New("forbidden", map[string]any{"field": "read"})
	}
	_, err = s.MayCheck(c, v)
	return err
}
