package profile

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLookup_KnownKey(t *testing.T) {
	p, ok := Lookup("claude_code")
	if !ok {
		t.Fatal("expected claude_code to be known")
	}
	if p.Command != "claude" {
		t.Errorf("Command = %q, want %q", p.Command, "claude")
	}
	if len(p.StateDirs) != 1 || p.StateDirs[0] != ".claude" {
		t.Errorf("StateDirs = %v, want [.claude]", p.StateDirs)
	}
}

// TestLookup_Antigravity_PBeforePromptArg guards the fix for a
// confirmed bug: agy's flag parser is Go stdlib `flag`, where -p is a value
// flag — whatever token immediately follows -p becomes its value. A boolean
// flag placed after -p (e.g. --dangerously-skip-permissions) gets consumed
// as the prompt text instead of the actual instruction, confirmed from a
// real run's captured output (see docs/guides/antigravity-cli-headless.md
// and profile.go's antigravity comment). Boolean flags must precede -p.
func TestLookup_Antigravity_PBeforePromptArg(t *testing.T) {
	p, ok := Lookup("antigravity")
	if !ok {
		t.Fatal("expected antigravity to be known")
	}
	if p.Command != "agy" {
		t.Errorf("Command = %q, want %q (the real headless CLI binary)", p.Command, "agy")
	}
	pIdx := -1
	for i, a := range p.Args {
		if a == "-p" {
			pIdx = i
		}
	}
	if pIdx == -1 {
		t.Fatalf("Args %v: expected a -p flag", p.Args)
	}
	if pIdx+1 >= len(p.Args) || strings.HasPrefix(p.Args[pIdx+1], "-") {
		t.Errorf("Args %v: the token immediately after -p must be the prompt text, not another flag", p.Args)
	}
}

func TestLookup_UnknownKey(t *testing.T) {
	_, ok := Lookup("not_real")
	if ok {
		t.Fatal("expected not_real to be unknown")
	}
}

func TestLookup_ReturnsIndependentCopy(t *testing.T) {
	p, _ := Lookup("claude_code")
	p.Args[0] = "mutated"
	p.Args = append(p.Args, "extra")

	again, _ := Lookup("claude_code")
	if again.Args[0] == "mutated" || len(again.Args) == len(p.Args) {
		t.Errorf("registry was modified through a Lookup result: %v", again.Args)
	}
}

func TestList_ReturnsIndependentCopy(t *testing.T) {
	all := List()
	if len(all) != len(profiles) {
		t.Fatalf("List() has %d entries, want %d", len(all), len(profiles))
	}
	delete(all, "claude_code")
	all["openai_codex"].Args[0] = "mutated"

	if _, ok := Lookup("claude_code"); !ok {
		t.Error("deleting from List() result removed a registry entry")
	}
	if p, _ := Lookup("openai_codex"); p.Args[0] == "mutated" {
		t.Error("mutating a List() result changed the registry")
	}
}

func TestLookup_Unknown(t *testing.T) {
	if _, ok := Lookup("nope"); ok {
		t.Error("unknown key must not be found")
	}
}

func TestProfiles_StateLayout(t *testing.T) {
	tests := []struct {
		ref     string
		dirs    []string
		wantEnv map[string]string
	}{
		{"claude_code", []string{".claude"}, map[string]string{"CLAUDE_CONFIG_DIR": "/home/agent/.claude"}},
		{"openai_codex", []string{".codex"}, nil},
		{"openai_codex_notools", []string{".codex"}, nil},
		{"antigravity", []string{".gemini"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			p, ok := Lookup(tt.ref)
			if !ok {
				t.Fatal("unknown profile")
			}
			if strings.Join(p.StateDirs, ",") != strings.Join(tt.dirs, ",") {
				t.Errorf("StateDirs = %v, want %v", p.StateDirs, tt.dirs)
			}
			env := p.Env("/home/agent")
			if len(env) != len(tt.wantEnv) {
				t.Fatalf("Env = %v, want %v", env, tt.wantEnv)
			}
			for k, v := range tt.wantEnv {
				if env[k] != v {
					t.Errorf("Env[%s] = %q, want %q", k, env[k], v)
				}
			}
			// Every StateEnv target must be one of the StateDirs, or state would land outside
			// the mounted per-account directory.
			for _, rel := range p.StateEnv {
				found := false
				for _, d := range p.StateDirs {
					if rel == d {
						found = true
					}
				}
				if !found {
					t.Errorf("StateEnv target %q is not a StateDir", rel)
				}
			}
		})
	}
}

