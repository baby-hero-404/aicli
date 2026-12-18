// Package builtin registers the CLI adapters aicli ships.
package builtin

import (
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/agy"
	"github.com/baby-hero-404/aicli/cli/claude"
	"github.com/baby-hero-404/aicli/cli/codex"
)

// Adapters returns the built-in adapters, for a caller that adds its own to a registry.
func Adapters() []cli.Adapter {
	return []cli.Adapter{agy.Adapter{}, claude.Adapter{}, codex.Adapter{}}
}

// New returns a registry of the built-in adapters and profiles.
func New() (*cli.Registry, error) { return cli.NewRegistry(Adapters(), nil) }
