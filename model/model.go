// Package model holds the values that describe the models a CLI offers: identifiers, quality tiers,
// reasoning efforts and the facts known about a model. It runs nothing and stores nothing; package
// discovery finds the models an account has, and keeps the answer.
package model

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"unicode"
	"unicode/utf8"
)

// Limits of a Listing.
const (
	MaxModels     = 1000
	MaxNameBytes  = 200
	maxListValues = 32
)

// ErrInvalid means a model, a listing or a rule is not acceptable.
var ErrInvalid = errors.New("model: invalid")

var (
	idRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)
	valueRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
)

// ValidID reports whether id can be a model identifier. It is passed to a CLI as one argument, so it
// can never look like a flag.
func ValidID(id string) bool { return idRe.MatchString(id) }

// Tier is the quality class of a model. It says nothing about reasoning effort.
type Tier string

// Values of Tier, lowest first.
const (
	Low    Tier = "low"
	Medium Tier = "medium"
	High   Tier = "high"
)

// Tiers returns the tiers, lowest first.
func Tiers() []Tier { return []Tier{Low, Medium, High} }

// Valid reports whether t is one of Tiers.
func (t Tier) Valid() bool { return slices.Contains(Tiers(), t) }

// Effort is a level of the canonical reasoning-effort scale. A CLI's own levels are plain strings
// (Entry.Efforts): some of them are on this scale and some mean something else.
type Effort string

// Values of Effort, lowest first.
const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
	EffortXHigh  Effort = "xhigh"
	EffortMax    Effort = "max"
)

// Efforts returns the canonical scale, lowest first.
func Efforts() []Effort {
	return []Effort{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax}
}

// Valid reports whether e is on the canonical scale.
func (e Effort) Valid() bool { return e.Rank() >= 0 }

// Rank is e's position on the canonical scale, from 0, or -1.
func (e Effort) Rank() int { return slices.Index(Efforts(), e) }

// Origin says where a fact comes from.
type Origin string

// Values of Origin.
const (
	// Unknown is the zero value: nobody said, so nothing may be concluded.
	Unknown Origin = ""
	// Observed facts were reported by the CLI.
	Observed Origin = "observed"
	// Verified facts were checked for one exact CLI version and only fill in what it does not report.
	Verified Origin = "verified"
)

// Fact is a value with its origin. An Observed empty list is an answer ("none"), unlike Unknown.
type Fact[T any] struct {
	Value  T      `json:"value,omitempty"`
	Origin Origin `json:"origin,omitempty"`
}

// Known reports whether the fact has an origin.
func (f Fact[T]) Known() bool { return f.Origin != Unknown }

// Observe returns an Observed fact.
func Observe[T any](v T) Fact[T] { return Fact[T]{Value: v, Origin: Observed} }

