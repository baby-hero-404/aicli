// Package builtin assembles the closed set of CLIs aicli ships: their adapters and profiles.
package builtin

import (
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/agy"
	"github.com/baby-hero-404/aicli/cli/claude"
	"github.com/baby-hero-404/aicli/cli/codex"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/sealed"
)

// Adapters returns the adapters of the set.
func Adapters() []cli.Adapter {
	return []cli.Adapter{agy.Adapter{}, claude.Adapter{}, codex.Adapter{}}
}

// New returns the registry of the set.
func New() (*cli.Registry, error) {
	return cli.NewRegistry(sealed.New(), Adapters(), profileset.List())
}