func TestLookup_StateFieldsAreCopies(t *testing.T) {
	p, _ := Lookup("claude_code")
	p.StateDirs[0] = "mutated"
	p.StateEnv["CLAUDE_CONFIG_DIR"] = "mutated"
	again, _ := Lookup("claude_code")
	if again.StateDirs[0] != ".claude" || again.StateEnv["CLAUDE_CONFIG_DIR"] != ".claude" {
		t.Error("registry state fields were modified through a Lookup result")
	}
}

func TestProfiles_AuthCheckIsReal(t *testing.T) {
	// A version command always succeeds, so it can never detect a logged-out account.
	for ref, p := range List() {
		if strings.Contains(p.AuthCheckCommand, "--version") {
			t.Errorf("%s: AuthCheckCommand %q does not verify login", ref, p.AuthCheckCommand)
		}
	}
}

func TestProfiles_NoTools(t *testing.T) {
	claudeNoTools, ok := Lookup("claude_code_notools")
	if !ok {
		t.Fatal("claude_code_notools profile must exist")
	}
	hasEmptyTools := false
	for i, arg := range claudeNoTools.Args {
		if arg == "--tools" && i+1 < len(claudeNoTools.Args) && claudeNoTools.Args[i+1] == "" {
			hasEmptyTools = true
			break
		}
	}
	if !hasEmptyTools {
		t.Errorf("claude_code_notools must pass --tools \"\" to disable all tools, got args: %v", claudeNoTools.Args)
	}

	agyNoTools, ok := Lookup("antigravity_notools")
	if !ok {
		t.Fatal("antigravity_notools profile must exist")
	}
	for _, arg := range agyNoTools.Args {
		if strings.Contains(arg, "dangerously-skip-permissions") {
			t.Errorf("antigravity_notools must not grant permission bypass for tools: %v", agyNoTools.Args)
		}
	}
	hasDisableSlash := false
	for _, arg := range agyNoTools.Args {
		if arg == "--disable-slash-commands" {
			hasDisableSlash = true
		}
	}
	if !hasDisableSlash {
		t.Errorf("antigravity_notools must pass --disable-slash-commands: %v", agyNoTools.Args)
	}
}

// NoTools gates what a runtime without isolation will run, so it must be set exactly for the
// profiles whose arguments disable tools, and never for one that grants tools or a bypass.
func TestProfiles_NoToolsMarker(t *testing.T) {
	want := map[string]bool{
		"claude_code": false, "openai_codex": false, "antigravity": false,
		"claude_code_notools": true, "openai_codex_notools": true,
		// Not proven to disable every tool and MCP server on a pinned binary, so not host-eligible.
		"antigravity_notools": false,
	}
	profiles := List()
	for ref, noTools := range want {
		p, ok := profiles[ref]
		if !ok {
			t.Fatalf("profile %s missing", ref)
		}
		if p.NoTools != noTools {
			t.Errorf("%s: NoTools = %v, want %v", ref, p.NoTools, noTools)
		}
	}
	for ref, p := range profiles {
		if _, known := want[ref]; !known {
			t.Errorf("profile %s is not covered by this test: decide its NoTools value", ref)
		}
		if !p.NoTools {
			continue
		}
		for _, arg := range p.Args {
			for _, bad := range []string{"--allowedTools", "--dangerously-skip-permissions", "--full-auto"} {
				if arg == bad {
					t.Errorf("%s is NoTools but passes %s", ref, bad)
				}
			}
		}
	}
}

func TestLookup_StreamArgsAreCopies(t *testing.T) {
	p, _ := Lookup("antigravity")
	if len(p.StreamArgs) == 0 {
		t.Fatal("antigravity should stream")
	}
	p.StreamArgs[1] = "mutated"
	again, _ := Lookup("antigravity")
	if again.StreamArgs[1] != "stream-json" {
		t.Errorf("registry StreamArgs was mutated: %q", again.StreamArgs)
	}
}

