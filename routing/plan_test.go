package routing

import (
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/model"
)

func ptr[T any](v T) *T { return &v }

var full = []model.Effort{model.EffortLow, model.EffortMedium, model.EffortHigh}

func offer(id, canonical string, tier model.Tier, efforts ...model.Effort) Model {
	m := Model{ID: id, Class: &model.Class{Canonical: canonical, Tier: tier}, Efforts: map[model.Effort]string{}}
	for _, e := range efforts {
		m.Efforts[e] = string(e)
		m.RawEfforts = append(m.RawEfforts, string(e))
	}
	return m
}

func login(provider, id string, models ...Model) Login {
	return Login{Provider: provider, AccountID: id, Generation: "1", Usable: true, Listed: true, Features: Features{Text: true}, Models: models}
}

// fixture is the one of the specification: Codex before Claude, both with a verified text invocation.
func fixture() Input {
	return Input{
		Settings:    Resolve(),
		Permissions: Permissions{Providers: []ProviderPermission{{Name: "codex"}, {Name: "claude"}}},
		Need:        Features{Text: true},
		Logins: []Login{
			login("codex", "x1", offer("brook", "brook", model.Medium, full...), offer("atlas", "atlas", model.High, full...), offer("reed", "reed", model.Low, full...)),
			login("claude", "c1", offer("spring", "spring", model.Medium, full...), offer("atlas-v2", "atlas", model.High, full...)),
		},
	}
}

// onlyNamed marks a model of the first login, which gets it as a pending one if it does not have it.
func onlyNamed(id string) func(*Input) {
	return func(in *Input) {
		l := &in.Logins[0]
		i := slices.IndexFunc(l.Models, func(m Model) bool { return m.ID == id })
		if i < 0 {
			i, l.Models = len(l.Models), append(l.Models, Model{ID: id})
		}
		l.Models[i].OnlyNamed = true
	}
}

func route(c Candidate) string {
	s := c.Provider + "/" + c.Name()
	if c.CLIEffort != "" {
		s += "@" + c.CLIEffort
	}
	return s
}

func routes(p Plan) string {
	var out []string
	for _, c := range p.Candidates {
		out = append(out, route(c))
	}
	return strings.Join(out, " ")
}

func host(s Settings) Effective { return Resolve(Layer{SourceHost, s}) }

