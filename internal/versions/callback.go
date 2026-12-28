package versions

import (
	"context"
	"errors"
	"net/http"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	withdrawn = "odin.brokkr.version.withdrawn"
	blocked   = "odin.brokkr.version.blocked"

	blockedPage = 100
)

func init() {
	errs.Register("version_blocked", 410, "This version does harm and is blocked. Nobody can use it any more.")
	errs.Register("too_many_blocked", 409, "So many versions are blocked that the library takes no new ones.")
	errs.Register("block_not_done", 503, "The version is not blocked, because the block cannot be recorded now. Try again.")
	errs.Register("block_recorded", 503, "The block is recorded and takes effect within a minute.")
}

func reasonOf(r *http.Request) (string, error) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &in, maxBody); err != nil {
		return "", err
	}
	if !domain.ValidReason(in.Reason) {
		return "", httpx.Invalid("reason")
	}
	return in.Reason, nil
}

func (s *Service) withdraw(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	number, err := numberOf(r.PathValue("number"))
	if err != nil {
		return err
	}
	e, v, err := s.seen(r, number)
	if err != nil {
		return err
	}
	if _, err := states.Withdraw(c, v, s.MayWithdraw); err != nil {
		return err
	}
	reason, err := reasonOf(r)
	if err != nil {
		return err
	}
	v, err = s.Store.Withdraw(ctx, v, c.User, reason)
	if errors.Is(err, store.ErrState) {
		return errs.New("version_state")
	}
	if err != nil {
		return err
	}
	s.tell(ctx, withdrawn, c, e, v)
	return httpx.JSON(w, http.StatusOK, viewOf(e, v))
}

func (s *Service) block(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c := credential.From(ctx)
	number, err := numberOf(r.PathValue("number"))
	if err != nil {
		return err
	}
	e, v, err := s.seen(r, number)
	if err != nil {
		return err
	}
	if err := states.Block(c, v); err != nil {
		return err
	}
	reason, err := reasonOf(r)
	if err != nil {
		return err
	}
	b := store.Block{Digest: v.Digest, Reason: reason, By: c.User, At: s.Clock.Now().UnixMilli()}
	// From here on the block is finished also for a caller who is gone.
	ctx = context.WithoutCancel(ctx)
	if err := s.Blocks.Keep(ctx, b); err != nil {
		logx.Event(ctx, "versions.block_not_kept", logx.ErrorKind("store"), logx.ID(v.ID))
		return errs.New("block_not_done")
	}
	if err := s.Block(ctx, b, queue.Actor{Kind: c.Kind, ID: c.User}); err != nil {
		logx.Event(ctx, "versions.block_not_stored", logx.ErrorKind("store"), logx.ID(v.ID))
		return errs.New("block_recorded")
	}
	v, found, err := s.Store.ByNumber(ctx, e.ID, number)
	if err == nil && !found {
		err = errs.New("not_found")
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, viewOf(e, v))
}

// Block sets every version with the files of a record that is kept to blocked, and tells of each.
func (s *Service) Block(ctx context.Context, b store.Block, by queue.Actor) error {
	at, err := s.Store.Block(ctx, b.Digest, b.By, b.Reason)
	if err != nil {
		return err
	}
	for after := ""; ; {
		found, err := s.Store.BlockedBy(ctx, b.Digest, b.By, at, after, blockedPage)
		if err != nil {
			// The block stands, so this is no error.
			logx.Event(ctx, "versions.not_announced", logx.ErrorKind("store"))
			return nil
		}
		for _, n := range found {
			data := map[string]any{"entry": n.EntryID, "name": n.Name, "number": n.Number, "digest": b.Digest}
			if err := s.Queue.Publish(ctx, blocked, by, data); err != nil {
				logx.Event(ctx, "versions.not_announced", logx.ErrorKind("queue"), logx.ID(n.ID))
			}
			after = n.ID
		}
		if len(found) < blockedPage {
			return nil
		}
	}
}