func TestProfiles_CredentialFiles(t *testing.T) {
	tests := []struct {
		ref  string
		want []string
	}{
		{"openai_codex", []string{".codex/auth.json"}},
		{"openai_codex_notools", []string{".codex/auth.json"}},
		{"claude_code", []string{".claude/.credentials.json"}},
		{"claude_code_notools", []string{".claude/.credentials.json"}},
		{"antigravity", []string{".gemini/antigravity-cli/antigravity-oauth-token"}},
		{"antigravity_notools", []string{".gemini/antigravity-cli/antigravity-oauth-token"}},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			p, ok := Lookup(tc.ref)
			if !ok {
				t.Fatalf("%s is not a built-in profile", tc.ref)
			}
			if !slices.Equal(p.CredentialFiles, tc.want) {
				t.Errorf("CredentialFiles = %v, want %v", p.CredentialFiles, tc.want)
			}
		})
	}
}

// Every credential file must be a clean relative path that stays inside one of the profile's
// StateDirs, so a caller that reads them never leaves the CLI's own state directory.
func TestProfiles_CredentialFilesStayInStateDirs(t *testing.T) {
	for ref, p := range List() {
		for _, f := range p.CredentialFiles {
			if path.IsAbs(f) || path.Clean(f) != f || f == ".." || strings.HasPrefix(f, "../") {
				t.Errorf("%s: credential file %q is not a clean relative path", ref, f)
				continue
			}
			inside := false
			for _, d := range p.StateDirs {
				if strings.HasPrefix(f, d+"/") {
					inside = true
				}
			}
			if !inside {
				t.Errorf("%s: credential file %q is outside StateDirs %v", ref, f, p.StateDirs)
			}
		}
	}
}

func TestLookup_CredentialFilesAreCopies(t *testing.T) {
	p, _ := Lookup("openai_codex")
	p.CredentialFiles[0] = "mutated"
	_ = append(p.CredentialFiles, "extra")
	again, _ := Lookup("openai_codex")
	if !slices.Equal(again.CredentialFiles, []string{".codex/auth.json"}) {
		t.Errorf("registry credential files were modified through a Lookup result: %v", again.CredentialFiles)
	}
	listed := List()["openai_codex"]
	listed.CredentialFiles[0] = "mutated"
	if again2, _ := Lookup("openai_codex"); again2.CredentialFiles[0] != ".codex/auth.json" {
		t.Error("registry credential files were modified through a List result")
	}
}

func TestReadCredentials(t *testing.T) {
	p, _ := Lookup("openai_codex")
	dir := t.TempDir()
	if _, err := p.ReadCredentials(dir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("missing file err = %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(dir, ".codex", "auth.json")
	if err := os.WriteFile(login, []byte(`{"k":"v"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := p.ReadCredentials(dir)
	if err != nil || string(got[".codex/auth.json"]) != `{"k":"v"}` || len(got) != 1 {
		t.Fatalf("got = %v, err = %v", got, err)
	}

	other := filepath.Join(t.TempDir(), "real")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(linked, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(linked, ".codex", "auth.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadCredentials(linked); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("symlink err = %v", err)
	}

	big := t.TempDir()
	if err := os.MkdirAll(filepath.Join(big, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(big, ".codex", "auth.json"), make([]byte, maxCredentialBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ReadCredentials(big); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("oversized err = %v", err)
	}
	if _, err := (Profile{}).ReadCredentials(dir); err == nil {
		t.Error("a profile without login files read something")
	}
}

func TestProfiles_LoginCommand(t *testing.T) {
	for ref, p := range List() {
		if len(p.LoginCommand) > 0 && p.LoginCommand[0] != p.Command {
			t.Errorf("%s: login command %v does not start with the CLI %q", ref, p.LoginCommand, p.Command)
		}
		if len(p.LoginCommand) > 0 && len(p.CredentialFiles) == 0 {
			t.Errorf("%s: a login command without login files to read back", ref)
		}
	}
	p, _ := Lookup("openai_codex")
	if len(p.LoginCommand) == 0 {
		t.Fatal("openai_codex has no login command")
	}
	p.LoginCommand[0] = "changed"
	if q, _ := Lookup("openai_codex"); q.LoginCommand[0] == "changed" {
		t.Error("LoginCommand is shared between lookups")
	}
	if ag, _ := Lookup("antigravity"); len(ag.LoginCommand) != 0 {
		t.Error("antigravity has no login aicli can drive")
	}
}
