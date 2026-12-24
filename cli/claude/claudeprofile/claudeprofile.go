// Package claudeprofile holds the built-in profiles of Anthropic's claude CLI. It is plain data with no
// dependency on the adapter, so that sandbox can check a run against it.
package claudeprofile

import "github.com/baby-hero-404/aicli/profile"

// All returns the profiles by ref. The result is built anew on every call, so a caller may keep
// and change it.
func All() map[string]profile.Profile {
	return map[string]profile.Profile{
		"claude_code": {
			CLI:         "claude",
			DisplayName: "Claude Code",
			Role:        profile.RoleAgent,
			Command:     "claude",
			// --output-format json is appended last (valid ordering per claude's headless
			// docs: `claude -p "..." --output-format json`) so a caller can extract
			// total_cost_usd/duration_ms/usage from the trailing JSON summary object claude
			// prints on exit.
			Args: []string{"--allowedTools", "Read,Edit,Write,Bash", "-p", profile.PromptFileInstruction, "--output-format", "json"},
			// "claude auth status" is read-only and prints a `"loggedIn": bool` JSON field. Signed
			// out it also exits 1 (2.1.348, 2.1.357), but the field is what
			// rules.DetectAuthInvalid reads: an exit code alone does not say why.
			AuthCheckCommand:   "claude auth status",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:claude",
			// Verified against the binary: with CLAUDE_CONFIG_DIR set, claude keeps .claude.json
			// inside that directory instead of at the root of HOME.
			StateDirs:  []string{".claude"},
			StateEnv:   map[string]string{"CLAUDE_CONFIG_DIR": ".claude"},
			StreamArgs: streamArgs(),
			// The file login of `claude auth login` (claude.ai account).
			CredentialFiles: []string{".claude/.credentials.json"},
			LoginCommand:    []string{"claude", "auth", "login"},
			SignInHosts:     []string{"claude.ai", "claude.com", "platform.claude.com"},
			// Unverified until Phase 0 gate 1 records them against a pinned binary.
			CredentialEnv: []string{"ANTHROPIC_API_KEY"},
			// Delivered in jobs on claude 2.1.348, 2.1.353 and 2.1.357 (see Evidence in cli/claude).
			OutputSchemaFlag: "--json-schema", OutputSchemaMode: "inline",
		},
		"claude_code_notools": {
			CLI:                "claude",
			DisplayName:        "Claude Code",
			Role:               profile.RoleText,
			Command:            "claude",
			NoTools:            true,
			Args:               []string{"--tools", "", "--safe-mode", "--strict-mcp-config", "-p", profile.PromptFileInstruction, "--output-format", "json"},
			AuthCheckCommand:   "claude auth status",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:claude",
			StateDirs:          []string{".claude"},
			StateEnv:           map[string]string{"CLAUDE_CONFIG_DIR": ".claude"},
			StreamArgs:         streamArgs(),
			CredentialFiles:    []string{".claude/.credentials.json"},
			LoginCommand:       []string{"claude", "auth", "login"},
			SignInHosts:        []string{"claude.ai", "claude.com", "platform.claude.com"},
			PinnedVersion:      "2.1.357",
			// Lockdown proven with verify-notools on claude 2.1.348 (2026-12-20), 2.1.353
			// (2026-12-19) and 2.1.357 (2026-12-24); run verify-notools again after each CLI upgrade.
			// Unverified until Phase 0 gate 1 records them against a pinned binary.
			CredentialEnv:    []string{"ANTHROPIC_API_KEY"},
			OutputSchemaFlag: "--json-schema", OutputSchemaMode: "inline",
			// Verified against the real binary (2026-10-31): claude prints nothing at all, not even
			// its own "system/init" line, until the first turn's bytes reach stdin — unlike agy.
			// run.Session.Ready() treats this profile's readiness as "the process is alive", not as
			// a line to wait for. Measured 5x: pre-spawning does not beat a one-shot run, so no caller enables
			// warming for this profile today — SessionArgs exists so it can be reused if that
			// changes, not because it is currently recommended.
			SessionArgs: []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config", "--tools", ""},
		},
	}
}

// streamArgs makes claude print NDJSON events; stream-json under -p requires --verbose.
func streamArgs() []string { return []string{"--output-format", "stream-json", "--verbose"} }
