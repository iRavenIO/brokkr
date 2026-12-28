package app

import "github.com/iRavenIO/odin/pkg/settings"

// These two weaken the rule that a second person checks.
const (
	installUnchecked = "brokkr.install.unchecked"
	checkSelf        = "brokkr.check.self"
)

// Settings declares the settings of Brokkr.
func Settings() *settings.Set {
	number := func(name string, def int, low, high float64) settings.Def {
		return settings.Def{Name: name, Type: "number", Default: def, Min: &low, Max: &high, WriteRole: "admin"}
	}
	return settings.Declare(product, []settings.Def{
		// Only the owner writes them.
		{Name: installUnchecked, Type: "bool", Default: false, WriteRole: "owner"},
		{Name: checkSelf, Type: "bool", Default: false, WriteRole: "owner"},
		number("brokkr.index.hours", 72, 1, 720),
		number("brokkr.bundle.max_mib", 16, 1, 64),
		number("brokkr.bundle.max_files", 512, 1, 2048),
		number("brokkr.publish.per_hour", 30, 1, 1000),
	}).
		Needs("object_store")
}
