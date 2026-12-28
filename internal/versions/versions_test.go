package versions

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/bundle"
	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/kinds"
)

func known(t *testing.T, err error) *errs.Error {
	t.Helper()
	var e *errs.Error
	require.ErrorAs(t, err, &e)
	return e
}

func TestGate_OneOfAPersonAndAFewInAll(t *testing.T) {
	g := newGate()
	leave, err := g.enter(t.Context(), "a")
	require.NoError(t, err)

	left, cancel := context.WithCancel(t.Context())
	second := make(chan error)
	go func() { _, err := g.enter(left, "a"); second <- err }()
	for _, user := range []string{"b", "c", "d"} {
		_, err := g.enter(t.Context(), user)
		require.NoError(t, err, "one person keeps nobody else out")
	}
	cancel()
	require.ErrorIs(t, <-second, context.Canceled)

	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = g.enter(gone, "e")
	require.ErrorIs(t, err, context.Canceled, "every place is taken")

	next := make(chan error)
	go func() { _, err := g.enter(t.Context(), "a"); next <- err }()
	leave()
	require.NoError(t, <-next)
	require.Len(t, g.people, 4)
	require.Len(t, g.room, atOnce)
}

func TestGate_Busy(t *testing.T) {
	late, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	require.Equal(t, "publish_busy", known(t, busy(late)).Code)
}

func TestSaid(t *testing.T) {
	ask := func(query url.Values) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/?"+query.Encode(), nil)
	}
	label, origin, err := said(ask(url.Values{"label": {"1.2"}}))
	require.NoError(t, err)
	require.Equal(t, "1.2", label)
	require.Equal(t, domain.Upload, origin)

	commit := strings.Repeat("ab", 20)
	_, origin, err = said(ask(url.Values{"origin": {`{"kind":"git","address":"https://git.example/a","commit":"` + commit + `","path":"b"}`}}))
	require.NoError(t, err)
	require.Equal(t, domain.Origin{Kind: "git", Address: "https://git.example/a", Commit: commit, Path: "b"}, origin)

	for _, wrong := range []url.Values{
		{"label": {strings.Repeat("a", 65)}}, {"origin": {""}}, {"origin": {"null"}}, {"origin": {`{"kind":"upload"}`}},
		{"origin": {`{"kind":"shipped","address":"https://git.example/a","commit":"` + commit + `"}`}},
		{"origin": {`{"kind":"git","address":"https://git.example/a","commit":"` + commit + `","compared_by":"me"}`}},
		{"origin": {`{"kind":"git","address":"https://git.example/a","commit":"` + commit + `"} {}`}},
		{"origin": {`{"kind":"git","address":"https://git.example/a","commit":"` + commit + `"}]`}},
	} {
		_, _, err := said(ask(wrong))
		require.Equal(t, "invalid_request", known(t, err).Code, "%v", wrong)
	}
}

func skill(name string) []bundle.File {
	return []bundle.File{{Path: "SKILL.md", Content: []byte("---\nname: " + name + "\ndescription: Fills forms.\n---\nDo it.\n")}}
}

func TestLook(t *testing.T) {
	v, err := look(kinds.Skill{}, skill("forms"), "forms")
	require.NoError(t, err)
	require.Equal(t, "Fills forms.", v.AgentDescription)
	require.Equal(t, 1, v.Files)
	require.Equal(t, int64(len(skill("forms")[0].Content)), v.Bytes)
	require.Contains(t, string(v.Facts), `"files":1`)

	_, err = look(kinds.Skill{}, skill("others"), "forms")
	e := known(t, refused(err))
	require.Equal(t, "bundle_invalid", e.Code)
	require.Equal(t, "name_differs", e.Details["rule"])
}

func TestRefused(t *testing.T) {
	for rule, code := range map[bundle.Rule]string{bundle.TooManyBytes: "bundle_too_large", bundle.TooManyFiles: "bundle_too_large",
		bundle.PathPart: "bundle_invalid", bundle.ArchiveBroken: "bundle_invalid"} {
		e := known(t, refused(&bundle.Refusal{Path: "a", Rule: rule}))
		require.Equal(t, code, e.Code)
		require.Equal(t, map[string]any{"path": "a", "rule": rule}, e.Details)
	}
	require.Equal(t, "invalid_request", known(t, refused(errors.New("the connection broke"))).Code)
	require.ErrorIs(t, refused(context.Canceled), context.Canceled)
}

func TestFilesOf(t *testing.T) {
	list, err := bundle.ListOf([]bundle.File{{Path: "b  c"}, {Path: "a"}})
	require.NoError(t, err)
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	require.Equal(t, []listed{{"a", empty}, {"b  c", empty}}, filesOf(string(list)))
}

type breaking struct{ said bool }

func (b *breaking) Read(p []byte) (int, error) {
	if b.said {
		return 0, errors.New("the store broke off")
	}
	b.said = true
	return copy(p, "half"), nil
}

func TestSend_ABrokenAnswerIsNotWhole(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { send(w, &breaking{}) }))
	defer s.Close()
	res, err := http.Get(s.URL)
	if err == nil {
		_, err = io.ReadAll(res.Body)
		_ = res.Body.Close()
	}
	require.Error(t, err)
}
