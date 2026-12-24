package routing

import (
	"slices"

	"github.com/baby-hero-404/aicli/model"
)

// ProviderPermission is what a host lets a caller do with one provider.
type ProviderPermission struct {
	// Name is the CLI's name.
	Name string
	// Models are the raw IDs that may run; nil means every reviewed model that is not hidden, and every
	// one that runs only when named.
	Models []string
	// Hidden are raw IDs of hidden models that a raw selection may name.
	Hidden []string
	// Aliases are the names that may be passed to a CLI version which takes only aliases. A permitted
	// alias accepts whatever model it points to, so a permitted model does not imply it.
	Aliases []string
	// RawEfforts are the CLI's own effort levels that a raw selection may name, by raw model ID.
	RawEfforts map[string][]string
}

// Permissions is what a host lets a caller do. Settings and selections choose within it.
type Permissions struct {
	// Providers in the host's order.
	Providers []ProviderPermission
	// Forbidden fallbacks stay off whatever a call or a setting says.
	ForbidProviderFallback, ForbidModelFallback, ForbidEffortFallback, ForbidTierFallback bool
	// Preferences are the fields a caller may save for themselves; nil means DefaultPreferences.
	Preferences []Field
	// EditPolicy lets the caller change the administrator's settings.
	EditPolicy bool
}

// DefaultPreferences are the fields a caller may save when the host does not say.
func DefaultPreferences() []Field {
	return []Field{FieldProvider, FieldModel, FieldTier, FieldEffort}
}

// Provider returns the permission of an enabled provider.
func (p Permissions) Provider(name string) (ProviderPermission, bool) {
	i := slices.IndexFunc(p.Providers, func(x ProviderPermission) bool { return x.Name == name })
	if i < 0 {
		return ProviderPermission{}, false
	}
	return p.Providers[i], true
}

// CheckPreferences refuses a patch of the caller's own settings that touches a field the host does
// not let callers save.
func (p Permissions) CheckPreferences(patch Patch) error {
	allowed := p.Preferences
	if allowed == nil {
		allowed = DefaultPreferences()
	}
	if !all(patch.Fields(), func(f Field) bool { return slices.Contains(allowed, f) }) {
		return Fail(KindForbidden, "this setting cannot be saved as a preference")
	}
	return nil
}

// Validate checks the host's own configuration.
func (p Permissions) Validate() error {
	names := make([]string, len(p.Providers))
	for i, x := range p.Providers {
		names[i] = x.Name
		for _, ids := range [][]string{x.Models, x.Hidden, x.Aliases} {
			if hasRepeat(ids) || !all(ids, model.ValidID) {
				return Fail(KindInvalidRequest, "a permitted model is malformed or repeated")
			}
		}
	}
	if len(names) == 0 || slices.Contains(names, "") || hasRepeat(names) {
		return Fail(KindInvalidRequest, "providers are missing, unnamed or repeated")
	}
	return nil
}

func (p ProviderPermission) allows(m Model) bool {
	if m.Hidden {
		return slices.Contains(p.Hidden, m.ID)
	}
	return p.Models == nil || slices.Contains(p.Models, m.ID)
}

// Permits reports whether c may still run: permissions can be revoked after a plan was made.
func (p Permissions) Permits(c Candidate) bool {
	perm, ok := p.Provider(c.Provider)
	if !ok || (c.Relaxed.Provider && p.ForbidProviderFallback) || (c.Relaxed.Model && p.ForbidModelFallback) ||
		(c.Relaxed.Effort && p.ForbidEffortFallback) || (c.Relaxed.Tier && p.ForbidTierFallback) {
		return false
	}
	if !perm.allows(Model{ID: c.Model, Hidden: c.Hidden}) {
		return false
	}
	if c.Alias != "" && !slices.Contains(perm.Aliases, c.Alias) {
		return false
	}
	return c.Effort != "" || c.CLIEffort == "" || slices.Contains(perm.RawEfforts[c.Model], c.CLIEffort)
}

// Saved returns the part of a caller's stored preferences that the host lets callers save now.
func (p Permissions) Saved(s Settings) Settings {
	allowed := p.Preferences
	if allowed == nil {
		allowed = DefaultPreferences()
	}
	var out Settings
	for _, f := range fieldOps {
		if f.set(&s) && slices.Contains(allowed, f.name) {
			f.copy(&out, &s)
		}
	}
	return out.Clone()
}
