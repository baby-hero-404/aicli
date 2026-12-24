package routing

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/baby-hero-404/aicli/model"
)

// Selection is what one call names. Every field binds: the call uses exactly that or fails, unless the
// matching fallback is allowed.
type Selection struct {
	Provider string
	// Model is a canonical ID. RawProvider and RawModel, always together, are one CLI's exact spelling.
	Model                 string
	RawProvider, RawModel string
	Tier                  model.Tier
	Effort                model.Effort
	// RawEffort is a level of the raw model's CLI. It needs a raw model and never falls back.
	RawEffort string
	// Fallbacks of this call; nil leaves the choice to the settings.
	ProviderFallback, ModelFallback, EffortFallback, TierFallback *bool
}

// Validate checks what can be checked without knowing the models.
func (s Selection) Validate() error {
	bad := func(what string) error { return Fail(KindInvalidRequest, what) }
	switch {
	case (s.RawModel == "") != (s.RawProvider == ""):
		return bad("a raw model needs its provider")
	case s.RawEffort != "" && s.RawModel == "":
		return bad("a raw effort needs a raw model")
	case s.Model != "" && !model.ValidID(s.Model), s.RawModel != "" && !model.ValidID(s.RawModel):
		return bad("the model name is malformed")
	case s.Tier != "" && !s.Tier.Valid():
		return bad("the tier is unknown")
	case s.Effort != "" && !s.Effort.Valid():
		return bad("the effort is not on the scale low, medium, high, xhigh, max")
	case s.RawEffort != "" && !model.ValidID(s.RawEffort):
		return bad("the raw effort is malformed")
	}
	conflict := func(what string) error { return Fail(KindSelectionConflict, what) }
	switch {
	case s.Model != "" && s.RawModel != "":
		return conflict("a canonical and a raw model exclude each other")
	case s.RawProvider != "" && s.Provider != "" && s.RawProvider != s.Provider:
		return conflict("the raw model belongs to another provider")
	case s.Effort != "" && s.RawEffort != "":
		return conflict("a canonical and a raw effort exclude each other")
	}
	return nil
}

func (s Selection) provider() string { return cmp.Or(s.Provider, s.RawProvider) }

// Features are properties of one way to run one CLI version. For a login they say what is recorded, for
// a call what it needs.
type Features struct {
	// Text is a tool-free answer to a prompt. Agent is a job with tools, in a sandbox.
	Text, Agent bool
	// AnyModel says that the recorded features hold whatever model answers.
	AnyModel bool
	// Stream reports progress, Schema delivers an output schema, Resume continues a session.
	Stream, Schema, Resume bool
}

// covers reports whether f has everything that need asks for.
func (f Features) covers(need Features) bool {
	return (f.Text || !need.Text) && (f.Agent || !need.Agent) && (f.AnyModel || !need.AnyModel) &&
		(f.Stream || !need.Stream) && (f.Schema || !need.Schema) && (f.Resume || !need.Resume)
}

// Login is what the planner knows about one login that the caller may use.
type Login struct {
	Provider, AccountID, Generation string
	// Version is the exact version of its CLI.
	Version string
	// Usable is false for a login that is disabled, signed out or uncertain. Quota and other runs are
	// not looked at: they change until the moment a lease is taken.
	Usable bool
	// Listed means that there is a model list that can be trusted; Models is empty otherwise.
	Listed bool
	// AliasOnly means that its CLI version takes only aliases.
	AliasOnly bool
	Features  Features
	Models    []Model
}

// Model is one model of a Login.
type Model struct {
	ID string
	// Class is nil while no reviewed rule names the model.
	Class              *model.Class
	Hidden, Restricted bool
	// OnlyNamed models are left to calls that name them; they need no reviewed rule. QuotaGroup is the
	// limit that the model shares with others of its login.
	OnlyNamed  bool
	QuotaGroup string
	// Efforts maps the canonical levels the model supports to the CLI's spelling; RawEfforts are all
	// levels of the CLI.
	Efforts    map[model.Effort]string
	RawEfforts []string
	// Aliases that currently point to the model; one that was seen to run another is left out.
	Aliases []string
}

// LoginRef names one login of an account (another sign-in is another login) and the CLI version that
// serves it.
type LoginRef struct{ AccountID, Generation, Version string }

// Relaxed says which named choices a candidate does not keep.
type Relaxed struct{ Provider, Model, Effort, Tier bool }

