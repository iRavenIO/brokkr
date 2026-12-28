package entries

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"
)

// GroupDeleted is the subject on which Heimdall tells of a group that is gone.
const GroupDeleted = "odin.heimdall.group.deleted"

const groupPage = 50

// Forget takes a deleted group out of every entry. The same message again finds nothing to do.
func (s *Service) Forget(ctx context.Context, m queue.Message) error {
	var data struct {
		Group string `json:"group"`
	}
	if json.Unmarshal(m.Data, &data) != nil || !ids.Valid(data.Group, "grp") {
		// It will not become readable, so it is not asked for again.
		logx.Event(ctx, "entries.message_refused", logx.ErrorKind("group"))
		return nil
	}
	var by queue.Actor
	if m.Actor != nil {
		by = *m.Actor
	}
	// An entry that was changed is not found again, so each page is the first of what is left.
	for idle := 0; idle < tries; idle++ {
		found, err := s.Store.OfGroup(ctx, data.Group, groupPage)
		if err != nil || len(found) == 0 {
			return err
		}
		for _, e := range found {
			e.Read = e.Read.Without(data.Group)
			now, done, err := s.Store.Change(ctx, e)
			if err != nil {
				return err
			}
			if done {
				s.tell(ctx, changed, by, now)
				idle = -1
			}
		}
	}
	return errors.New("entries: the entries changed at every write")
}
