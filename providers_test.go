package aicli

import (
	"slices"
	"testing"
)

func TestBuiltinProviders(t *testing.T) {
	want := []Provider{
		{Name: "claude", Text: "claude_code_notools", Agent: "claude_code"},
		{Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"},
		{Name: "agy", Agent: "antigravity"}, // its text profile is not proven free of tools
	}
	got := BuiltinProviders()
	if !slices.Equal(got, want) {
		t.Errorf("BuiltinProviders = %+v, want %+v", got, want)
	}
	got[0].Name = "changed"
	if BuiltinProviders()[0].Name != "claude" {
		t.Error("the result is shared between callers")
	}
}
