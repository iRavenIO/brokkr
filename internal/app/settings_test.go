package app

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/settings"
)

func TestSettings_LimitsAndWriters(t *testing.T) {
	all := Settings().Defs()
	// Declare judges a default by the rule for a value.
	declare := func(d settings.Def, value any) func() {
		d.Default = value
		return func() { settings.Declare(product, []settings.Def{d}) }
	}
	numbers := map[string][3]int{
		"brokkr.index.hours":      {1, 720, 72},
		"brokkr.bundle.max_mib":   {1, 64, 16},
		"brokkr.bundle.max_files": {1, 2048, 512},
		"brokkr.publish.per_hour": {1, 1000, 30},
	}
	for name, n := range numbers {
		d, ok := all[name]
		require.True(t, ok, name)
		require.Equal(t, n[2], d.Default, name)
		require.Equal(t, "admin", d.WriteRole, name)
		require.NotPanics(t, declare(d, n[0]), name)
		require.NotPanics(t, declare(d, n[1]), name)
		for _, wrong := range []any{n[0] - 1, n[1] + 1, "1"} {
			require.Panics(t, declare(d, wrong), "%s %v", name, wrong)
		}
	}
	for _, name := range ownerOnly {
		require.Equal(t, false, all[name].Default, name)
		require.Equal(t, "owner", all[name].WriteRole, name)
		require.Panics(t, declare(all[name], 1), name)
	}
	own := 0
	for name := range all {
		if strings.HasPrefix(name, "brokkr.") {
			own++
		}
	}
	require.Equal(t, len(numbers)+len(ownerOnly), own)
}

var ownerOnly = []string{"brokkr.install.unchecked", "brokkr.check.self"}
