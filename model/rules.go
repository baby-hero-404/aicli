package model

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
)

// Class is what a reviewed rule says about a model.
type Class struct {
	// Canonical is the shared identity. Models of several CLIs that a reviewer found equivalent have
	// the same one.
	Canonical string `json:"canonical"`
	Tier      Tier   `json:"tier"`
	// Priority orders the models of one tier on one CLI, lower first.
	Priority int `json:"priority,omitempty"`
	// OnlyNamed keeps the model for calls that name it. It cannot lift what the provider says
	// (cli.ModelPolicy.OnlyNamed).
	OnlyNamed bool `json:"only_named,omitempty"`
}

// Rule classifies one model of one CLI by its exact ID. A name is never interpreted.
type Rule struct {
	CLI string
	ID  string
	Class
}

type ruleKey struct{ cli, id string }

// Rules is an immutable set of rules. The zero value classifies nothing.
type Rules struct{ byID map[ruleKey]Class }

// NewRules checks rules and returns them as a set. It refuses a malformed or repeated rule and one
// canonical model with two tiers, which would call two different models the same.
func NewRules(rules ...Rule) (Rules, error) { return Rules{}.With(rules...) }

// With returns r with overrides added; an override replaces r's rule for the same model. The result
// is checked as a whole, and r does not change.
func (r Rules) With(overrides ...Rule) (Rules, error) {
	next := maps.Clone(r.byID)
	if next == nil {
		next = map[ruleKey]Class{}
	}
	seen := map[ruleKey]bool{}
	for _, o := range overrides {
		k := ruleKey{o.CLI, o.ID}
		switch {
		case o.CLI == "" || !ValidID(o.ID) || !ValidID(o.Canonical):
			return Rules{}, fmt.Errorf("%w: rule for %q on %q: bad model name", ErrInvalid, o.ID, o.CLI)
		case !o.Tier.Valid():
			return Rules{}, fmt.Errorf("%w: rule for %q on %q: unknown tier %q", ErrInvalid, o.ID, o.CLI, o.Tier)
		case seen[k]:
			return Rules{}, fmt.Errorf("%w: two rules for %q on %q", ErrInvalid, o.ID, o.CLI)
		}
		seen[k] = true
		next[k] = o.Class
	}
	tiers := map[string]Tier{}
	for _, c := range next {
		if t, ok := tiers[c.Canonical]; ok && t != c.Tier {
			return Rules{}, fmt.Errorf("%w: model %q has two tiers", ErrInvalid, c.Canonical)
		}
		tiers[c.Canonical] = c.Tier
	}
	return Rules{byID: next}, nil
}

// Classify returns the class of a model, or false when no rule names it: the model then waits for a
// review and is not routed to.
func (r Rules) Classify(cli, id string) (Class, bool) {
	c, ok := r.byID[ruleKey{cli, id}]
	return c, ok
}

// List returns the rules in a stable order.
func (r Rules) List() []Rule {
	out := make([]Rule, 0, len(r.byID))
	for k, c := range r.byID {
		out = append(out, Rule{CLI: k.cli, ID: k.id, Class: c})
	}
	slices.SortFunc(out, func(a, b Rule) int { return cmp.Or(cmp.Compare(a.CLI, b.CLI), cmp.Compare(a.ID, b.ID)) })
	return out
}
