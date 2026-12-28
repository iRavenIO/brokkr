// Package pass brings the database and the records of the blocks together again, so that a block outlives the loss of either.
package pass

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/iRavenIO/odin/pkg/blob"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/logx"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/store"
)

const (
	// By is the actor of a block that the pass sets.
	By = "internal"

	// listed is how many objects the store gives at once.
	listed = 1000
	// looks bounds how many records of versions that are blocked already are opened in one pass. The next goes on.
	looks = 500
	// again bounds how many records that did not open are tried again in one pass. They have a bound of their own, so that a
	// heap of them keeps no other record from its look.
	again = 100
	// remembered bounds what is kept in memory of the records that were opened.
	remembered = 20_000
	// failures is how many errors end a pass. Before that, one record that cannot be read keeps no other from its effect.
	failures = 20
	rows     = 500
)

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Pass is the work that every copy of the library does at its start and every minute. One goroutine runs it.
type Pass struct {
	Versions *store.Versions
	Blocks   *store.Blocks
	// Block sets every version with the files of a record to blocked.
	Block func(ctx context.Context, b store.Block) error
	// Forged and Many tell the owner whether a record does not open, and whether very many versions are blocked.
	Forged, Many func(ctx context.Context, on bool)

	seen map[string]look
}

// look is what an object was when it was opened. While it is the same, one that opened is not opened again. One that did not is
// tried again, because the key service may have lacked its key for a while.
type look struct {
	size     int64
	modified time.Time
	forged   bool
}

type round struct {
	*Pass
	seen   map[string]look
	looks  int
	again  int
	forged bool
	// all says that nothing was left for the next pass.
	all    bool
	failed []error
}

// Run does one pass.
func (p *Pass) Run(ctx context.Context) error {
	r := &round{Pass: p, seen: map[string]look{}, all: true}
	err := r.run(ctx)
	if err == nil {
		p.seen = r.seen
	}
	err = errors.Join(append(r.failed, err)...)
	if r.forged {
		logx.Event(ctx, "pass.block_forged", logx.ErrorKind("object"))
	}
	// That there is none is only known when everything was looked at.
	if r.forged || r.all && err == nil {
		p.Forged(ctx, r.forged)
	}
	count, _, failed := p.Versions.Blocked(ctx, "")
	if failed != nil {
		return errors.Join(err, failed)
	}
	p.Many(ctx, count >= domain.ManyBlocked)
	return err
}

func (r *round) run(ctx context.Context) error {
	for after := ""; ; {
		objects, err := r.Blocks.List(ctx, after)
		if err != nil {
			return err
		}
		upto := ""
		if len(objects) == listed {
			upto = objects[len(objects)-1].Key
		}
		if err := r.records(ctx, objects); err != nil {
			return err
		}
		if err := r.missing(ctx, objects, after, upto); err != nil {
			return err
		}
		if upto == "" {
			return nil
		}
		after = upto
	}
}

// records looks at some of the records. Those with a version that is not blocked come first and are never left for later.
func (r *round) records(ctx context.Context, objects []blob.Object) error {
	var digests []string
	for _, o := range objects {
		if digestForm.MatchString(o.Key) {
			digests = append(digests, o.Key)
		} else {
			r.forged = true
		}
	}
	open, err := r.Versions.Unblocked(ctx, digests)
	if err != nil {
		return err
	}
	for _, first := range []bool{true, false} {
		for _, o := range objects {
			if open[o.Key] != first || !digestForm.MatchString(o.Key) {
				continue
			}
			if err := r.record(ctx, o, first); err != nil {
				if r.failed = append(r.failed, err); len(r.failed) == failures || ctx.Err() != nil {
					return errors.New("pass: too many errors")
				}
			}
		}
	}
	return nil
}

func (r *round) record(ctx context.Context, o blob.Object, open bool) error {
	was, known := r.Pass.seen[o.Key]
	known = known && was.size == o.Size && was.modified.Equal(o.Modified)
	switch {
	case open:
		// Whatever was seen before, this one is opened: a version waits for it.
	case known && (!was.forged || r.again == again):
		r.remember(o.Key, was)
		return nil
	case known:
		r.again++
	case r.looks == looks:
		r.all = false
		return nil
	default:
		r.looks++
	}
	b, err := r.Blocks.Get(ctx, o.Key)
	now := look{size: o.Size, modified: o.Modified}
	switch {
	case errors.Is(err, store.ErrForged):
		now.forged = true
	case errs.Is(err, "not_found"):
		return nil
	case err != nil:
		return err
	case open:
		b.By = By
		if err := r.Block(ctx, b); err != nil {
			return err
		}
	}
	r.remember(o.Key, now)
	return nil
}

func (r *round) remember(digest string, l look) {
	r.forged = r.forged || l.forged
	if len(r.seen) < remembered {
		r.seen[digest] = l
	}
}

// missing writes the records of the blocked digests in a range that are not among the objects of that range.
func (r *round) missing(ctx context.Context, objects []blob.Object, after, upto string) error {
	there := map[string]bool{}
	for _, o := range objects {
		there[o.Key] = true
	}
	for {
		blocked, err := r.Versions.BlockedAfter(ctx, after, upto, rows)
		if err != nil {
			return err
		}
		for _, b := range blocked {
			after = b.Digest
			if there[b.Digest] {
				continue
			}
			if err := r.Blocks.Keep(ctx, b); err != nil {
				return err
			}
		}
		if len(blocked) < rows {
			return nil
		}
	}
}
