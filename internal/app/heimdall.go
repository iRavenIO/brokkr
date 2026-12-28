package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/version"
)

// leastHeimdall is the first release of Heimdall whose tokens tell what a confirmation and a check of one's own version need.
const leastHeimdall = "0.7.0"

// heimdall looks at the releases of the running copies of Heimdall, and logs when one is too old. Nothing is refused for it.
type heimdall struct {
	cache cache.Registry
	// old is the release that was told last, or empty.
	old string
	// unknown says that it was told that the release is not known.
	unknown bool
}

// watch looks at the start and then from time to time, until ctx ends.
func (h *heimdall) watch(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		h.look(ctx)
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
}

func (h *heimdall) look(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, checkEvery)
	defer cancel()
	copies, err := h.cache.HGetAll(ctx, version.ServicesKey())
	if err != nil {
		return
	}
	now, err := h.cache.Time(ctx)
	if err != nil {
		return
	}
	old, known := oldest(copies, now)
	switch {
	case old != "" && old != h.old:
		logx.Event(ctx, "heimdall.too_old", logx.Version(logx.Word(old+" found, "+leastHeimdall+" needed")))
	case old == "" && !known && !h.unknown:
		h.unknown = true
		logx.Event(ctx, "heimdall.release_unknown", logx.Version(logx.Word(leastHeimdall+" needed")))
	}
	// A Heimdall that is not seen for a moment is still the one that was told.
	if old != "" || known {
		h.old = old
	}
}

// oldest gives the oldest release of the living copies of Heimdall if it is too old, and says whether the releases of all of
// them are known. Without a copy nothing is known.
func oldest(copies map[string]string, now time.Time) (string, bool) {
	least, _ := version.Parse(leastHeimdall)
	var found version.V
	old, seen, known := "", false, true
	for field, text := range copies {
		if !strings.HasPrefix(field, "heimdall:") {
			continue
		}
		var e version.Entry
		if json.Unmarshal([]byte(text), &e) != nil || now.Sub(time.UnixMilli(e.At)) >= version.EntryLife {
			continue
		}
		seen = true
		v, err := version.Parse(e.Release)
		switch {
		case err != nil || v == version.V{}:
			known = false
		case version.Newer(least, v) && (old == "" || before(v, found)):
			old, found = e.Release, v
		}
	}
	return old, seen && known
}

func before(a, b version.V) bool {
	return version.Newer(b, a) || !version.Newer(a, b) && a.Patch < b.Patch
}
