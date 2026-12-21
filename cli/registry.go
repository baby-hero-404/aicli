package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Registry maps profile refs to their profile and adapter. Build one with NewRegistry; it is
// immutable and safe for concurrent use.
type Registry struct {
	adapters map[string]Adapter
	extra    map[string]profile.Profile
}

// NewRegistry validates and returns a registry of the given adapters, the built-in profiles
// (package profile) and extra caller-supplied profiles. It fails on duplicate adapter names, an
// extra ref that is also built in, a profile whose CLI names no adapter, a profile with
// SessionArgs whose adapter cannot encode a turn, and a profile with OutputSchemaFlag whose
// adapter cannot pass a schema.
func NewRegistry(adapters []Adapter, extra map[string]profile.Profile) (*Registry, error) {
	r := &Registry{adapters: make(map[string]Adapter, len(adapters)), extra: make(map[string]profile.Profile, len(extra))}
	for _, a := range adapters {
		if a == nil || a.Name() == "" {
			return nil, fmt.Errorf("cli: adapter with an empty name")
		}
		if _, dup := r.adapters[a.Name()]; dup {
			return nil, fmt.Errorf("cli: duplicate adapter %q", a.Name())
		}
		r.adapters[a.Name()] = a
	}
	builtin := profile.List()
	for ref, p := range extra {
		if _, ok := builtin[ref]; ok {
			return nil, fmt.Errorf("cli: extra profile %q collides with a built-in profile", ref)
		}
		r.extra[ref] = p
	}
	check := func(ref string, p profile.Profile) error {
		a, ok := r.adapters[p.CLI]
		if !ok {
			return fmt.Errorf("cli: profile %q names adapter %q, which is not registered", ref, p.CLI)
		}
		if len(p.SessionArgs) > 0 {
			if _, err := a.EncodeTurn("x"); err != nil {
				return fmt.Errorf("cli: profile %q has SessionArgs but adapter %q cannot encode a turn: %w", ref, p.CLI, err)
			}
		}
		if p.OutputSchemaFlag != "" {
			if _, err := a.WithOutputSchema(p, nil, "{}"); err != nil {
				return fmt.Errorf("cli: profile %q has an OutputSchemaFlag but adapter %q cannot pass a schema: %w", ref, p.CLI, err)
			}
		}
		return nil
	}
	for ref, p := range builtin {
		if err := check(ref, p); err != nil {
			return nil, err
		}
	}
	for ref, p := range r.extra {
		if err := check(ref, p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Lookup returns the profile for ref (built-in refs first, then extra ones) and its adapter.
func (r *Registry) Lookup(ref string) (profile.Profile, Adapter, bool) {
	p, ok := profile.Lookup(ref)
	if !ok {
		if p, ok = r.extra[ref]; !ok {
			return profile.Profile{}, nil, false
		}
		p = cloneProfile(p)
	}
	a, ok := r.adapters[p.CLI]
	if !ok {
		return profile.Profile{}, nil, false
	}
	return p, a, true
}

func cloneProfile(p profile.Profile) profile.Profile {
	// profile.Lookup clones built-ins; do the same for caller-supplied data.
	p.Args = slices.Clone(p.Args)
	p.StreamArgs = slices.Clone(p.StreamArgs)
	p.SessionArgs = slices.Clone(p.SessionArgs)
	p.StateDirs = slices.Clone(p.StateDirs)
	p.CredentialFiles = slices.Clone(p.CredentialFiles)
	return p
}

// Capabilities returns the per-run choices of the profile ref's CLI; false for an unknown ref.
// The result is a copy.
func (r *Registry) Capabilities(ref string) (Capabilities, bool) {
	_, a, ok := r.Lookup(ref)
	if !ok {
		return Capabilities{}, false
	}
	c := a.Capabilities()
	c.Efforts = slices.Clone(c.Efforts)
	return c, true
}

// Refs returns every known profile ref, sorted.
func (r *Registry) Refs() []string {
	refs := make([]string, 0, len(r.extra)+8)
	for ref := range profile.List() {
		refs = append(refs, ref)
	}
	for ref := range r.extra {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs
}

// Tools returns the toolchain specs of every adapter that can be installed that way, by name.
func (r *Registry) Tools() []toolchain.ToolSpec {
	var out []toolchain.ToolSpec
	for _, a := range r.adapters {
		if t, ok := a.Tool(); ok {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ResumeInvocation returns args that continue sessionID for the profile ref. It rejects
// profiles that must stay stateless (NoTools), unknown refs and unsupported CLIs with
// ErrResumeUnsupported, and an unusable ID or argument list with ErrInvalidArgs.
func (r *Registry) ResumeInvocation(ref, sessionID string, args []string) ([]string, error) {
	p, a, ok := r.Lookup(ref)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrResumeUnsupported, ref)
	}
	if p.NoTools || strings.HasSuffix(ref, "_notools") {
		return nil, fmt.Errorf("%w: %q is a stateless profile", ErrResumeUnsupported, ref)
	}
	if sessionID == "" || sessionID[0] == '-' {
		return nil, fmt.Errorf("%w: session ID %q", ErrInvalidArgs, sessionID)
	}
	return a.ResumeInvocation(args, sessionID)
}

// DetectQuotaExceeded reports a quota signature for ref and the cooldown the CLI stated, if any.
// A ref without an adapter uses the generic signatures.
func (r *Registry) DetectQuotaExceeded(ref, combined string, exitCode int) (bool, time.Duration) {
	if _, a, ok := r.Lookup(ref); ok {
		return a.DetectQuota(combined, exitCode)
	}
	return rules.GenericQuotaExceeded(combined), 0
}

// DetectAuthInvalid classifies the tail of combined: a vendor signature from the adapter is
// confirmed, only a generic match is suspected.
func (r *Registry) DetectAuthInvalid(ref, combined string) rules.AuthInvalidConfidence {
	window := rules.TailWindow(combined, rules.AuthInvalidTailWindowBytes)
	if _, a, ok := r.Lookup(ref); ok && a.DetectAuthInvalid(window) {
		return rules.AuthInvalidConfirmed
	}
	if rules.GenericAuthInvalid(window) {
		return rules.AuthInvalidSuspected
	}
	return rules.AuthInvalidNone
}
