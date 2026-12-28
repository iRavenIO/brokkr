//go:build integration

package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/rq"
	"github.com/iRavenIO/odin/pkg/testkit"

	"github.com/iRavenIO/brokkr/bundle"
)

const page = "<script>document.title = 'mine'</script>"

func headOfSkill(name, more string) string {
	return "---\nname: " + name + "\ndescription: Fills forms.\n" + more + "---\nDo it.\n"
}

// packed is a tar of paths and contents, one after the other.
func packed(t *testing.T, all ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for i := 0; i < len(all); i += 2 {
		require.NoError(t, w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: all[i], Mode: 0o644, Size: int64(len(all[i+1]))}))
		_, err := w.Write([]byte(all[i+1]))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return b.Bytes()
}

func zipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var small bytes.Buffer
	w := gzip.NewWriter(&small)
	_, err := w.Write(b)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return small.Bytes()
}

type offer struct {
	Entry            string         `json:"entry"`
	Number           int            `json:"number"`
	Digest           string         `json:"digest"`
	Files            int            `json:"files"`
	Label            string         `json:"label"`
	AgentDescription string         `json:"agent_description"`
	Facts            map[string]any `json:"facts"`
	Origin           map[string]any `json:"origin"`
	State            string         `json:"state"`
	Publisher        string         `json:"publisher"`
	FileList         []struct {
		Path string `json:"path"`
	} `json:"file_list"`
	Error struct {
		Code    string         `json:"code"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func (l *shelf) fetch(p person, method, path, key string, body []byte) (*http.Response, []byte) {
	l.t.Helper()
	req, err := http.NewRequestWithContext(l.t.Context(), method, "http://"+l.run.public+"/brokkr/v1"+path, bytes.NewReader(body))
	require.NoError(l.t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(l.t, err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	require.NoError(l.t, err)
	return res, b
}

func (l *shelf) offer(p person, path, key string, archive []byte) (int, offer) {
	l.t.Helper()
	res, b := l.fetch(p, http.MethodPost, path, key, archive)
	var v offer
	require.NoError(l.t, json.Unmarshal(b, &v), string(b))
	return res.StatusCode, v
}

// objects names what the installation of the test has in the object store. It is removed at the end.
func (l *shelf) objects() []string {
	l.t.Helper()
	found, err := l.stack.Blob(product).List(context.Background(), "bundle/", "")
	require.NoError(l.t, err)
	var out []string
	for _, o := range found {
		out = append(out, o.Key)
	}
	return out
}

func (l *shelf) rows() int {
	l.t.Helper()
	var n int
	require.NoError(l.t, l.db.QueryOne(context.Background(), rq.Strong, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_version"}, &n))
	return n
}

func openVersions(t *testing.T, groups ...string) (*shelf, chan queue.Message) {
	t.Helper()
	l := openShelf(t, groups...)
	removeBlocks(t, l.setup)
	t.Cleanup(func() {
		for _, key := range l.objects() {
			require.NoError(t, l.stack.Blob(product).Delete(context.Background(), key))
		}
	})
	told := make(chan queue.Message, 100)
	require.NoError(t, l.queue.Follow(t.Context(), "odin.brokkr.version.*", func(m queue.Message) { told <- m }))
	return l, told
}

func TestVersions_PublishedAndGivenBack(t *testing.T) {
	in := ids.New("grp")
	l, told := openVersions(t, in)
	developer, other, admin := l.person("developer", nil), l.person("developer", nil), l.person("admin", nil)
	l.done(developer, http.MethodPost, "/entries", body("forms", "skill", "[]"), 201)
	const versions = "/entries/forms/versions"

	folder := packed(t, "SKILL.md", headOfSkill("forms", ""), "x.html", page, "notes/ü 1.md", "how the team works")
	from := `{"kind":"git","address":"https://git.example/team/skills","commit":"` + strings.Repeat("ab", 20) + `","path":"forms"}`
	path := versions + "?" + url.Values{"label": {"first"}, "origin": {from}}.Encode()
	status, v := l.offer(developer, path, "key-1", folder)
	require.Equal(t, 201, status, v.Error)
	require.Equal(t, "forms", v.Entry)
	require.Equal(t, 1, v.Number)
	require.Equal(t, 3, v.Files)
	require.Equal(t, "first", v.Label)
	require.Equal(t, "Fills forms.", v.AgentDescription)
	require.Equal(t, "offered", v.State)
	require.Equal(t, developer.id, v.Publisher)
	require.InDelta(t, 3, v.Facts["files"], 0)
	var origin map[string]any
	require.NoError(t, json.Unmarshal([]byte(from), &origin))
	require.Equal(t, origin, v.Origin)

	select {
	case m := <-told:
		require.Equal(t, "brokkr.version.offered", m.Type)
		var data map[string]any
		require.NoError(t, json.Unmarshal(m.Data, &data))
		require.Len(t, data, 4)
		require.Equal(t, "forms", data["name"])
		require.InDelta(t, 1, data["number"], 0)
		require.Equal(t, v.Digest, data["digest"])
	case <-time.After(time.Minute):
		require.Fail(t, "no event in a minute")
	}

	// The same files again, also packed in another way or by somebody else, are the same version.
	status, again := l.offer(developer, path, "key-1", folder)
	require.Equal(t, 201, status, "the answer that was kept")
	require.Equal(t, v, again)
	small := zipped(t, packed(t, "x.html", page, "notes/ü 1.md", "how the team works", "SKILL.md", headOfSkill("forms", "")))
	for _, p := range []person{developer, other} {
		status, again = l.offer(p, versions+"?label=second", "", small)
		require.Equal(t, 200, status)
		require.Equal(t, v, again)
	}
	require.Equal(t, 1, l.rows())
	objects := l.objects()
	require.Equal(t, []string{"bundle/" + strings.TrimPrefix(v.Digest, "sha256:")}, objects)

	// The copy in the store says nothing.
	raw, err := l.stack.Blob(product).Get(t.Context(), objects[0])
	require.NoError(t, err)
	sealed, err := io.ReadAll(raw)
	require.NoError(t, err)
	require.NoError(t, raw.Close())
	for _, word := range []string{"SKILL.md", "Fills forms", "how the team works", "script"} {
		require.NotContains(t, string(sealed), word)
	}

	one, files := versions+"/1", "/bundles/"+v.Digest
	for _, p := range []person{developer, admin} {
		res, b := l.fetch(p, http.MethodGet, one, "", nil)
		require.Equal(t, 200, res.StatusCode)
		var whole offer
		require.NoError(t, json.Unmarshal(b, &whole))
		require.Len(t, whole.FileList, 3)
		require.Equal(t, "SKILL.md", whole.FileList[0].Path)

		res, b = l.fetch(p, http.MethodGet, files, "", nil)
		require.Equal(t, 200, res.StatusCode)
		attached(t, res)
		back, _, err := bundle.Read(bytes.NewReader(b), bundle.Bounds{Files: 3, Bytes: 10_000})
		require.NoError(t, err)
		place := filepath.Join(t.TempDir(), "forms")
		require.NoError(t, bundle.Write(back, place))
		require.NoError(t, bundle.Check(place, v.Digest))

		res, b = l.fetch(p, http.MethodGet, files+"/files/x.html", "", nil)
		require.Equal(t, 200, res.StatusCode)
		require.Equal(t, page, string(b))
		attached(t, res)
		res, b = l.fetch(p, http.MethodGet, files+"/files/notes/"+url.PathEscape("ü 1.md"), "", nil)
		require.Equal(t, 200, res.StatusCode)
		require.Equal(t, "how the team works", string(b))
		res, _ = l.fetch(p, http.MethodGet, files+"/files/not-there", "", nil)
		require.Equal(t, 404, res.StatusCode)
	}

	// Bytes that do not get smaller, more than the usual bound of a body, with a key and without.
	l.done(developer, http.MethodPost, "/entries", body("large", "skill", "[]"), 201)
	noise := make([]byte, 2<<20)
	_, err = rand.NewChaCha8([32]byte{}).Read(noise)
	require.NoError(t, err)
	big := packed(t, "SKILL.md", headOfSkill("large", ""), "noise", string(noise))
	status, first := l.offer(developer, "/entries/large/versions", "key-2", big)
	require.Equal(t, 201, status, first.Error)
	status, again = l.offer(developer, "/entries/large/versions", "", big)
	require.Equal(t, 200, status, again.Error)
	require.Equal(t, first, again)
	_, b := l.fetch(developer, http.MethodGet, "/bundles/"+first.Digest+"/files/noise", "", nil)
	require.True(t, bytes.Equal(noise, b))

	reader, nobody := l.person("reader", nil), l.person("", nil)
	guest := l.person("", map[string]any{"groups": []string{in}, "attrs": map[string]string{"brokkr_publish": "true"}})
	for _, p := range []person{other, reader, nobody, guest} {
		for _, path := range []string{one, files, files + "/files/x.html"} {
			res, _ := l.fetch(p, http.MethodGet, path, "", nil)
			require.Equal(t, 404, res.StatusCode, path)
		}
	}
	for _, path := range []string{versions + "/2", versions + "/01", versions + "/x", "/entries/none/versions/1", "/bundles/sha256:" + strings.Repeat("0", 64),
		"/bundles/" + strings.TrimPrefix(v.Digest, "sha256:")} {
		res, _ := l.fetch(admin, http.MethodGet, path, "", nil)
		require.Equal(t, 404, res.StatusCode, path)
	}
	testkit.AssertNoSecrets(t, []byte(l.run.stop()), append(l.secrets(t), developer.token, page, "how the team works", "Fills forms")...)
}

func attached(t *testing.T, res *http.Response) {
	t.Helper()
	require.Equal(t, "attachment", res.Header.Get("Content-Disposition"))
	require.Equal(t, "nosniff", res.Header.Get("X-Content-Type-Options"))
	require.Equal(t, "application/octet-stream", res.Header.Get("Content-Type"))
}

func TestVersions_RefusedLeavesNothing(t *testing.T) {
	in := ids.New("grp")
	l, told := openVersions(t, in)
	developer, reader := l.person("developer", nil), l.person("reader", nil)
	groups := []string{in}
	guest := l.person("", map[string]any{"groups": groups, "attrs": map[string]string{"brokkr_publish": "true"}})
	l.done(developer, http.MethodPost, "/entries", body("forms", "skill", "[]"), 201)
	l.done(developer, http.MethodPost, "/entries", body("tools", "plugin", "[]"), 201)
	l.done(guest, http.MethodPost, "/entries", body("own", "skill", `["`+in+`"]`), 201)
	good := packed(t, "SKILL.md", headOfSkill("forms", ""))
	many := []string{"SKILL.md", headOfSkill("forms", "")}
	for i := range 512 {
		many = append(many, "f"+strconv.Itoa(i), "x")
	}
	large := zipped(t, packed(t, "SKILL.md", headOfSkill("forms", ""), "large", strings.Repeat("x", 16<<20)))

	key := person{token: l.issuer.KeyWith(t, map[string]any{"user": developer.id}, "brokkr.read", "brokkr.publish", "brokkr.offer", "brokkr.check")}
	for name, c := range map[string]struct {
		by         person
		path       string
		archive    []byte
		status     int
		code, rule string
	}{
		"up":              {developer, "/entries/forms/versions", packed(t, "SKILL.md", headOfSkill("forms", ""), "../../etc/x", "x"), 422, "bundle_invalid", "path_part"},
		"no archive":      {developer, "/entries/forms/versions", []byte("hello"), 422, "bundle_invalid", "archive_broken"},
		"no files":        {developer, "/entries/forms/versions", packed(t), 422, "bundle_invalid", "empty"},
		"unknown field":   {developer, "/entries/forms/versions", packed(t, "SKILL.md", headOfSkill("forms", "surprise: 1\n")), 422, "bundle_invalid", "field_unknown"},
		"other name":      {developer, "/entries/forms/versions", packed(t, "SKILL.md", headOfSkill("other", "")), 422, "bundle_invalid", "name_differs"},
		"many files":      {developer, "/entries/forms/versions", packed(t, many...), 413, "bundle_too_large", "too_many_files"},
		"large":           {developer, "/entries/forms/versions", large, 413, "bundle_too_large", "too_many_bytes"},
		"plugin":          {developer, "/entries/tools/versions", good, 422, "kind_unknown", ""},
		"label":           {developer, "/entries/forms/versions?label=a%0Ab", good, 400, "invalid_request", ""},
		"origin":          {developer, "/entries/forms/versions?origin=%7B%7D", good, 400, "invalid_request", ""},
		"no entry":        {developer, "/entries/none/versions", good, 404, "not_found", ""},
		"reader":          {reader, "/entries/forms/versions", good, 403, "forbidden", ""},
		"key":             {key, "/entries/forms/versions", good, 403, "forbidden", ""},
		"guest elsewhere": {guest, "/entries/forms/versions", good, 404, "not_found", ""},
		"false":           {l.person("", map[string]any{"groups": groups, "attrs": map[string]string{"brokkr_publish": "false"}}), "/entries/forms/versions", good, 403, "forbidden", ""},
		"1":               {l.person("", map[string]any{"groups": groups, "attrs": map[string]string{"brokkr_publish": "1"}}), "/entries/none/versions", good, 403, "forbidden", ""},
		"no attributes":   {l.person("", map[string]any{"groups": groups}), "/entries/forms/versions", good, 403, "attributes_missing", ""},
	} {
		for _, once := range []string{"", ids.New("idk")} {
			status, v := l.offer(c.by, c.path, once, c.archive)
			require.Equal(t, c.status, status, name)
			require.Equal(t, c.code, v.Error.Code, name)
			if c.rule != "" {
				require.Equal(t, c.rule, v.Error.Details["rule"], name)
			}
		}
	}
	require.Zero(t, l.rows())
	require.Empty(t, l.objects())
	require.Empty(t, told)

	status, v := l.offer(guest, "/entries/own/versions", "", packed(t, "SKILL.md", headOfSkill("own", "")))
	require.Equal(t, 201, status, v.Error)

	// Two people at once get two numbers.
	type result struct {
		status, number int
	}
	got := make(chan result, 2)
	for i, p := range []person{l.person("developer", nil), l.person("admin", nil)} {
		archive := packed(t, "SKILL.md", headOfSkill("forms", ""), "who", strconv.Itoa(i))
		go func() {
			req, _ := http.NewRequest(http.MethodPost, "http://"+l.run.public+"/brokkr/v1/entries/forms/versions", bytes.NewReader(archive))
			req.Header.Set("Authorization", "Bearer "+p.token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				got <- result{}
				return
			}
			defer func() { _ = res.Body.Close() }()
			var v offer
			_ = json.NewDecoder(res.Body).Decode(&v)
			got <- result{res.StatusCode, v.Number}
		}()
	}
	require.ElementsMatch(t, []result{{201, 1}, {201, 2}}, []result{<-got, <-got})

	// Refused tries count too. The hour can turn once in between, so there are more tries than two hours take.
	eager, last := l.person("developer", nil), 0
	for range 61 {
		if last, _ = l.offer(eager, "/entries/forms/versions", "", nil); last == 429 {
			break
		}
	}
	require.Equal(t, 429, last)
}