// Entry describes one model as a CLI offers it. Names, labels and descriptions are untrusted text.
type Entry struct {
	// ID is the exact spelling the CLI takes, as its adapter defines it. For a CLI that lists moving
	// aliases it is the concrete model the alias points to.
	ID string `json:"id"`
	// Name is a display name; Aliases are other names the CLI lists for the model. They are labels.
	Name    string   `json:"name,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
	// Hidden is true for a model the CLI marks as not meant to be offered.
	Hidden bool `json:"hidden,omitempty"`
	// Efforts are the CLI's own effort levels for the model, in its order, and DefaultEffort the one
	// it uses when none is named.
	Efforts       Fact[[]string] `json:"efforts,omitzero"`
	DefaultEffort Fact[string]   `json:"default_effort,omitzero"`
	// ContextWindow is in tokens. InputTypes are kinds of input such as "text" and "image".
	ContextWindow Fact[int64]    `json:"context_window,omitzero"`
	InputTypes    Fact[[]string] `json:"input_types,omitzero"`
}

// Clone returns a deep copy.
func (e Entry) Clone() Entry {
	e.Aliases = slices.Clone(e.Aliases)
	e.Efforts.Value = slices.Clone(e.Efforts.Value)
	e.InputTypes.Value = slices.Clone(e.InputTypes.Value)
	return e
}

// Supplement returns e with the facts it does not know taken from meta, marked Verified. What the
// CLI reported always wins, an explicitly empty list included.
func (e Entry) Supplement(meta Entry) Entry {
	e, meta = e.Clone(), meta.Clone()
	supplement(&e.Efforts, meta.Efforts)
	supplement(&e.DefaultEffort, meta.DefaultEffort)
	supplement(&e.ContextWindow, meta.ContextWindow)
	supplement(&e.InputTypes, meta.InputTypes)
	return e
}

func supplement[T any](f *Fact[T], meta Fact[T]) {
	if !f.Known() && meta.Known() {
		*f = Fact[T]{Value: meta.Value, Origin: Verified}
	}
}

// Source says what a list is evidence of.
type Source string

// Values of Source.
const (
	// SourceLive: a signal recorded for this CLI version proves that the list is the signed-in
	// account's own, now. Only such a list grants or removes a model.
	SourceLive Source = "live"
	// SourceCached and SourceBundled: the CLI answered from its cache or from its own binary.
	SourceCached  Source = "cached"
	SourceBundled Source = "bundled"
	// SourceUnknown: nothing says where the list came from.
	SourceUnknown Source = "unknown"
	// SourceStatic: a list the host configured.
	SourceStatic Source = "static"
)

// Listing is one complete answer to "which models are there?".
type Listing struct {
	Source Source  `json:"source"`
	Models []Entry `json:"models"`
}

// Clone returns a deep copy.
func (l Listing) Clone() Listing {
	if l.Models == nil {
		return l
	}
	models := make([]Entry, len(l.Models))
	for i, e := range l.Models {
		models[i] = e.Clone()
	}
	l.Models = models
	return l
}

// IDs returns the model IDs, sorted.
func (l Listing) IDs() []string {
	out := make([]string, 0, len(l.Models))
	for _, e := range l.Models {
		out = append(out, e.ID)
	}
	slices.Sort(out)
	return out
}

// Validate checks that every entry is well formed, that no model is listed twice and that no alias
// names two models. The error quotes nothing from the listing.
func (l Listing) Validate() error {
	switch l.Source {
	case SourceLive, SourceCached, SourceBundled, SourceUnknown, SourceStatic:
	default:
		return fmt.Errorf("%w: unknown source", ErrInvalid)
	}
	if len(l.Models) > MaxModels {
		return fmt.Errorf("%w: more than %d models", ErrInvalid, MaxModels)
	}
	ids, aliases := map[string]bool{}, map[string]bool{}
	for i, e := range l.Models {
		if err := e.validate(); err != nil {
			return fmt.Errorf("%w (entry %d)", err, i)
		}
		if ids[e.ID] {
			return fmt.Errorf("%w: entry %d repeats a model", ErrInvalid, i)
		}
		ids[e.ID] = true
		for _, a := range e.Aliases {
			if aliases[a] {
				return fmt.Errorf("%w: entry %d repeats an alias", ErrInvalid, i)
			}
			aliases[a] = true
		}
	}
	return nil
}

func (e Entry) validate() error {
	badValue := func(v string) bool { return !valueRe.MatchString(v) }
	switch {
	case !ValidID(e.ID):
		return fmt.Errorf("%w: bad model ID", ErrInvalid)
	case !validName(e.Name):
		return fmt.Errorf("%w: bad model name", ErrInvalid)
	case len(e.Aliases) > maxListValues || slices.ContainsFunc(e.Aliases, func(a string) bool { return !ValidID(a) }):
		return fmt.Errorf("%w: bad alias", ErrInvalid)
	case badList(e.Efforts, badValue):
		return fmt.Errorf("%w: bad effort levels", ErrInvalid)
	case e.DefaultEffort.Known() && badValue(e.DefaultEffort.Value):
		return fmt.Errorf("%w: bad default effort", ErrInvalid)
	case badList(e.InputTypes, badValue):
		return fmt.Errorf("%w: bad input types", ErrInvalid)
	case e.ContextWindow.Value < 0:
		return fmt.Errorf("%w: bad context window", ErrInvalid)
	}
	return nil
}

func badList(f Fact[[]string], bad func(string) bool) bool {
	if len(f.Value) > maxListValues || slices.ContainsFunc(f.Value, bad) {
		return true
	}
	return len(slices.Compact(slices.Sorted(slices.Values(f.Value)))) != len(f.Value)
}

func validName(s string) bool {
	if len(s) > MaxNameBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}