func TestPlan(t *testing.T) {
	yes := ptr(true)
	for _, tt := range []struct {
		name   string
		sel    Selection
		change func(*Input)
		want   string
		kind   Kind
	}{
		{"auto", Selection{}, nil, "codex/brook codex/atlas codex/reed claude/spring claude/atlas-v2", ""},
		{"high", Selection{Tier: model.High}, nil, "codex/atlas claude/atlas-v2", ""},
		{"medium", Selection{Tier: model.Medium}, nil, "codex/brook claude/spring", ""},
		{"low", Selection{Tier: model.Low}, nil, "codex/reed", ""},
		{"provider, model and effort", Selection{Provider: "claude", Model: "atlas", Effort: model.EffortHigh}, nil, "claude/atlas-v2@high", ""},
		{"provider", Selection{Provider: "claude"}, nil, "claude/spring claude/atlas-v2", ""},
		{"model", Selection{Model: "atlas"}, nil, "codex/atlas claude/atlas-v2", ""},
		{"quality is not effort", Selection{Tier: model.High, Effort: model.EffortLow}, nil, "codex/atlas@low claude/atlas-v2@low", ""},
		{"raw pair", Selection{RawProvider: "claude", RawModel: "atlas-v2"}, nil, "claude/atlas-v2", ""},
		{"a raw name is not canonical", Selection{Model: "atlas-v2"}, nil, "", KindNoEligibleRoute},
		{"registration order", Selection{}, func(in *Input) {
			slices.Reverse(in.Permissions.Providers)
			in.Settings = host(Settings{AutoTiers: []model.Tier{model.Low, model.Medium, model.High}})
		}, "claude/spring claude/atlas-v2 codex/reed codex/brook codex/atlas", ""},
		{"only codex, low first", Selection{}, func(in *Input) {
			in.Permissions.Providers = in.Permissions.Providers[:1]
			in.Settings = host(Settings{AutoTiers: []model.Tier{model.Low}})
		}, "codex/reed", ""},

		{"bad tier", Selection{Tier: "best"}, nil, "", KindInvalidRequest},
		{"raw model without provider", Selection{RawModel: "x"}, nil, "", KindInvalidRequest},
		{"raw effort alone", Selection{RawEffort: "ultra"}, nil, "", KindInvalidRequest},
		{"raw effort with a canonical model", Selection{Model: "atlas", RawEffort: "ultra"}, nil, "", KindInvalidRequest},
		{"vendor effort", Selection{Effort: "ultra"}, nil, "", KindInvalidRequest},
		{"no effort", Selection{Effort: "none"}, nil, "", KindInvalidRequest},
		{"canonical and raw", Selection{Model: "atlas", RawProvider: "codex", RawModel: "atlas"}, nil, "", KindSelectionConflict},
		{"raw of another provider", Selection{Provider: "claude", RawProvider: "codex", RawModel: "atlas"}, nil, "", KindSelectionConflict},
		{"medium model, high tier", Selection{Model: "brook", Tier: model.High}, nil, "", KindSelectionConflict},
		{"unknown name", Selection{Model: "atlass"}, nil, "", KindNoEligibleRoute},
		{"unknown provider", Selection{Provider: "other"}, nil, "", KindNoEligibleRoute},
		{"forbidden model", Selection{Model: "brook"}, func(in *Input) { in.Permissions.Providers[0].Models = []string{"atlas"} }, "", KindNoEligibleRoute},
		{"forbidden model with another tier", Selection{Model: "brook", Tier: model.High}, func(in *Input) { in.Permissions.Providers[0].Models = []string{"atlas"} }, "", KindNoEligibleRoute},
		{"restricted model with another tier", Selection{Model: "brook", Tier: model.High}, func(in *Input) { in.Logins[0].Models[0].Restricted = true }, "", KindNoEligibleRoute},
		{"model of a forbidden provider with another tier", Selection{Model: "spring", Tier: model.High}, func(in *Input) { in.Permissions.Providers = in.Permissions.Providers[:1] }, "", KindNoEligibleRoute},
		{"pending model", Selection{RawProvider: "codex", RawModel: "new"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, Model{ID: "new"})
		}, "", KindNoEligibleRoute},
		{"restricted model", Selection{Model: "brook"}, func(in *Input) { in.Logins[0].Models[0].Restricted = true }, "", KindNoEligibleRoute},
		{"nobody signed in", Selection{}, func(in *Input) { in.Logins = nil }, "", KindNoEligibleRoute},

		{"raw effort without permission", Selection{RawProvider: "codex", RawModel: "brook", RawEffort: "ultra"}, func(in *Input) {
			in.Logins[0].Models[0].RawEfforts = []string{"low", "ultra"}
		}, "", KindNoEligibleRoute},
		{"raw effort never falls back", Selection{RawProvider: "codex", RawModel: "brook", RawEffort: "ultra", ProviderFallback: yes, ModelFallback: yes, EffortFallback: yes}, func(in *Input) {
			in.Logins[0].Models[0].RawEfforts = []string{"low", "ultra"}
			in.Permissions.Providers[0].RawEfforts = map[string][]string{"brook": {"ultra"}}
		}, "codex/brook@ultra", ""},

		{"hidden by auto and name", Selection{Model: "brook"}, func(in *Input) {
			in.Logins[0].Models[0].Hidden = true
			in.Permissions.Providers[0].Hidden = []string{"brook"}
		}, "", KindNoEligibleRoute},
		{"hidden, raw, not permitted", Selection{RawProvider: "codex", RawModel: "h"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, Model{ID: "h", Hidden: true})
		}, "", KindNoEligibleRoute},
		{"hidden, raw, permitted", Selection{RawProvider: "codex", RawModel: "h"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, Model{ID: "h", Hidden: true})
			in.Permissions.Providers[0].Hidden = []string{"h"}
		}, "codex/h", ""},

		{"only named, automatic", Selection{Provider: "codex"}, onlyNamed("brook"), "codex/atlas codex/reed", ""},
		{"only named, by quality", Selection{Provider: "codex", Tier: model.Medium}, onlyNamed("brook"), "", KindNoEligibleRoute},
		{"only named, by name", Selection{Model: "brook"}, onlyNamed("brook"), "codex/brook", ""},
		{"only named, by raw name", Selection{RawProvider: "codex", RawModel: "brook"}, onlyNamed("brook"), "codex/brook", ""},
		{"only named, as a preference", Selection{Provider: "codex"}, func(in *Input) {
			onlyNamed("brook")(in)
			in.Settings = host(Settings{Model: ptr("brook")})
		}, "codex/atlas codex/reed", ""},
		{"only named, as a fallback", Selection{Provider: "codex", Model: "atlas", ModelFallback: yes}, onlyNamed("brook"), "codex/atlas codex/reed", ""},
		{"only named, with a fallback of its own", Selection{Provider: "codex", Model: "brook", ModelFallback: yes}, onlyNamed("brook"), "codex/brook codex/atlas codex/reed", ""},
		{"only named and pending", Selection{RawProvider: "codex", RawModel: "new"}, onlyNamed("new"), "codex/new", ""},
		{"only named and pending, automatic", Selection{Provider: "codex", Tier: model.Low}, onlyNamed("new"), "codex/reed", ""},
		{"only named and not permitted", Selection{RawProvider: "codex", RawModel: "new"}, func(in *Input) {
			onlyNamed("new")(in)
			in.Permissions.Providers[0].Models = []string{"brook"}
		}, "", KindNoEligibleRoute},
		{"only named and not the account's", Selection{RawProvider: "codex", RawModel: "new"}, func(in *Input) {
			onlyNamed("new")(in)
			in.Logins[0].Models[3].Restricted = true
		}, "", KindNoEligibleRoute},
		{"only named and hidden", Selection{RawProvider: "codex", RawModel: "new"}, func(in *Input) {
			onlyNamed("new")(in)
			in.Logins[0].Models[3].Hidden = true
		}, "", KindNoEligibleRoute},

		{"priority", Selection{Tier: model.Medium, Provider: "codex"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, offer("alder", "alder", model.Medium))
			in.Logins[0].Models[0].Class.Priority = -1
		}, "codex/brook codex/alder", ""},
		{"priority override", Selection{Tier: model.Medium, Provider: "codex"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, offer("alder", "alder", model.Medium))
			in.Logins[0].Models[0].Class.Priority = -1
			in.Settings = host(Settings{ModelPriority: map[string]int{"codex/alder": -2}})
		}, "codex/alder codex/brook", ""},
		{"equal priority", Selection{Tier: model.Medium, Provider: "codex"}, func(in *Input) {
			in.Logins[0].Models = append(in.Logins[0].Models, offer("alder", "alder", model.Medium))
		}, "codex/alder codex/brook", ""},

		{"tier fallback", Selection{Tier: model.High, TierFallback: yes}, nil, "codex/atlas claude/atlas-v2 codex/brook claude/spring codex/reed", ""},
		{"a forbidden fallback", Selection{Tier: model.High, TierFallback: yes}, func(in *Input) { in.Permissions.ForbidTierFallback = true }, "codex/atlas claude/atlas-v2", ""},
		{"a call refuses the default fallback", Selection{Tier: model.High, TierFallback: ptr(false)}, func(in *Input) { in.Settings = host(Settings{TierFallback: yes}) }, "codex/atlas claude/atlas-v2", ""},
		{"unsupported effort", Selection{Effort: model.EffortMax}, nil, "", KindUnsupportedEffort},
		{"effort fallback", Selection{Tier: model.High, Effort: model.EffortMax, EffortFallback: yes}, func(in *Input) {
			in.Logins[0].Models[1].Efforts = map[model.Effort]string{model.EffortXHigh: "x-high", model.EffortHigh: "high"}
			in.Logins[1].Models[1].Efforts = nil
		}, "codex/atlas@x-high codex/atlas@high", ""},
		{"effort before provider", Selection{Effort: model.EffortHigh, EffortFallback: yes}, func(in *Input) {
			for i := range in.Logins[0].Models {
				in.Logins[0].Models[i].Efforts = map[model.Effort]string{model.EffortMedium: "medium"}
			}
			in.Logins[1].Models = in.Logins[1].Models[:1]
		}, "claude/spring@high codex/brook@medium codex/atlas@medium codex/reed@medium claude/spring@medium claude/spring@low", ""},
		{"a strict provider beats the effort", Selection{Provider: "codex", Effort: model.EffortHigh, EffortFallback: yes, Tier: model.High}, func(in *Input) {
			in.Logins[0].Models[1].Efforts = map[model.Effort]string{model.EffortMedium: "medium"}
		}, "codex/atlas@medium", ""},
		{"quality before effort", Selection{Tier: model.High, Effort: model.EffortHigh, EffortFallback: yes, TierFallback: yes, Provider: "codex"}, func(in *Input) {
			in.Logins[0].Models[1].Efforts = map[model.Effort]string{model.EffortHigh: "high", model.EffortMedium: "medium"}
			in.Logins[0].Models[0].Efforts = map[model.Effort]string{model.EffortHigh: "high"}
			in.Logins[0].Models = in.Logins[0].Models[:2]
		}, "codex/atlas@high codex/atlas@medium codex/brook@high", ""},

		{"provider fallback keeps the model", Selection{Provider: "codex", Model: "atlas", ProviderFallback: yes}, nil, "codex/atlas claude/atlas-v2", ""},
		{"model fallback keeps the provider", Selection{Provider: "codex", Model: "atlas", ModelFallback: yes}, nil, "codex/atlas codex/brook codex/reed", ""},
		{"both", Selection{Provider: "claude", Model: "atlas", ProviderFallback: yes, ModelFallback: yes}, nil, "claude/atlas-v2 codex/atlas claude/spring codex/brook codex/reed", ""},
		{"a raw pair and provider fallback", Selection{RawProvider: "codex", RawModel: "atlas", ProviderFallback: yes}, nil, "codex/atlas", ""},
		{"a raw pair and both", Selection{RawProvider: "codex", RawModel: "atlas", ProviderFallback: yes, ModelFallback: yes}, nil, "codex/atlas codex/brook codex/reed claude/atlas-v2 claude/spring", ""},

		{"no text invocation", Selection{Provider: "codex"}, func(in *Input) { in.Logins[0].Features = Features{Agent: true} }, "", KindUnsupportedCapability},
		{"another provider has it", Selection{}, func(in *Input) { in.Logins[0].Features = Features{Agent: true} }, "claude/spring claude/atlas-v2", ""},
		{"streaming", Selection{}, func(in *Input) { in.Need.Stream = true }, "", KindUnsupportedCapability},
		{"no list", Selection{Provider: "codex"}, func(in *Input) { in.Logins[0].Listed, in.Logins[0].Models = false, nil }, "", KindCatalogUnavailable},
		{"another provider has a list", Selection{}, func(in *Input) { in.Logins[0].Listed, in.Logins[0].Models = false, nil }, "claude/spring claude/atlas-v2", ""},
		{"signed out", Selection{Model: "brook"}, func(in *Input) { in.Logins[0].Usable = false }, "", KindLoginUnavailable},

		{"alias without permission", Selection{Provider: "claude"}, aliasOnly(true, false), "", KindNoEligibleRoute},
		{"alias", Selection{Provider: "claude"}, aliasOnly(true, true), "claude/spring-alias", ""},
		{"alias, evidence of today's models only", Selection{Provider: "claude"}, aliasOnly(false, true), "", KindUnsupportedCapability},
		{"alias and effort", Selection{Provider: "claude", Effort: model.EffortHigh}, aliasOnly(true, true), "", KindUnsupportedEffort},

		{"preferences only order", Selection{}, func(in *Input) {
			in.Settings = host(Settings{Provider: ptr("claude"), Tier: ptr(model.High)})
		}, "claude/atlas-v2 claude/spring codex/atlas codex/brook codex/reed", ""},
		{"a preferred model brings its provider", Selection{}, func(in *Input) {
			in.Settings = host(Settings{Model: ptr("spring")})
		}, "claude/spring claude/atlas-v2 codex/brook codex/atlas codex/reed", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := fixture()
			in.Selection = tt.sel
			if tt.change != nil {
				tt.change(&in)
			}
			p, err := New(in)
			if KindOf(err) != tt.kind {
				t.Fatalf("err = %v, want %q", err, tt.kind)
			}
			if got := routes(p); got != tt.want {
				t.Errorf("plan = %s\nwant   %s", got, tt.want)
			}
		})
	}
}

