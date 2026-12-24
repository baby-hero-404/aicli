// Package profileset is the closed, read-only set of profiles aicli ships, one group per CLI. It
// sits below run and sandbox: a runtime without isolation looks a profile up here itself instead
// of trusting one a caller hands it, so there is no way to add to the set.
package profileset

import (
	"fmt"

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

// List returns every built-in profile by ref, or none when Load fails: an unknown profile is refused
// everywhere. The result is the caller's own copy.
func List() map[string]profile.Profile {
	out, _ := Load()
	return out
}

// Load returns every built-in profile by ref, or an error when two CLIs declare the same one. The result
// is the caller's own copy.
func Load() (map[string]profile.Profile, error) {
	return merge(agyprofile.All(), claudeprofile.All(), codexprofile.All())
}

func merge(groups ...map[string]profile.Profile) (map[string]profile.Profile, error) {
	out := map[string]profile.Profile{}
	for _, g := range groups {
		for ref, p := range g {
			if other, dup := out[ref]; dup {
				return nil, fmt.Errorf("profileset: CLIs %q and %q both declare the profile %q", other.CLI, p.CLI, ref)
			}
			out[ref] = p
		}
	}
	return out, nil
}
