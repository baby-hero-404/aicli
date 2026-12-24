package aicli

import (
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
)

// BuiltinProviders returns every CLI that aicli ships, with its job profile and, where one is proven free
// of tools, its text profile. A host may take all of them for Config.Providers, reorder them or leave
// some out. The result is the caller's own copy.
func BuiltinProviders() []Provider {
	var out []Provider
	for _, a := range builtin.Adapters() {
		p := Provider{Name: a.Name()}
		for ref, prof := range profileset.List() {
			switch {
			case prof.CLI != p.Name:
			case prof.Role == profile.RoleAgent:
				p.Agent = ref
			case prof.NoTools: // a text profile without that proof answers no prompt
				p.Text = ref
			}
		}
		out = append(out, p)
	}
	return out
}