func aliasOnly(anyModel, permitted bool) func(*Input) {
	return func(in *Input) {
		l := &in.Logins[1]
		l.AliasOnly, l.Features.AnyModel = true, anyModel
		l.Models = l.Models[:1]
		l.Models[0].Aliases = []string{"other", "spring-alias"}
		if permitted {
			in.Permissions.Providers[1].Aliases = []string{"spring-alias"}
		}
	}
}

func TestRelaxationOrder(t *testing.T) {
	yes := ptr(true)
	in := fixture()
	in.Selection = Selection{Provider: "codex", Model: "atlas", Tier: model.High, Effort: model.EffortHigh, ProviderFallback: yes, ModelFallback: yes, EffortFallback: yes, TierFallback: yes}
	in.Logins[0].Models = append(in.Logins[0].Models, offer("apex", "apex", model.High, full...))
	p, err := New(in)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range p.Candidates[:6] {
		got = append(got, route(c))
	}
	want := "codex/atlas@high claude/atlas-v2@high codex/apex@high codex/atlas@medium claude/atlas-v2@medium codex/apex@medium"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %v\nwant %s", got, want)
	}
	if r := p.Candidates[3].Relaxed; r != (Relaxed{Effort: true}) {
		t.Errorf("relaxed = %+v", r)
	}
}