// Any reports whether something was relaxed.
func (r Relaxed) Any() bool { return r != Relaxed{} }

// Candidate is one way to serve a call, on any of its logins.
type Candidate struct {
	Provider string
	// Model is the raw ID, which quota is counted on, and Alias the name to pass instead when the CLI
	// takes only aliases. Canonical and Tier are empty for a model without a reviewed rule.
	Model, Alias, Canonical string
	Tier                    model.Tier
	// Hidden models have a permission of their own.
	Hidden bool
	// OnlyNamed is Model.OnlyNamed; the call names this one.
	OnlyNamed bool
	// QuotaGroup is the limit that Model shares with others of a login, or empty.
	QuotaGroup string
	// CLIEffort is what the CLI is told; empty means nothing. Effort is its canonical level, empty for a
	// raw effort. EffortFrom says who chose it.
	CLIEffort  string
	Effort     model.Effort
	EffortFrom Source
	Relaxed    Relaxed
	Logins     []LoginRef

	// block numbers the candidates between which nothing is given up: the same provider, and the
	// same choices relaxed.
	block int
}

// Name returns what the CLI is told as its model.
func (c Candidate) Name() string { return cmp.Or(c.Alias, c.Model) }

// Version returns the CLI version the plan was made for on an account.
func (c Candidate) Version(accountID string) string {
	for _, l := range c.Logins {
		if l.AccountID == accountID {
			return l.Version
		}
	}
	return ""
}

// SameBlock reports whether going from c to o gives nothing up.
func (c Candidate) SameBlock(o Candidate) bool { return c.block == o.block }

// Plan is the candidates of one call in the order they are to be tried. A candidate whose tier is
// relaxed is only for the case that quota ran out before it.
type Plan struct {
	Candidates []Candidate
	// Skipped are the reasons why some matching logins offer nothing now: KindLoginUnavailable or
	// KindCatalogUnavailable.
	Skipped []Kind
	// Dropped are preferences that the call's own choices, or the logins, leave no room for.
	Dropped []Field
	// Fallbacks are the ones that the call may use, with the layer that allowed each.
	Fallbacks map[Field]Source
}

// Input is everything a plan is made from.
type Input struct {
	Selection   Selection
	Settings    Effective
	Permissions Permissions
	Need        Features
	Logins      []Login
	// Rotation gives the providers their turns; nil makes a plan without taking one.
	Rotation *Rotation
}

// option is one model of one login that passed every check but the effort.
type option struct {
	login    Login
	model    Model
	alias    string
	priority int
}

type planner struct {
	Input
	allow struct{ provider, model, effort, tier bool }
	// options by provider; skipped and featureless collect why others are missing.
	options                                     map[string][]option
	loginDown, catalogDown, noFeature, noEffort bool

	plan  Plan
	seen  map[string]bool
	block int
	order []string // providers, once the rotation has spoken
}

// New makes the plan of a call. It fails when no candidate is left, with the reason.
func New(in Input) (Plan, error) {
	if err := in.Selection.Validate(); err != nil {
		return Plan{}, err
	}
	p := &planner{Input: in, options: map[string][]option{}, seen: map[string]bool{}}
	s, perms, sel := in.Settings.Settings, in.Permissions, in.Selection
	p.plan.Fallbacks = map[Field]Source{}
	decide := func(f Field, call, setting *bool, forbidden bool) bool {
		from := SourceRequest
		if call == nil {
			call, from = setting, in.Settings.Origin[f]
		}
		if forbidden || !value(call) {
			return false
		}
		p.plan.Fallbacks[f] = from
		return true
	}
	p.allow.provider = decide(FieldProviderFallback, sel.ProviderFallback, s.ProviderFallback, perms.ForbidProviderFallback)
	p.allow.model = decide(FieldModelFallback, sel.ModelFallback, s.ModelFallback, perms.ForbidModelFallback)
	p.allow.effort = decide(FieldEffortFallback, sel.EffortFallback, s.EffortFallback, perms.ForbidEffortFallback)
	p.allow.tier = decide(FieldTierFallback, sel.TierFallback, s.TierFallback, perms.ForbidTierFallback)
	if err := p.conflict(); err != nil {
		return Plan{}, err
	}
	p.collect()
	p.order = p.providers()
	p.enumerate()
	p.finish()
	if len(p.plan.Candidates) == 0 {
		return Plan{}, p.failure()
	}
	return p.plan, nil
}

