package versions

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
)

type changedFile struct {
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`
}

type changedFact struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

type difference struct {
	// From is the number of the version that is compared with, or null for the first one.
	From    *int64                 `json:"from"`
	To      int64                  `json:"to"`
	Added   []listed               `json:"added"`
	Removed []listed               `json:"removed"`
	Changed []changedFile          `json:"changed"`
	Facts   map[string]changedFact `json:"facts"`
}

func (s *Service) changes(w http.ResponseWriter, r *http.Request) error {
	number, err := numberOf(r.PathValue("number"))
	if err != nil {
		return err
	}
	e, to, err := s.seen(r, number)
	if err != nil {
		return err
	}
	var from domain.Version
	if q := r.URL.Query(); q.Has("from") {
		if number, err = numberOf(q.Get("from")); err != nil {
			return httpx.Invalid("from")
		}
		if _, from, err = s.seen(r, number); err != nil {
			return err
		}
	} else {
		found := false
		if from, found, err = s.Store.Before(r.Context(), e.ID, number); err != nil {
			return err
		}
		if found && !states.MayRead(credential.From(r.Context()), from) {
			return errs.New("not_found")
		}
	}
	out, err := compare(from, to)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, out)
}

// compare names the files and the facts that differ. A version without a number stands for nothing at all.
func compare(from, to domain.Version) (difference, error) {
	out := difference{To: to.Number, Added: []listed{}, Removed: []listed{}, Changed: []changedFile{}, Facts: map[string]changedFact{}}
	if from.Number != 0 {
		out.From = &from.Number
	}
	before, now := map[string]string{}, map[string]bool{}
	for _, f := range filesOf(from.List) {
		before[f.Path] = f.SHA256
	}
	for _, f := range filesOf(to.List) {
		now[f.Path] = true
		switch was, there := before[f.Path]; {
		case !there:
			out.Added = append(out.Added, f)
		case was != f.SHA256:
			out.Changed = append(out.Changed, changedFile{f.Path, was, f.SHA256})
		}
	}
	for _, f := range filesOf(from.List) {
		if !now[f.Path] {
			out.Removed = append(out.Removed, f)
		}
	}
	old, facts := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	if from.Facts != nil {
		if err := json.Unmarshal(from.Facts, &old); err != nil {
			return out, err
		}
	}
	if err := json.Unmarshal(to.Facts, &facts); err != nil {
		return out, err
	}
	for name, v := range facts {
		if !bytes.Equal(old[name], v) {
			out.Facts[name] = changedFact{old[name], v}
		}
	}
	for name, v := range old {
		if _, there := facts[name]; !there {
			out.Facts[name] = changedFact{v, nil}
		}
	}
	return out, nil
}