func TestLowerTiersAfterANamedModel(t *testing.T) {
	yes := ptr(true)
	for _, tt := range []struct {
		name     string
		sel      Selection
		noTier   bool
		wantLast string
	}{
		{"canonical", Selection{Provider: "codex", Model: "atlas", Tier: model.High}, false, "codex/reed"},
		{"raw", Selection{RawProvider: "codex", RawModel: "atlas", Tier: model.High}, false, "codex/reed"},
		{"tier fallback forbidden", Selection{Provider: "codex", Model: "atlas", Tier: model.High}, true, "claude/atlas-v2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := fixture()
			in.Permissions.ForbidTierFallback = tt.noTier
			in.Selection = tt.sel
			in.Selection.ProviderFallback, in.Selection.ModelFallback, in.Selection.TierFallback = yes, yes, yes
			p, err := New(in)
			if err != nil {
				t.Fatal(err)
			}
			want := "codex/atlas claude/atlas-v2"
			if !tt.noTier {
				want += " codex/brook claude/spring codex/reed"
			}
			if routes(p) != want {
				t.Errorf("got  %s\nwant %s", routes(p), want)
			}
			last := p.Candidates[len(p.Candidates)-1]
			if route(last) != tt.wantLast || last.Relaxed.Tier == tt.noTier {
				t.Errorf("last = %+v", last)
			}
		})
	}
	// Without leave to replace the model there is nothing in a lower tier.
	in := fixture()
	in.Selection = Selection{Model: "atlas", Tier: model.High, TierFallback: yes}
	if p, err := New(in); err != nil || routes(p) != "codex/atlas claude/atlas-v2" {
		t.Errorf("%s, %v", routes(p), err)
	}
}

