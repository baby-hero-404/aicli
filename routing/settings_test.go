package routing

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/baby-hero-404/aicli/model"
)

func TestResolvePrecedence(t *testing.T) {
	sources := []Source{SourceRequest, SourceConversation, SourcePersonal, SourceAdmin, SourceHost}
	names := []string{"a", "b", "c", "d", "e"}
	for i := range sources {
		var layers []Layer
		for j := i; j < len(sources); j++ {
			layers = append(layers, Layer{sources[j], Settings{Model: ptr(names[j])}})
		}
		e := Resolve(layers...)
		if *e.Settings.Model != names[i] || e.Origin[FieldModel] != sources[i] || e.Origin[FieldAutoTiers] != SourceLibrary {
			t.Errorf("%d layers: %s from %s", len(layers), *e.Settings.Model, e.Origin[FieldModel])
		}
	}
	e := Resolve(Layer{SourceAdmin, Settings{TierFallback: ptr(false)}}, Layer{SourceHost, Settings{TierFallback: ptr(true)}})
	if *e.Settings.TierFallback || e.Origin[FieldTierFallback] != SourceAdmin {
		t.Error("an explicit false was taken for a missing value")
	}
}

func TestDefaultEffort(t *testing.T) {
	levels := map[model.Effort]string{model.EffortLow: "l", model.EffortHigh: "h"}
	tier := func(e model.Effort) Settings {
		return Settings{TierEffort: map[model.Tier]model.Effort{model.High: e}}
	}
	one := func(e model.Effort) Settings {
		return Settings{ModelEffort: map[string]model.Effort{"atlas": e}}
	}
	both := tier(model.EffortHigh)
	both.ModelEffort = one(model.EffortLow).ModelEffort
	for _, tt := range []struct {
		name   string
		layers []Layer
		want   model.Effort
		from   Source
	}{
		{"none", nil, "", ""},
		{"tier", []Layer{{SourceHost, tier(model.EffortHigh)}}, model.EffortHigh, SourceHost},
		{"model beats tier in a layer", []Layer{{SourceHost, both}}, model.EffortLow, SourceHost},
		{"a higher layer beats a more specific one", []Layer{{SourceAdmin, tier(model.EffortHigh)}, {SourceHost, one(model.EffortLow)}}, model.EffortHigh, SourceAdmin},
		{"administrator's model", []Layer{{SourceAdmin, one(model.EffortLow)}, {SourceHost, tier(model.EffortHigh)}}, model.EffortLow, SourceAdmin},
		{"an unsupported level is skipped", []Layer{{SourceAdmin, one(model.EffortMax)}, {SourceHost, tier(model.EffortHigh)}}, model.EffortHigh, SourceHost},
	} {
		if got, from := Resolve(tt.layers...).DefaultEffort("atlas", model.High, levels); got != tt.want || from != tt.from {
			t.Errorf("%s: %q from %q, want %q from %q", tt.name, got, from, tt.want, tt.from)
		}
	}
}