// conflict finds a named tier that contradicts the named model. It looks only at what the caller may use,
// so it tells nothing about the rest.
func (p *planner) conflict() error {
	sel := p.Selection
	if sel.Tier == "" || (sel.Model == "" && sel.RawModel == "") {
		return nil
	}
	for _, l := range p.Logins {
		perm, ok := p.Permissions.Provider(l.Provider)
		if !ok {
			continue
		}
		for _, m := range l.Models {
			if m.Class != nil && !m.Restricted && p.named(l.Provider, m) && perm.allows(m) && m.Class.Tier != sel.Tier {
				return Fail(KindSelectionConflict, "the model is not of the named tier")
			}
		}
	}
	return nil
}

// named reports whether m is the model that the call names, or it names none.
func (p *planner) named(provider string, m Model) bool {
	sel := p.Selection
	switch {
	case sel.RawModel != "":
		return provider == sel.RawProvider && m.ID == sel.RawModel
	case sel.Model != "":
		return m.Class != nil && m.Class.Canonical == sel.Model
	}
	return true
}

// collect checks every model of every login against the permissions and needs.
func (p *planner) collect() {
	for _, l := range p.Logins {
		perm, ok := p.Permissions.Provider(l.Provider)
		if !ok || (p.Selection.provider() != "" && l.Provider != p.Selection.provider() && !p.allow.provider) {
			continue
		}
		if !l.Features.covers(p.Need) {
			p.noFeature = true
			continue
		}
		if !l.Listed {
			p.catalogDown = true
			continue
		}
		for _, m := range l.Models {
			if m.Restricted || !perm.allows(m) || (m.Class == nil && !m.Hidden && !m.OnlyNamed) {
				continue
			}
			if m.Hidden && !(p.Selection.RawModel != "" && p.named(l.Provider, m)) {
				continue // only a raw selection reaches a hidden model
			}
			if m.OnlyNamed && !((p.Selection.Model != "" || p.Selection.RawModel != "") && p.named(l.Provider, m)) {
				continue // a preference or a fallback is not a call that names it
			}
			if !p.named(l.Provider, m) && !p.allow.model {
				continue
			}
			o := option{login: l, model: m}
			if l.AliasOnly {
				i := slices.IndexFunc(m.Aliases, func(a string) bool { return slices.Contains(perm.Aliases, a) })
				// Whatever is recorded must hold for the model that the alias will point to.
				if i < 0 {
					continue
				}
				if !l.Features.AnyModel {
					p.noFeature = true
					continue
				}
				o.alias, o.model.Efforts, o.model.RawEfforts = m.Aliases[i], nil, nil
			}
			if !l.Usable {
				p.loginDown = p.loginDown || p.named(l.Provider, m)
				continue
			}
			if m.Class != nil {
				o.priority = m.Class.Priority
			}
			if v, ok := p.Settings.Settings.ModelPriority[l.Provider+"/"+m.ID]; ok {
				o.priority = v
			}
			p.options[l.Provider] = append(p.options[l.Provider], o)
		}
	}
	for _, list := range p.options {
		slices.SortStableFunc(list, func(a, b option) int {
			return cmp.Or(cmp.Compare(a.priority, b.priority), cmp.Compare(a.model.ID, b.model.ID))
		})
	}
}

