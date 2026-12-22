// Package profileset is the closed, read-only set of profiles aicli ships, one group per CLI. It
// sits below run and sandbox: a runtime without isolation looks a profile up here itself instead
// of trusting one a caller hands it, so there is no way to add to the set.
package profileset

import (
	"maps"

	"github.com/baby-hero-404/aicli/cli/agy/agyprofile"
	"github.com/baby-hero-404/aicli/cli/claude/claudeprofile"
	"github.com/baby-hero-404/aicli/cli/codex/codexprofile"
	"github.com/baby-hero-404/aicli/profile"
)

// Lookup returns the built-in profile registered under ref and true, or a zero value and false if
// ref is unknown. The result is the caller's own copy.
func Lookup(ref string) (profile.Profile, bool) {
	p, ok := List()[ref]
	return p, ok
}

// List returns every built-in profile by ref. The result is the caller's own copy.
func List() map[string]profile.Profile {
	out := agyprofile.All()
	maps.Copy(out, claudeprofile.All())
	maps.Copy(out, codexprofile.All())
	return out
}