// A personal default of Claude, spring (medium) and high effort meets a request for high quality.
func TestIncompatiblePreferenceIsDroppedAlone(t *testing.T) {
	in := fixture()
	in.Selection = Selection{Tier: model.High}
	in.Settings = Resolve(Layer{SourcePersonal, Settings{Provider: ptr("claude"), Model: ptr("spring"), Effort: ptr(model.EffortHigh)}})
	p, err := New(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := route(p.Candidates[0]); got != "claude/atlas-v2@high" || !slices.Equal(p.Dropped, []Field{FieldModel}) {
		t.Errorf("first = %s, dropped = %v", got, p.Dropped)
	}
}

func TestPatch(t *testing.T) {
	base := Settings{Provider: ptr("codex"), TierFallback: ptr(false)}
	got, err := Patch{Set: Settings{Tier: ptr(model.High)}, Reset: []Field{FieldProvider}}.Apply(base)
	if err != nil || !slices.Equal(got.Set(), []Field{FieldTier, FieldTierFallback}) || *base.Provider != "codex" {
		t.Errorf("got %v, %v", got.Set(), err)
	}
	for name, p := range map[string]Patch{
		"unknown":       {Reset: []Field{"exec"}},
		"set and reset": {Set: Settings{Tier: ptr(model.High)}, Reset: []Field{FieldTier}},
		"twice":         {Reset: []Field{FieldTier, FieldTier}},
	} {
		if _, err := p.Apply(base); KindOf(err) != KindInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidate(t *testing.T) {
	perms := fixture().Permissions
	if err := (Settings{
		Provider: ptr("claude"), ProviderOrder: []string{"claude", "codex"}, AutoTiers: []model.Tier{model.High},
		Distribution: &Distribution{Mode: Weighted, Weights: map[string]int{"codex": 2, "claude": 1}}, ModelPriority: map[string]int{"codex/a/b": 1},
	}).Validate(perms); err != nil {
		t.Error(err)
	}
	for name, s := range map[string]Settings{
		"provider":         {Provider: ptr("agy")},
		"model":            {Model: ptr("--x")},
		"tier":             {Tier: ptr(model.Tier("best"))},
		"effort":           {Effort: ptr(model.Effort("ultra"))},
		"repeated order":   {ProviderOrder: []string{"codex", "codex"}},
		"empty order":      {ProviderOrder: []string{}},
		"unknown order":    {ProviderOrder: []string{"agy"}},
		"repeated tier":    {AutoTiers: []model.Tier{model.Low, model.Low}},
		"mode":             {Distribution: &Distribution{Mode: "random"}},
		"no weights":       {Distribution: &Distribution{Mode: Weighted}},
		"zero weight":      {Distribution: &Distribution{Mode: Weighted, Weights: map[string]int{"codex": 0}}},
		"negative weight":  {Distribution: &Distribution{Mode: Weighted, Weights: map[string]int{"codex": -1}}},
		"unused weights":   {Distribution: &Distribution{Mode: Fixed, Weights: map[string]int{"codex": 1}}},
		"priority":         {ModelPriority: map[string]int{"codex": 1}},
		"effort of a tier": {TierEffort: map[model.Tier]model.Effort{"best": model.EffortLow}},
	} {
		if err := s.Validate(perms); KindOf(err) != KindInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPreferencesPermission(t *testing.T) {
	p := fixture().Permissions
	if err := p.CheckPreferences(Patch{Set: Settings{Provider: ptr("codex"), Effort: ptr(model.EffortLow)}, Reset: []Field{FieldTier}}); err != nil {
		t.Error(err)
	}
	fallbacks := []Field{FieldProviderFallback, FieldTierFallback, FieldEffortFallback, FieldAutoSwitch, FieldProviderOrder}
	for _, f := range fallbacks {
		if err := p.CheckPreferences(Patch{Reset: []Field{f}}); KindOf(err) != KindForbidden {
			t.Errorf("%s: %v", f, err)
		}
	}
	p.Preferences = []Field{FieldTierFallback}
	for _, f := range fallbacks {
		if err := p.CheckPreferences(Patch{Reset: []Field{f}}); (err == nil) != (f == FieldTierFallback) {
			t.Errorf("only one granted, %s: %v", f, err)
		}
	}
}

func TestEveryFieldIsHandled(t *testing.T) {
	if n := reflect.TypeFor[Settings]().NumField(); n != len(Fields()) {
		t.Errorf("Settings has %d fields and fieldOps %d", n, len(Fields()))
	}
}

func TestKindOf(t *testing.T) {
	if KindOf(nil) != "" || KindOf(errors.New("x")) != KindInternal || KindOf(errors.Join(errors.New("x"), Fail(KindBusy, ""))) != KindBusy {
		t.Error("KindOf")
	}
	if slices.Contains(Kinds(), "") || hasRepeat(Kinds()) || len(Kinds()) != 26 {
		t.Errorf("%d kinds", len(Kinds()))
	}
}
