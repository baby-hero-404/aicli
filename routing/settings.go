package routing

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/model"
)

// Mode is how calls are spread over providers that are equally good for them.
type Mode string

// Values of Mode.
const (
	// Fixed always starts with the first provider of the order.
	Fixed Mode = "fixed"
	// RoundRobin starts with another provider on every call; Weighted does so in proportion to
	// Distribution.Weights. Both only move between providers that offer the same tier and effort.
	RoundRobin Mode = "round_robin"
	Weighted   Mode = "weighted"
)

// Distribution is a Mode with its weights by provider.
type Distribution struct {
	Mode    Mode           `json:"mode"`
	Weights map[string]int `json:"weights,omitempty"`
}

// Settings is one layer of choices. A nil field is not set and leaves the choice to the layers below;
// an explicit false is a value. The preferred provider, model, tier and effort only order what is
// tried: a call falls back from them freely. What a call itself names is a Selection, which binds.
type Settings struct {
	Provider *string       `json:"provider,omitempty"`
	Model    *string       `json:"model,omitempty"` // a canonical ID
	Tier     *model.Tier   `json:"tier,omitempty"`
	Effort   *model.Effort `json:"effort,omitempty"`

	// ProviderOrder is the order providers are tried in; the ones it leaves out follow in the host's
	// order. AutoTiers is the order of tiers for a call that names none; the others are not used.
	ProviderOrder []string      `json:"provider_order,omitempty"`
	AutoTiers     []model.Tier  `json:"auto_tiers,omitempty"`
	Distribution  *Distribution `json:"distribution,omitempty"`
	// ModelPriority overrides Class.Priority, lower first. Keys are "provider/raw model ID".
	ModelPriority map[string]int `json:"model_priority,omitempty"`
	// ModelEffort (by canonical ID) and TierEffort are the efforts of calls that name none. Within
	// one layer the model's beats the tier's; a model that lacks the level keeps the CLI's default.
	ModelEffort map[string]model.Effort     `json:"model_effort,omitempty"`
	TierEffort  map[model.Tier]model.Effort `json:"tier_effort,omitempty"`

	// Fallbacks a call gets without asking.
	ProviderFallback *bool `json:"provider_fallback,omitempty"`
	ModelFallback    *bool `json:"model_fallback,omitempty"`
	EffortFallback   *bool `json:"effort_fallback,omitempty"`
	TierFallback     *bool `json:"tier_fallback,omitempty"`
	// AutoSwitch lets a conversation move to another provider by itself.
	AutoSwitch *bool `json:"auto_switch,omitempty"`
}

// Field names one field of Settings, as in its JSON form.
type Field string

// Values of Field.
const (
	FieldProvider         Field = "provider"
	FieldModel            Field = "model"
	FieldTier             Field = "tier"
	FieldEffort           Field = "effort"
	FieldProviderOrder    Field = "provider_order"
	FieldAutoTiers        Field = "auto_tiers"
	FieldDistribution     Field = "distribution"
	FieldModelPriority    Field = "model_priority"
	FieldModelEffort      Field = "model_effort"
	FieldTierEffort       Field = "tier_effort"
	FieldProviderFallback Field = "provider_fallback"
	FieldModelFallback    Field = "model_fallback"
	FieldEffortFallback   Field = "effort_fallback"
	FieldTierFallback     Field = "tier_fallback"
	FieldAutoSwitch       Field = "auto_switch"
)

