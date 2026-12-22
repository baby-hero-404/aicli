package model

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestScales(t *testing.T) {
	if got := Efforts(); !slices.IsSortedFunc(got, func(a, b Effort) int { return a.Rank() - b.Rank() }) || len(got) != 5 {
		t.Errorf("Efforts = %v", got)
	}
	for _, vendorOnly := range []Effort{"none", "ultra", "persistent", "", "HIGH"} {
		if vendorOnly.Valid() {
			t.Errorf("%q must not be on the canonical scale", vendorOnly)
		}
	}
	if !High.Valid() || Tier("best").Valid() || Tier("").Valid() {
		t.Error("tier validity")
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		"gpt-6.3-astra": true, "claude-opus-5-5[1m]": true, "vendor/model:x": true,
		"": false, "-m": false, "a b": false, "a\nb": false, "a;b": false, strings.Repeat("a", 101): false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %v", id, !want)
		}
	}
}

func TestSupplementFillsOnlyWhatIsMissing(t *testing.T) {
	meta := Entry{Efforts: Observe([]string{"high"}), DefaultEffort: Observe("high"), ContextWindow: Observe(int64(1000))}
	tests := []struct {
		name   string
		in     Fact[[]string]
		want   []string
		origin Origin
	}{
		{"missing", Fact[[]string]{}, []string{"high"}, Verified},
		{"present", Observe([]string{"low"}), []string{"low"}, Observed},
		{"explicitly empty", Observe([]string{}), []string{}, Observed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Entry{ID: "m", Efforts: tt.in}.Supplement(meta)
			if !slices.Equal(got.Efforts.Value, tt.want) || got.Efforts.Origin != tt.origin {
				t.Errorf("efforts = %+v", got.Efforts)
			}
			if got.ContextWindow.Origin != Verified || got.InputTypes.Known() {
				t.Errorf("context %+v, input types %+v", got.ContextWindow, got.InputTypes)
			}
		})
	}
}

func TestListingValidate(t *testing.T) {
	tests := []struct {
		name   string
		models []Entry
		ok     bool
	}{
		{"empty", nil, true},
		{"good", []Entry{{ID: "a", Name: "Model Á", Aliases: []string{"x"}}, {ID: "b"}}, true},
		{"repeated model", []Entry{{ID: "a"}, {ID: "a"}}, false},
		{"alias of two models", []Entry{{ID: "a", Aliases: []string{"x"}}, {ID: "b", Aliases: []string{"x"}}}, false},
		{"flag as ID", []Entry{{ID: "--model"}}, false},
		{"control character in a name", []Entry{{ID: "a", Name: "x\x1b[31m"}}, false},
		{"right-to-left override in a name", []Entry{{ID: "a", Name: "x\u202ey"}}, false},
		{"repeated effort", []Entry{{ID: "a", Efforts: Observe([]string{"low", "low"})}}, false},
		{"empty effort", []Entry{{ID: "a", Efforts: Observe([]string{""})}}, false},
		{"empty default effort", []Entry{{ID: "a", DefaultEffort: Observe("")}}, false},
		{"negative context", []Entry{{ID: "a", ContextWindow: Observe(int64(-1))}}, false},
		{"too many", make([]Entry, MaxModels+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Listing{Source: SourceUnknown, Models: tt.models}.Validate()
			if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
				t.Errorf("err = %v", err)
			}
		})
	}
	if err := (Listing{Source: "guess"}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown source: %v", err)
	}
}

func TestRules(t *testing.T) {
	brook := Rule{CLI: "codex", ID: "brook-1", Class: Class{Canonical: "brook", Tier: Medium}}
	tests := []struct {
		name  string
		rules []Rule
		ok    bool
	}{
		{"none", nil, true},
		{"one canonical model on two CLIs", []Rule{brook, {CLI: "claude", ID: "brook-2", Class: Class{Canonical: "brook", Tier: Medium}}}, true},
		{"incompatible models under one name", []Rule{brook, {CLI: "claude", ID: "brook-2", Class: Class{Canonical: "brook", Tier: High}}}, false},
		{"two rules for one model", []Rule{brook, brook}, false},
		{"unknown tier", []Rule{{CLI: "codex", ID: "a", Class: Class{Canonical: "a", Tier: "best"}}}, false},
		{"bad spelling", []Rule{{CLI: "codex", ID: "-a", Class: Class{Canonical: "a", Tier: Low}}}, false},
		{"no canonical name", []Rule{{CLI: "codex", ID: "a", Class: Class{Tier: Low}}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewRules(tt.rules...); (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
				t.Errorf("err = %v", err)
			}
		})
	}

	base, err := NewRules(brook)
	if err != nil {
		t.Fatal(err)
	}
	host := brook
	host.Tier = High
	next, err := base.With(host)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := next.Classify("codex", "brook-1"); !ok || c.Tier != High {
		t.Errorf("override: %+v, %v", c, ok)
	}
	if c, _ := base.Classify("codex", "brook-1"); c.Tier != Medium {
		t.Error("With changed its receiver")
	}
	for _, miss := range [][2]string{{"claude", "brook-1"}, {"codex", "brook"}, {"codex", "brook-10"}, {"codex", "Brook-1"}} {
		if _, ok := next.Classify(miss[0], miss[1]); ok {
			t.Errorf("%v must not match", miss)
		}
	}
	if len(next.List()) != 1 {
		t.Errorf("List = %v", next.List())
	}
}
