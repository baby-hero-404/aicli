package cli

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/baby-hero-404/aicli/internal/sealed"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Registry maps profile refs to their profile and adapter. cli/builtin builds the only one a
// caller can get; it is immutable and safe for concurrent use.
type Registry struct {
	adapters map[string]Adapter
	profiles map[string]profile.Profile
}

// NewRegistry validates and returns a registry. The set of CLIs is closed: key can only be made
// inside this module, so a caller cannot register an adapter or a profile of its own. It fails on
// an invalid key, a duplicate adapter name, a profile whose CLI names no adapter, one without a role or
// free of tools in another role than RoleText, an image profile that does not say which tools it has or
// where its pictures are, and a profile that asks for a capability its adapter does not have.
func NewRegistry(key sealed.Key, adapters []Adapter, profiles map[string]profile.Profile) (*Registry, error) {
	if !key.Valid() {
		return nil, fmt.Errorf("cli: the set of CLIs is closed; use cli/builtin")
	}
	r := &Registry{adapters: make(map[string]Adapter, len(adapters)), profiles: make(map[string]profile.Profile, len(profiles))}
	for _, a := range adapters {
		if a == nil || a.Name() == "" {
			return nil, fmt.Errorf("cli: adapter with an empty name")
		}
		if _, dup := r.adapters[a.Name()]; dup {
			return nil, fmt.Errorf("cli: duplicate adapter %q", a.Name())
		}
		r.adapters[a.Name()] = a
	}
	for ref, p := range profiles {
		a, ok := r.adapters[p.CLI]
		if !ok {
			return nil, fmt.Errorf("cli: profile %q names adapter %q, which is not registered", ref, p.CLI)
		}
		if p.Role != profile.RoleText && (p.Role != profile.RoleAgent && p.Role != profile.RoleImage || p.NoTools) {
			return nil, fmt.Errorf("cli: profile %q (NoTools %v) cannot have the role %q", ref, p.NoTools, p.Role)
		}
		if image := p.Role == profile.RoleImage; image != (len(p.OnlyTools) > 0) || image != (p.ImageDir != "") {
			return nil, fmt.Errorf("cli: profile %q: the role %q goes with OnlyTools and ImageDir, and no other role does", ref, profile.RoleImage)
		}
		if missing := missingCapability(p, a); missing != "" {
			return nil, fmt.Errorf("cli: profile %q needs %s, which adapter %q does not have", ref, missing, p.CLI)
		}
		r.profiles[ref] = p.Clone()
	}
	return r, nil
}

// missingCapability names a capability p declares and a lacks, or "".
func missingCapability(p profile.Profile, a Adapter) string {
	if len(p.StreamArgs) > 0 {
		if _, ok := a.(Streamer); !ok {
			return "streaming"
		}
		if _, ok := a.(OutputDecoder); !ok {
			return "a decoder for its stream"
		}
	}
	if len(p.SessionArgs) > 0 {
		if _, ok := a.(WarmStarter); !ok {
			return "warm start"
		}
	}
	if p.OutputSchemaFlag != "" {
		if _, ok := a.(SchemaDeliverer); !ok {
			return "schema delivery"
		}
	}
	return ""
}

// Lookup returns the profile for ref, as the caller's own copy, and its adapter.
func (r *Registry) Lookup(ref string) (profile.Profile, Adapter, bool) {
	p, ok := r.profiles[ref]
	if !ok {
		return profile.Profile{}, nil, false
	}
	return p.Clone(), r.adapters[p.CLI], true
}

// Capabilities returns the per-run choices of the profile ref's CLI; false for an unknown ref.
// The result is a copy.
func (r *Registry) Capabilities(ref string) (Capabilities, bool) {
	_, a, ok := r.Lookup(ref)
	if !ok {
		return Capabilities{}, false
	}
	return CapabilitiesOf(a), true
}

// Refs returns every known profile ref, sorted.
func (r *Registry) Refs() []string {
	return slices.Sorted(maps.Keys(r.profiles))
}

// Tools returns the toolchain specs of every adapter that can be installed that way, by name.
func (r *Registry) Tools() []toolchain.ToolSpec {
	var out []toolchain.ToolSpec
	for _, a := range r.adapters {
		if i, ok := a.(Installer); ok {
			out = append(out, i.Tool())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ResumeInvocation returns args that continue sessionID for the profile ref. It rejects
// profiles that must stay stateless (any but RoleAgent), unknown refs and unsupported CLIs with
// ErrResumeUnsupported, and an unusable ID or argument list with ErrInvalidArgs.
func (r *Registry) ResumeInvocation(ref, sessionID string, args []string) ([]string, error) {
	p, a, ok := r.Lookup(ref)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrResumeUnsupported, ref)
	}
	if p.Role != profile.RoleAgent {
		return nil, fmt.Errorf("%w: %q is a stateless profile", ErrResumeUnsupported, ref)
	}
	if sessionID == "" || sessionID[0] == '-' {
		return nil, fmt.Errorf("%w: session ID %q", ErrInvalidArgs, sessionID)
	}
	rs, ok := a.(Resumer)
	if !ok {
		return nil, fmt.Errorf("%w: profile %q", ErrResumeUnsupported, ref)
	}
	return rs.ResumeInvocation(args, sessionID)
}

// DetectQuotaExceeded reports a quota signature for ref and the cooldown the CLI stated, if any.
// A ref without an adapter that classifies quota uses the generic signatures.
func (r *Registry) DetectQuotaExceeded(ref, combined string, exitCode int) (bool, time.Duration) {
	if _, a, ok := r.Lookup(ref); ok {
		if q, ok := a.(QuotaClassifier); ok {
			return q.DetectQuota(combined, exitCode)
		}
	}
	return rules.GenericQuotaExceeded(combined), 0
}

// QuotaScope says what the limit that DetectQuotaExceeded found covers, if the CLI said it.
func (r *Registry) QuotaScope(ref, combined string) QuotaScope {
	if _, a, ok := r.Lookup(ref); ok {
		if q, ok := a.(QuotaScoper); ok {
			return q.QuotaScope(combined)
		}
	}
	return QuotaScopeUnknown
}

// DetectAuthInvalid classifies the tail of combined: a vendor signature from the adapter is
// confirmed, only a generic match is suspected.
func (r *Registry) DetectAuthInvalid(ref, combined string) rules.AuthInvalidConfidence {
	window := rules.TailWindow(combined, rules.AuthInvalidTailWindowBytes)
	if _, a, ok := r.Lookup(ref); ok {
		if c, ok := a.(AuthClassifier); ok && c.DetectAuthInvalid(window) {
			return rules.AuthInvalidConfirmed
		}
	}
	if rules.GenericAuthInvalid(window) {
		return rules.AuthInvalidSuspected
	}
	return rules.AuthInvalidNone
}
