package toolchain

// testSpecs mirrors the built-in tool specs (which live in cli/<vendor> and cannot be imported
// here without an import cycle).
func testSpecs() []ToolSpec {
	return []ToolSpec{
		{Name: "agy", Binary: "agy", Manifest: true, Env: map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "1"}},
		{Name: "claude", Binary: "claude", NPMPackage: "@anthropic-ai/claude-code", Postinstall: "install.cjs",
			Env: map[string]string{"DISABLE_AUTOUPDATER": "1"}},
		{Name: "codex", Binary: "codex", NPMPackage: "@openai/codex"},
	}
}