func TestPermitsHiddenModels(t *testing.T) {
	perms := func(p ProviderPermission) Permissions {
		p.Name = "codex"
		return Permissions{Providers: []ProviderPermission{p}}
	}
	hidden := Candidate{Provider: "codex", Model: "m", Hidden: true}
	classified := Candidate{Provider: "codex", Model: "m", Canonical: "m", Hidden: true}
	open := Candidate{Provider: "codex", Model: "m", Canonical: "m"}
	for _, tt := range []struct {
		name string
		perm ProviderPermission
		c    Candidate
		want bool
	}{
		{"hidden, granted", ProviderPermission{Hidden: []string{"m"}}, hidden, true},
		{"hidden, withdrawn", ProviderPermission{}, hidden, false},
		{"hidden with a reviewed rule, withdrawn", ProviderPermission{}, classified, false},
		{"hidden is not covered by Models", ProviderPermission{Models: []string{"m"}}, classified, false},
		{"open", ProviderPermission{}, open, true},
		{"open, not in Models", ProviderPermission{Models: []string{"other"}}, open, false},
		{"open is not covered by Hidden", ProviderPermission{Models: []string{"other"}, Hidden: []string{"m"}}, open, false},
	} {
		if got := perms(tt.perm).Permits(tt.c); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

func TestLoginsStayWithTheirModels(t *testing.T) {
	in := fixture()
	in.Logins = append(in.Logins, login("codex", "x2", offer("brook", "brook", model.Medium)), login("codex", "x3", offer("atlas", "atlas", model.High)))
	in.Settings = host(Settings{TierEffort: map[model.Tier]model.Effort{model.Medium: model.EffortLow}})
	p, err := New(in)
	if err != nil {
		t.Fatal(err)
	}
	// x2's brook has no effort levels, so it runs with the CLI's own default.
	var got []string
	for _, c := range p.Candidates[:3] {
		ids := ""
		for _, l := range c.Logins {
			ids += "," + l.AccountID
		}
		got = append(got, route(c)+ids)
	}
	if s := strings.Join(got, " "); s != "codex/brook@low,x1 codex/brook,x2 codex/atlas,x1,x3" {
		t.Errorf("got %s", s)
	}
	if !p.Candidates[0].SameBlock(p.Candidates[2]) || p.Candidates[0].SameBlock(p.Candidates[4]) {
		t.Error("a block is one provider's candidates")
	}
}

func TestRotation(t *testing.T) {
	first := func(in Input, n int) string {
		var out []string
		for range n {
			p, err := New(in)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, p.Candidates[0].Provider)
		}
		return strings.Join(out, " ")
	}
	in := fixture()
	in.Rotation = &Rotation{}
	in.Settings = host(Settings{Distribution: &Distribution{Mode: RoundRobin}})
	if got := first(in, 4); got != "codex claude codex claude" {
		t.Errorf("round robin = %s", got)
	}
	in.Selection.Effort = model.EffortHigh
	in.Logins[0].Models[0].Efforts = nil // Codex would start with another tier now
	if got := first(in, 2); got != "codex codex" {
		t.Errorf("providers that differ took turns: %s", got)
	}
	in = fixture()
	in.Rotation = &Rotation{}
	in.Settings = host(Settings{Distribution: &Distribution{Mode: Weighted, Weights: map[string]int{"codex": 2, "claude": 1}}})
	if got := first(in, 6); strings.Count(got, "codex") != 4 || strings.Count(strings.Join(strings.Fields(got)[:3], " "), "claude") != 1 {
		t.Errorf("weighted = %s", got)
	}
	in.Settings = host(Settings{Distribution: &Distribution{Mode: RoundRobin}, Provider: ptr("codex")})
	if got := first(in, 2); got != "codex codex" {
		t.Errorf("a preferred provider took turns: %s", got)
	}
	in.Settings = host(Settings{Distribution: &Distribution{Mode: RoundRobin}})
	in.Permissions.Providers = in.Permissions.Providers[:1]
	if got := first(in, 2); got != "codex codex" {
		t.Errorf("disabled provider: %s", got)
	}
}

func TestCandidateQuotaGroup(t *testing.T) {
	in := fixture()
	in.Logins[0].Models[0].QuotaGroup = "g"
	p, err := New(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range p.Candidates {
		if want := map[bool]string{true: "g"}[c.Model == "brook"]; c.QuotaGroup != want {
			t.Errorf("%s: group = %q, want %q", route(c), c.QuotaGroup, want)
		}
	}
}
