// Package bundle reads, names, writes and checks the files of one version of a skill.
//
// The name of a bundle is the digest of its files. No other name is resolved, and nothing in a bundle is run.
package bundle

//go:generate go run unicode_gen.go
