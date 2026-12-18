package profile

import (
	"errors"
	"path"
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

func TestResumeArgs(t *testing.T) {
	tests := []struct {
		name, ref, session string
		want               []string
	}{
		{"claude", "claude_code", "s1", []string{"--resume", "s1"}},
		{"antigravity", "antigravity", "s1", []string{"--conversation", "s1"}},
		{"codex resume not supported yet", "openai_codex", "s1", nil},
		{"empty session", "claude_code", "", nil},
		{"unknown ref", "custom", "s1", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResumeArgs(tt.ref, tt.session)
			if strings.Join(got, " ") != strings.Join(tt.want, " ") {
				t.Errorf("ResumeArgs = %v, want %v", got, tt.want)
			}
		})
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
		"claude_code_notools": true, "openai_codex_notools": true, "antigravity_notools": true,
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

func TestStreamingArgs(t *testing.T) {
	prompt := promptFileInstruction
	tests := []struct {
		name    string
		ref     string
		args    []string
		want    []string
		wantErr bool
	}{
		{
			name: "antigravity: trailing pair replaced, -p keeps its value",
			ref:  "antigravity",
			args: []string{"--dangerously-skip-permissions", "-p", prompt, "--output-format", "json"},
			want: []string{"--dangerously-skip-permissions", "-p", prompt, "--output-format", "stream-json"},
		},
		{
			name: "antigravity_notools: leading pair replaced in place",
			ref:  "antigravity_notools",
			args: []string{"--disable-slash-commands", "--output-format", "json", "-p", prompt},
			want: []string{"--disable-slash-commands", "--output-format", "stream-json", "-p", prompt},
		},
		{
			name: "no pair: streaming flags appended after the prompt",
			ref:  "antigravity",
			args: []string{"-p", prompt},
			want: []string{"-p", prompt, "--output-format", "stream-json"},
		},
		{
			name: "dangling flag at the end is replaced, not duplicated",
			ref:  "antigravity",
			args: []string{"-p", prompt, "--output-format"},
			want: []string{"-p", prompt, "--output-format", "stream-json"},
		},
		{name: "claude has no stream args", ref: "claude_code", args: []string{"-p", prompt}, wantErr: true},
		{name: "unknown ref", ref: "nope", args: []string{"-p", prompt}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := slices.Clone(tt.args)
			got, err := StreamingArgs(tt.ref, tt.args)
			if tt.wantErr {
				if !errors.Is(err, ErrStreamingUnsupported) {
					t.Fatalf("err = %v, want ErrStreamingUnsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("StreamingArgs: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			if !slices.Equal(tt.args, in) {
				t.Errorf("input was modified: %q", tt.args)
			}
		})
	}
}

func TestStreamingArgs_BuiltinProfilesKeepPromptNextToDashP(t *testing.T) {
	for _, ref := range []string{"antigravity", "antigravity_notools"} {
		p, _ := Lookup(ref)
		got, err := StreamingArgs(ref, p.Args)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		i := slices.Index(got, "-p")
		if i < 0 || i+1 >= len(got) || got[i+1] != promptFileInstruction {
			t.Errorf("%s: -p must be immediately followed by the prompt instruction: %q", ref, got)
		}
		if !slices.Contains(got, "stream-json") || slices.Contains(got, "json") {
			t.Errorf("%s: output format not swapped: %q", ref, got)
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
		{"claude_code", nil},
		{"claude_code_notools", nil},
		{"antigravity", nil},
		{"antigravity_notools", nil},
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
