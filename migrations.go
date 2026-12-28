// Package brokkr holds the migrations of the product.
package brokkr

import "embed"

// Migrations is here because an embedded folder must lie below the file that embeds it.
//
//go:embed migrations
var Migrations embed.FS