// fieldOps is how the generic code reaches each field.
var fieldOps = []struct { // read only
	name Field
	set  func(*Settings) bool
	copy func(dst, src *Settings)
}{
	{FieldProvider, func(s *Settings) bool { return s.Provider != nil }, func(d, s *Settings) { d.Provider = s.Provider }},
	{FieldModel, func(s *Settings) bool { return s.Model != nil }, func(d, s *Settings) { d.Model = s.Model }},
	{FieldTier, func(s *Settings) bool { return s.Tier != nil }, func(d, s *Settings) { d.Tier = s.Tier }},
	{FieldEffort, func(s *Settings) bool { return s.Effort != nil }, func(d, s *Settings) { d.Effort = s.Effort }},
	{FieldProviderOrder, func(s *Settings) bool { return s.ProviderOrder != nil }, func(d, s *Settings) { d.ProviderOrder = s.ProviderOrder }},
	{FieldAutoTiers, func(s *Settings) bool { return s.AutoTiers != nil }, func(d, s *Settings) { d.AutoTiers = s.AutoTiers }},
	{FieldDistribution, func(s *Settings) bool { return s.Distribution != nil }, func(d, s *Settings) { d.Distribution = s.Distribution }},
	{FieldModelPriority, func(s *Settings) bool { return s.ModelPriority != nil }, func(d, s *Settings) { d.ModelPriority = s.ModelPriority }},
	{FieldModelEffort, func(s *Settings) bool { return s.ModelEffort != nil }, func(d, s *Settings) { d.ModelEffort = s.ModelEffort }},
	{FieldTierEffort, func(s *Settings) bool { return s.TierEffort != nil }, func(d, s *Settings) { d.TierEffort = s.TierEffort }},
	{FieldProviderFallback, func(s *Settings) bool { return s.ProviderFallback != nil }, func(d, s *Settings) { d.ProviderFallback = s.ProviderFallback }},
	{FieldModelFallback, func(s *Settings) bool { return s.ModelFallback != nil }, func(d, s *Settings) { d.ModelFallback = s.ModelFallback }},
	{FieldEffortFallback, func(s *Settings) bool { return s.EffortFallback != nil }, func(d, s *Settings) { d.EffortFallback = s.EffortFallback }},
	{FieldTierFallback, func(s *Settings) bool { return s.TierFallback != nil }, func(d, s *Settings) { d.TierFallback = s.TierFallback }},
	{FieldAutoSwitch, func(s *Settings) bool { return s.AutoSwitch != nil }, func(d, s *Settings) { d.AutoSwitch = s.AutoSwitch }},
}

// Fields returns every Field.
func Fields() []Field {
	out := make([]Field, len(fieldOps))
	for i, f := range fieldOps {
		out[i] = f.name
	}
	return out
}

// Set returns the fields that s sets.
func (s Settings) Set() []Field {
	var out []Field
	for _, f := range fieldOps {
		if f.set(&s) {
			out = append(out, f.name)
		}
	}
	return out
}

