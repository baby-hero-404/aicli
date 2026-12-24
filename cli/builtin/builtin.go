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

// Adapters returns the adapters of the set, in the order in which a host offers them unless it says otherwise.
func Adapters() []cli.Adapter {
	return []cli.Adapter{claude.Adapter{}, codex.Adapter{}, agy.Adapter{}}
}

// New returns the registry of the set.
func New() (*cli.Registry, error) {
	profiles, err := profileset.Load()
	if err != nil {
		return nil, err
	}
	return cli.NewRegistry(sealed.New(), Adapters(), profiles)
}