// providers returns the enabled providers: the preferred one, those with the preferred model, then the
// configured order, then the host's.
func (p *planner) providers() []string {
	var out []string
	add := func(name string) {
		if _, ok := p.Permissions.Provider(name); ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	s := p.Settings.Settings
	if s.Provider != nil {
		add(*s.Provider)
	}
	if s.Model != nil && p.Selection.Model == "" && p.Selection.RawModel == "" {
		for _, x := range p.Permissions.Providers {
			if slices.ContainsFunc(p.options[x.Name], func(o option) bool {
				c := o.model.Class
				return c != nil && c.Canonical == *s.Model && (p.Selection.Tier == "" || c.Tier == p.Selection.Tier)
			}) {
				add(x.Name)
			}
		}
	}
	for _, name := range s.ProviderOrder {
		add(name)
	}
	for _, x := range p.Permissions.Providers {
		add(x.Name)
	}
	return out
}

// tiers returns the order of tiers for a call that names none.
func (p *planner) tiers() []model.Tier {
	order := slices.Clone(p.Settings.Settings.AutoTiers)
	first := func(t model.Tier) {
		order = append([]model.Tier{t}, slices.DeleteFunc(order, func(x model.Tier) bool { return x == t })...)
	}
	if t := p.Settings.Settings.Tier; t != nil {
		first(*t)
	}
	// A replacement for a named model starts in that model's own tier.
	if p.Selection.Model != "" || p.Selection.RawModel != "" {
		for _, l := range p.Logins {
			for _, m := range l.Models {
				if m.Class != nil && p.named(l.Provider, m) {
					first(m.Class.Tier)
					return order
				}
			}
		}
	}
	return order
}

// enumerate walks the choices from the exact one to the most relaxed. What may be given up first
// changes fastest: provider, model, effort, tier.
func (p *planner) enumerate() {
	sel := p.Selection
	tiers := []model.Tier{sel.Tier}
	if sel.Tier != "" && p.allow.tier {
		all := model.Tiers() // lowest first
		for i := slices.Index(all, sel.Tier) - 1; i >= 0; i-- {
			tiers = append(tiers, all[i])
		}
	}
	efforts := []model.Effort{sel.Effort}
	if sel.Effort != "" && p.allow.effort {
		all := model.Efforts()
		for i := sel.Effort.Rank() - 1; i >= 0; i-- {
			efforts = append(efforts, all[i])
		}
	}
	models, providers := []bool{false}, []bool{false}
	if (sel.Model != "" || sel.RawModel != "") && p.allow.model {
		models = append(models, true)
	}
	if sel.provider() != "" && p.allow.provider {
		providers = append(providers, true)
	}
	rotated := false
	for _, tier := range tiers {
		for _, effort := range efforts {
			for _, anyModel := range models {
				for _, anyProvider := range providers {
					relaxed := Relaxed{Provider: anyProvider, Model: anyModel, Effort: effort != sel.Effort, Tier: tier != sel.Tier}
					groups := map[string][]Candidate{}
					var with []string
					for _, name := range p.order {
						if (sel.provider() != "") && (name == sel.provider()) == anyProvider {
							continue
						}
						if g := p.group(name, tier, effort, relaxed); len(g) > 0 {
							groups[name], with = g, append(with, name)
						}
					}
					if !rotated && len(with) > 0 {
						rotated = true
						with = p.rotate(with, groups)
					}
					for _, name := range with {
						p.emit(groups[name])
					}
				}
			}
		}
	}
}

// group returns one provider's candidates for one combination of choices.
func (p *planner) group(provider string, tier model.Tier, effort model.Effort, relaxed Relaxed) []Candidate {
	tiers := []model.Tier{tier}
	if tier == "" {
		tiers = append(p.tiers(), "") // "" for a hidden model that nobody classified
	}
	var out []Candidate
	add := func(match func(option) bool) {
		for _, o := range p.options[provider] {
			if p.named(provider, o.model) == relaxed.Model || !match(o) {
				continue
			}
			c, ok := p.candidate(provider, o, effort, relaxed)
			if !ok {
				p.noEffort = true
				continue
			}
			ref := LoginRef{o.login.AccountID, o.login.Generation, o.login.Version}
			if i := slices.IndexFunc(out, func(x Candidate) bool {
				// Logins can disagree about what is hidden, and it decides which permission is needed.
				return x.Model == c.Model && x.Alias == c.Alias && x.CLIEffort == c.CLIEffort && x.Hidden == c.Hidden
			}); i < 0 {
				c.Logins = []LoginRef{ref}
				out = append(out, c)
			} else if !slices.Contains(out[i].Logins, ref) {
				out[i].Logins = append(out[i].Logins, ref)
			}
		}
	}
	tierOf := func(o option) model.Tier {
		if o.model.Class == nil {
			return ""
		}
		return o.model.Class.Tier
	}
	if m := p.Settings.Settings.Model; m != nil {
		add(func(o option) bool {
			return o.model.Class != nil && o.model.Class.Canonical == *m && slices.Contains(tiers, tierOf(o))
		})
	}
	for _, t := range tiers {
		add(func(o option) bool { return tierOf(o) == t })
	}
	return out
}

// candidate settles the effort of an option.
func (p *planner) candidate(provider string, o option, effort model.Effort, relaxed Relaxed) (Candidate, bool) {
	c := Candidate{Provider: provider, Model: o.model.ID, Alias: o.alias, Hidden: o.model.Hidden, OnlyNamed: o.model.OnlyNamed, QuotaGroup: o.model.QuotaGroup, Relaxed: relaxed}
	if o.model.Class != nil {
		c.Canonical, c.Tier = o.model.Class.Canonical, o.model.Class.Tier
	}
	sel := p.Selection
	switch {
	case sel.RawEffort != "":
		perm, _ := p.Permissions.Provider(provider)
		if relaxed.Any() || !slices.Contains(o.model.RawEfforts, sel.RawEffort) || !slices.Contains(perm.RawEfforts[o.model.ID], sel.RawEffort) {
			return Candidate{}, false
		}
		c.CLIEffort, c.EffortFrom = sel.RawEffort, SourceRequest
	case effort != "":
		name, ok := o.model.Efforts[effort]
		if !ok {
			return Candidate{}, false
		}
		c.CLIEffort, c.Effort, c.EffortFrom = name, effort, SourceRequest
	default:
		if e, from := p.Settings.DefaultEffort(c.Canonical, c.Tier, o.model.Efforts); e != "" {
			c.CLIEffort, c.Effort, c.EffortFrom = o.model.Efforts[e], e, from
		}
	}
	return c, true
}

// rotate gives the turn to one of the providers that are as good as the first one: they start with the
// same tier and requested effort. A preferred provider keeps the first place.
func (p *planner) rotate(with []string, groups map[string][]Candidate) []string {
	d := p.Settings.Settings.Distribution
	if d == nil || d.Mode == Fixed || p.Rotation == nil || p.Settings.Settings.Provider != nil {
		return with
	}
	var turn, rest []string
	for _, name := range with {
		if groups[name][0].Tier == groups[with[0]][0].Tier {
			turn = append(turn, name)
		} else {
			rest = append(rest, name)
		}
	}
	if len(turn) < 2 {
		return with
	}
	i := slices.Index(turn, p.Rotation.pick(turn, *d))
	p.order = append(slices.Concat(turn[i:], turn[:i]), rest...)
	out := slices.Clone(p.order)
	for _, name := range p.providers() {
		if !slices.Contains(p.order, name) {
			p.order = append(p.order, name)
		}
	}
	return out
}

func (p *planner) emit(group []Candidate) {
	p.block++
	for _, c := range group {
		key := fmt.Sprintf("%q %q %q %q %t", c.Provider, c.Model, c.Alias, c.CLIEffort, c.Hidden)
		if !p.seen[key] {
			p.seen[key] = true
			c.block = p.block
			p.plan.Candidates = append(p.plan.Candidates, c)
		}
	}
}

// finish notes what the caller may want to know about the plan.
func (p *planner) finish() {
	if p.loginDown {
		p.plan.Skipped = append(p.plan.Skipped, KindLoginUnavailable)
	}
	if p.catalogDown {
		p.plan.Skipped = append(p.plan.Skipped, KindCatalogUnavailable)
	}
	if len(p.plan.Candidates) == 0 {
		return
	}
	s, first := p.Settings.Settings, p.plan.Candidates[0]
	for _, x := range []struct {
		field   Field
		dropped bool
	}{
		{FieldProvider, s.Provider != nil && first.Provider != *s.Provider},
		{FieldModel, s.Model != nil && first.Canonical != *s.Model},
		{FieldTier, s.Tier != nil && first.Tier != *s.Tier},
		{FieldEffort, s.Effort != nil && first.Effort != *s.Effort},
	} {
		if x.dropped {
			p.plan.Dropped = append(p.plan.Dropped, x.field)
		}
	}
}

// failure says why there is no candidate at all. It never tells whether a model exists that the caller
// may not use.
func (p *planner) failure() error {
	switch {
	case p.noEffort && p.Selection.RawEffort == "":
		return Fail(KindUnsupportedEffort, "no matching model has this effort")
	case p.loginDown:
		return Fail(KindLoginUnavailable, "every matching login is disabled or must sign in again")
	case p.catalogDown:
		return Fail(KindCatalogUnavailable, "no trusted model list for the matching logins")
	case p.noFeature:
		return Fail(KindUnsupportedCapability, "no matching CLI version is verified for this kind of call")
	}
	return Fail(KindNoEligibleRoute, "nothing that you may use matches")
}