// Clone returns a deep copy.
func (s Settings) Clone() Settings {
	s.Provider, s.Model, s.Tier, s.Effort = clonePtr(s.Provider), clonePtr(s.Model), clonePtr(s.Tier), clonePtr(s.Effort)
	s.ProviderOrder, s.AutoTiers = slices.Clone(s.ProviderOrder), slices.Clone(s.AutoTiers)
	if s.Distribution != nil {
		s.Distribution = &Distribution{Mode: s.Distribution.Mode, Weights: maps.Clone(s.Distribution.Weights)}
	}
	s.ModelPriority, s.ModelEffort, s.TierEffort = maps.Clone(s.ModelPriority), maps.Clone(s.ModelEffort), maps.Clone(s.TierEffort)
	s.ProviderFallback, s.ModelFallback = clonePtr(s.ProviderFallback), clonePtr(s.ModelFallback)
	s.EffortFallback, s.TierFallback, s.AutoSwitch = clonePtr(s.EffortFallback), clonePtr(s.TierFallback), clonePtr(s.AutoSwitch)
	return s
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Patch changes some fields of a layer: Set overrides, Reset removes an override, so that the layers
// below show again.
type Patch struct {
	Set   Settings `json:"set,omitzero"`
	Reset []Field  `json:"reset,omitempty"`
}

// Fields returns what p touches.
func (p Patch) Fields() []Field { return append(p.Set.Set(), p.Reset...) }

// Apply returns s with p applied. A field that is both set and reset, named twice or unknown is an
// error, and nothing is applied.
func (p Patch) Apply(s Settings) (Settings, error) {
	touched := p.Fields()
	seen := map[Field]bool{}
	for _, f := range touched {
		if !slices.Contains(Fields(), f) {
			return Settings{}, Fail(KindInvalidRequest, "an unknown setting")
		}
		if seen[f] {
			return Settings{}, Fail(KindInvalidRequest, "a setting is named twice")
		}
		seen[f] = true
	}
	out, from, empty := s.Clone(), p.Set.Clone(), Settings{}
	for _, f := range fieldOps {
		switch {
		case f.set(&from):
			f.copy(&out, &from)
		case seen[f.name]:
			f.copy(&out, &empty)
		}
	}
	return out, nil
}

// Source names a layer.
type Source string

// Values of Source, highest first.
const (
	SourceRequest      Source = "request"
	SourceConversation Source = "conversation"
	SourcePersonal     Source = "personal"
	SourceAdmin        Source = "administrator"
	SourceHost         Source = "host"
	SourceLibrary      Source = "library"
)

// Layer is Settings with where they come from.
type Layer struct {
	Source   Source
	Settings Settings
}

// Library returns the built-in layer: medium quality first, then high, then low; no preference for a
// vendor; no fallback from what a call names.
func Library() Layer {
	return Layer{Source: SourceLibrary, Settings: Settings{
		AutoTiers: []model.Tier{model.Medium, model.High, model.Low}, Distribution: &Distribution{Mode: Fixed},
	}}
}

// Effective is the result of merging layers.
type Effective struct {
	Settings Settings
	// Origin says which layer each set field of Settings comes from. The effort of a particular model
	// can come from several fields; see DefaultEffort.
	Origin map[Field]Source
	layers []Layer
}

// Resolve merges layers, highest first. Library is added below them.
func Resolve(layers ...Layer) Effective {
	e := Effective{Origin: map[Field]Source{}, layers: append(slices.Clone(layers), Library())}
	for i := range e.layers {
		e.layers[i].Settings = e.layers[i].Settings.Clone()
		l := &e.layers[i]
		for _, f := range fieldOps {
			if _, done := e.Origin[f.name]; !done && f.set(&l.Settings) {
				f.copy(&e.Settings, &l.Settings)
				e.Origin[f.name] = l.Source
			}
		}
	}
	return e
}

// DefaultEffort returns the effort for a model when the call names none: the highest layer that has
// one the model supports decides. "" means the CLI's own default.
func (e Effective) DefaultEffort(canonical string, tier model.Tier, supported map[model.Effort]string) (model.Effort, Source) {
	for _, l := range e.layers {
		s := l.Settings
		var options []model.Effort
		if s.Effort != nil {
			options = append(options, *s.Effort)
		}
		if v, ok := s.ModelEffort[canonical]; ok {
			options = append(options, v)
		}
		if v, ok := s.TierEffort[tier]; ok {
			options = append(options, v)
		}
		for _, v := range options {
			if _, ok := supported[v]; ok {
				return v, l.Source
			}
		}
	}
	return "", ""
}

func value(p *bool) bool { return p != nil && *p }

// Validate checks the values against what the host permits. A setting can only choose among allowed
// things, so an unknown provider is refused even though it could do no harm.
func (s Settings) Validate(perms Permissions) error {
	bad := func(what string) error { return Fail(KindInvalidRequest, what) }
	known := func(p string) bool { _, ok := perms.Provider(p); return ok }
	if s.Provider != nil && !known(*s.Provider) {
		return bad("the provider is not enabled")
	}
	if s.Model != nil && !model.ValidID(*s.Model) {
		return bad("the model name is malformed")
	}
	if s.Tier != nil && !s.Tier.Valid() {
		return bad("the tier is unknown")
	}
	if s.Effort != nil && !s.Effort.Valid() {
		return bad("the effort is unknown")
	}
	if s.ProviderOrder != nil && (len(s.ProviderOrder) == 0 || hasRepeat(s.ProviderOrder) || !all(s.ProviderOrder, known)) {
		return bad("the provider order is empty, repeats a provider or names one that is not enabled")
	}
	if s.AutoTiers != nil && (len(s.AutoTiers) == 0 || hasRepeat(s.AutoTiers) || !all(s.AutoTiers, model.Tier.Valid)) {
		return bad("the tier order is empty, repeats a tier or names an unknown one")
	}
	if d := s.Distribution; d != nil {
		if d.Mode != Fixed && d.Mode != RoundRobin && d.Mode != Weighted {
			return bad("the distribution is unknown")
		}
		if (d.Mode == Weighted) != (len(d.Weights) > 0) {
			return bad("weights belong to the weighted distribution, which needs them")
		}
		total := 0
		for p, w := range d.Weights {
			if !known(p) || w <= 0 || w > maxWeight {
				return bad(fmt.Sprintf("a weight must be from 1 to %d and name an enabled provider", maxWeight))
			}
			total += w
		}
	}
	for key := range s.ModelPriority {
		p, id, ok := strings.Cut(key, "/")
		if !ok || !known(p) || !model.ValidID(id) {
			return bad(`a model priority is not named "provider/model"`)
		}
	}
	for id, e := range s.ModelEffort {
		if !model.ValidID(id) || !e.Valid() {
			return bad("a model's default effort is malformed")
		}
	}
	for t, e := range s.TierEffort {
		if !t.Valid() || !e.Valid() {
			return bad("a tier's default effort is malformed")
		}
	}
	return nil
}

func hasRepeat[T comparable](list []T) bool {
	seen := map[T]bool{}
	for _, v := range list {
		if seen[v] {
			return true
		}
		seen[v] = true
	}
	return false
}

func all[T any](list []T, ok func(T) bool) bool {
	return !slices.ContainsFunc(list, func(v T) bool { return !ok(v) })
}
