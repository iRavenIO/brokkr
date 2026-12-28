package versions

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/httpx"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
)

const timeForm = "2006-01-02T15:04:05.000Z"

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type view struct {
	ID               string          `json:"id"`
	Entry            string          `json:"entry"`
	Number           int64           `json:"number"`
	Digest           string          `json:"digest"`
	Files            int             `json:"files"`
	Bytes            int64           `json:"bytes"`
	Label            string          `json:"label"`
	AgentDescription string          `json:"agent_description"`
	Facts            json.RawMessage `json:"facts"`
	Origin           domain.Origin   `json:"origin"`
	State            string          `json:"state"`
	Publisher        string          `json:"publisher"`
	OfferedAt        string          `json:"offered_at"`
	Checker          *string         `json:"checker"`
	CheckedAt        *string         `json:"checked_at"`
	SelfChecked      bool            `json:"self_checked"`
	Accepted         []string        `json:"accepted"`
	CalledBackBy     *string         `json:"called_back_by"`
	CalledBackAt     *string         `json:"called_back_at"`
	Reason           string          `json:"reason"`
}

func viewOf(e domain.Entry, v domain.Version) view {
	at := func(ms int64) string { return time.UnixMilli(ms).UTC().Format(timeForm) }
	out := view{ID: v.ID, Entry: e.Name, Number: v.Number, Digest: v.Digest, Files: v.Files, Bytes: v.Bytes, Label: v.Label,
		AgentDescription: v.AgentDescription, Facts: v.Facts, Origin: v.Origin, State: v.State, Publisher: v.Publisher,
		OfferedAt: at(v.OfferedAt), Checker: v.Checker, SelfChecked: v.SelfChecked, Accepted: append([]string{}, v.Accepted...),
		CalledBackBy: v.CalledBackBy, Reason: v.Reason}
	if v.CheckedAt != nil {
		when := at(*v.CheckedAt)
		out.CheckedAt = &when
	}
	if v.CalledBackAt != nil {
		when := at(*v.CalledBackAt)
		out.CalledBackAt = &when
	}
	return out
}

type listed struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// filesOf reads the list that the digest is made of: a hash, two spaces and a path in each line.
func filesOf(list string) []listed {
	out := []listed{}
	for line := range strings.Lines(list) {
		sum, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		out = append(out, listed{Path: path, SHA256: sum})
	}
	return out
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) error {
	number, err := numberOf(r.PathValue("number"))
	if err != nil {
		return err
	}
	e, v, err := s.seen(r, number)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, struct {
		view
		FileList []listed `json:"file_list"`
	}{viewOf(e, v), filesOf(v.List)})
}

// kept opens the files of the path's digest, for a caller who may read a version that has them.
func (s *Service) kept(ctx context.Context, digest string) (io.ReadCloser, error) {
	if !digestForm.MatchString(digest) {
		return nil, errs.New("not_found")
	}
	versions, err := s.Store.Of(ctx, digest)
	if err != nil {
		return nil, err
	}
	c := credential.From(ctx)
	if !slices.ContainsFunc(versions, func(v domain.Version) bool { return states.MayRead(c, v) }) {
		return nil, errs.New("not_found")
	}
	if !states.MayInspect(c) && slices.ContainsFunc(versions, func(v domain.Version) bool { return v.State == domain.Blocked }) {
		return nil, errs.New("version_blocked")
	}
	return s.Bundles.Get(ctx, digest)
}

func (s *Service) bundle(w http.ResponseWriter, r *http.Request) error {
	from, err := s.kept(r.Context(), r.PathValue("digest"))
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	send(w, from)
	return nil
}

func (s *Service) file(w http.ResponseWriter, r *http.Request) error {
	from, err := s.kept(r.Context(), r.PathValue("digest"))
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	for files := tar.NewReader(from); ; {
		head, err := files.Next()
		if err == io.EOF {
			return errs.New("not_found")
		}
		if err != nil {
			return err
		}
		if head.Name == r.PathValue("path") {
			w.Header().Set("Content-Length", strconv.FormatInt(head.Size, 10))
			send(w, files)
			return nil
		}
	}
}

// send gives bytes that a publisher wrote. No browser shows or runs them, and no answer that broke off looks whole.
func send(w http.ResponseWriter, from io.Reader) {
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", "attachment")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, from); err != nil {
		panic(http.ErrAbortHandler)
	}
}
