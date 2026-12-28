package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOrigin_Git(t *testing.T) {
	good := Origin{Kind: "git", Address: "https://git.example/team/skills", Commit: strings.Repeat("a1", 20), Path: "skills/pdf"}
	require.True(t, good.ValidGit())
	for name, change := range map[string]func(*Origin){
		"root":          func(o *Origin) { o.Path = "" },
		"longer commit": func(o *Origin) { o.Commit = strings.Repeat("a1", 32) },
		"port":          func(o *Origin) { o.Address = "https://git.example:8443/a" },
	} {
		o := good
		change(&o)
		require.True(t, o.ValidGit(), name)
	}
	for name, change := range map[string]func(*Origin){
		"kind":         func(o *Origin) { o.Kind = "shipped" },
		"plain http":   func(o *Origin) { o.Address = "http://git.example/a" },
		"file":         func(o *Origin) { o.Address = "file:///etc" },
		"no address":   func(o *Origin) { o.Address = "" },
		"no host":      func(o *Origin) { o.Address = "https://:443/a" },
		"password":     func(o *Origin) { o.Address = "https://me:secret@git.example/a" },
		"query":        func(o *Origin) { o.Address = "https://git.example/a?token=secret" },
		"line":         func(o *Origin) { o.Address = "https://git.example/a\nb" },
		"long":         func(o *Origin) { o.Address = "https://git.example/" + strings.Repeat("a", 500) },
		"short commit": func(o *Origin) { o.Commit = "a1b2c3" },
		"branch":       func(o *Origin) { o.Commit = "main" },
		"no commit":    func(o *Origin) { o.Commit = "" },
		"up":           func(o *Origin) { o.Path = "a/../../b" },
		"absolute":     func(o *Origin) { o.Path = "/a" },
	} {
		o := good
		change(&o)
		require.False(t, o.ValidGit(), name)
	}
}

func TestValidLabel(t *testing.T) {
	require.True(t, ValidLabel(""))
	require.True(t, ValidLabel(strings.Repeat("ä", 64)))
	require.False(t, ValidLabel(strings.Repeat("a", 65)))
	require.False(t, ValidLabel("a\nb"))
	require.False(t, ValidLabel("1.0\u202e"))
}
