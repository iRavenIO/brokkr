package app

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/testkit"
	"github.com/iRavenIO/odin/pkg/version"
)

func TestHeimdall_ToldWhenTooOld(t *testing.T) {
	var out bytes.Buffer
	logx.Setup(&out, library, false)
	t.Cleanup(func() { logx.Setup(io.Discard, library, false) })
	now := testkit.Clock(time.UnixMilli(1_800_000_000_000))
	c := testkit.Cache(now)
	h := &heimdall{cache: c}
	set := func(field, release string, age time.Duration) {
		t.Helper()
		b, err := json.Marshal(version.Entry{Release: release, Ready: true, At: now.Now().Add(-age).UnixMilli()})
		require.NoError(t, err)
		require.NoError(t, c.HSet(t.Context(), version.ServicesKey(), field, string(b)))
	}
	// looks looks twice and gives what was logged, so that every line is seen to come once.
	looks := func(want ...string) {
		t.Helper()
		out.Reset()
		h.look(t.Context())
		h.look(t.Context())
		require.Equal(t, len(want), strings.Count(out.String(), "\n"), out.String())
		for _, w := range want {
			require.Contains(t, out.String(), w)
		}
	}
	const one, two = "heimdall:identity:cpy_1", "heimdall:identity:cpy_2"

	c.SetDown(true)
	looks()
	c.SetDown(false)
	set("odin:control:cpy_3", "0.1.0", 0)
	set(one, "0.6.0", version.EntryLife)
	looks(`"heimdall.release_unknown","service":"library","version":"0.7.0 needed"`)
	// A development build beside a new release, seen by a program that told nothing yet.
	h = &heimdall{cache: c}
	set(one, "0.0.0", 0)
	set(two, "0.7.0", 0)
	require.NoError(t, c.HSet(t.Context(), version.ServicesKey(), "heimdall:identity:cpy_4", "no entry"))
	looks(`"heimdall.release_unknown","service":"library","version":"0.7.0 needed"`)

	set(one, "0.6.1", 0)
	looks(`"heimdall.too_old","service":"library","version":"0.6.1 found, 0.7.0 needed"`)
	c.SetDown(true)
	looks()
	c.SetDown(false)
	set(two, "0.6.0", 0)
	looks("0.6.0 found, 0.7.0 needed")
	set(two, "0.7.0", 0)
	looks("0.6.1 found, 0.7.0 needed")
	set(two, "0.0.0", 0)
	looks()

	// Nobody is seen for a while, and then the same release again.
	set(one, "0.6.1", version.EntryLife)
	set(two, "0.6.1", version.EntryLife)
	looks()
	set(one, "0.6.1", 0)
	looks()

	for _, release := range []string{"0.7.0", "0.8.2", "1.0.0"} {
		set(one, release, 0)
		set(two, release, 0)
		looks()
	}
	set(one, "0.6.1", 0)
	looks("0.6.1 found, 0.7.0 needed")
}
