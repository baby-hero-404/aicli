// Package pintest tells tests which CLI version a built-in profile is pinned to, so that an upgrade of a
// CLI does not touch every test that fakes one.
package pintest

import "github.com/baby-hero-404/aicli/cli/profileset"

// Version returns the version that the profile ref is pinned to, or "" when it has no pin.
func Version(ref string) string {
	p, _ := profileset.Lookup(ref)
	return p.PinnedVersion
}
