package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProtectedEnvName(t *testing.T) {
	stateEnv := map[string]string{"CLAUDE_CONFIG_DIR": ".claude"}
	protected := []string{"HOME", "PATH", "USER", "TMPDIR", "PWD", "BASH_ENV", "ENV", "CODEX_HOME", "SHELL", "IFS",
		"AICLI_CONTEXT_DIR", "AICLI_X", "LD_PRELOAD", "LD_LIBRARY_PATH", "CLAUDE_CONFIG_DIR"}
	for _, n := range protected {
		if !ProtectedEnvName(n, stateEnv) {
			t.Errorf("%s must be protected", n)
		}
	}
	for _, n := range []string{"FOO", "CI", "LANG", "TZ", "ANTHROPIC_API_KEY", "LDX", "MY_AICLI_X"} {
		if ProtectedEnvName(n, stateEnv) {
			t.Errorf("%s must not be protected", n)
		}
	}
	if ProtectedEnvName("CLAUDE_CONFIG_DIR", nil) {
		t.Error("a StateEnv key is protected only for the profile that declares it")
	}
}

func TestValidateTargets(t *testing.T) {
	tests := []struct {
		name    string
		req     CommandRequest
		wantErr bool
	}{
		{"nothing", CommandRequest{}, false},
		{"session mount inside HOME", CommandRequest{SessionMounts: map[string]string{"/home/agent/.claude": "/s"}}, false},
		{"toolchain mounts", CommandRequest{ReadOnlyMounts: map[string]string{
			"/opt/aicli/tools/agy": "/t/agy", ToolsProfileTarget: "/t/profile.sh"}}, false},
		{"read-only mount of the container root", CommandRequest{ReadOnlyMounts: map[string]string{"/": "/s"}}, true},
		{"session mount at /workspace", CommandRequest{SessionMounts: map[string]string{"/workspace": "/s"}}, true},
		{"read-only mount inside /workspace", CommandRequest{ReadOnlyMounts: map[string]string{"/workspace/skills": "/s"}}, true},
		{"read-only mount at the state dir", CommandRequest{ReadOnlyMounts: map[string]string{StateDir: "/s"}}, true},
		{"read-only mount inside the state dir", CommandRequest{ReadOnlyMounts: map[string]string{StateDir + "/x": "/s"}}, true},
		{"cache mount over the logs dir", CommandRequest{ExtraCacheMounts: map[string]string{LogsContainerDir: "/s"}}, true},
		{"read-only mount that covers /workspace", CommandRequest{ReadOnlyMounts: map[string]string{"/": "/s"}}, true},
		{"mount that covers the state dir", CommandRequest{ReadOnlyMounts: map[string]string{"/run": "/s"}}, true},
		{"mount replacing HOME", CommandRequest{ReadOnlyMounts: map[string]string{HomeDir: "/s"}}, true},
		{"mount covering HOME", CommandRequest{ReadOnlyMounts: map[string]string{"/home": "/s"}}, true},
		{"session mount in the toolchain namespace", CommandRequest{SessionMounts: map[string]string{"/opt/aicli/tools/x": "/s"}}, true},
		{"cache mount covering the toolchain root", CommandRequest{ExtraCacheMounts: map[string]string{"/opt/aicli": "/s"}}, true},
		{"same target as session and read-only mount", CommandRequest{
			SessionMounts: map[string]string{"/home/agent/.x": "/s"}, ReadOnlyMounts: map[string]string{"/home/agent/.x": "/r"}}, true},
		{"credential inside a session mount is fine", CommandRequest{
			SessionMounts:   map[string]string{"/home/agent/.claude": "/s"},
			CredentialFiles: map[string]string{"/home/agent/.claude/.credentials.json": "x"}}, false},
		{"credential inside a read-only mount", CommandRequest{
			ReadOnlyMounts:  map[string]string{"/home/agent/.skills": "/r"},
			CredentialFiles: map[string]string{"/home/agent/.skills/token": "x"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateTargets(tt.req); (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateState(t *testing.T) {
	tests := []struct {
		name    string
		req     CommandRequest
		wantErr bool
	}{
		{"none", CommandRequest{}, false},
		{"absolute state dir", CommandRequest{StateDir: "/var/tmp/s"}, false},
		{"relative state dir", CommandRequest{StateDir: "s"}, true},
		{"writable without a state dir", CommandRequest{StateWritable: true}, true},
		{"writable with one", CommandRequest{StateDir: "/var/tmp/s", StateWritable: true}, false},
		{"clean work dir", CommandRequest{WorkDir: "/workspace/sub"}, false},
		{"relative work dir", CommandRequest{WorkDir: "sub"}, true},
		{"unclean work dir", CommandRequest{WorkDir: "/workspace/../etc"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateState(tt.req); (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestCheckUserReadOnlyMount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	outside := t.TempDir() // another temp dir, not under home
	file := filepath.Join(outside, "SKILL.md")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(outside, "to-home")
	if err := os.Symlink(home, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inside := filepath.Join(home, "skills")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	colon := filepath.Join(outside, "a:b")
	if err := os.Mkdir(colon, 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		host, target string
		reserved     []string
		wantErr      bool
	}{
		{"a file outside HOME", file, "/opt/skill/SKILL.md", nil, false},
		{"a directory outside HOME", outside, "/opt/skill", nil, false},
		{"a target inside the sandbox HOME", outside, "/home/agent/.claude/skills", nil, false},
		{"relative host path", "rel/dir", "/opt/x", nil, true},
		{"unclean host path", outside + "/../" + filepath.Base(outside), "/opt/x", nil, true},
		{"missing host path", filepath.Join(outside, "nope"), "/opt/x", nil, true},
		{"host path with a colon", colon, "/opt/x", nil, true},
		{"HOME itself", home, "/opt/x", nil, true},
		{"an ancestor of HOME", filepath.Dir(home), "/opt/x", nil, true},
		{"the filesystem root", "/", "/opt/x", nil, true},
		{"a directory inside HOME", inside, "/opt/x", nil, true},
		{"a symlink to HOME", link, "/opt/x", nil, true},
		{"relative target", outside, "opt/x", nil, true},
		{"unclean target", outside, "/opt/../x", nil, true},
		{"target /", outside, "/", nil, true},
		{"target /workspace", outside, "/workspace", nil, true},
		{"target inside /workspace", outside, "/workspace/skills", nil, true},
		{"target at the state dir", outside, StateDir, nil, true},
		{"target inside the state dir", outside, StateDir + "/x", nil, true},
		{"target at the logs dir", outside, LogsContainerDir, nil, true},
		{"target at the sandbox HOME", outside, HomeDir, nil, true},
		{"target covering the sandbox HOME", outside, "/home", nil, true},
		{"target in the toolchain namespace", outside, "/opt/aicli/tools/codex", nil, true},
		{"target at the toolchain profile script", file, ToolsProfileTarget, nil, true},
		{"target equal to a caller-reserved path", outside, "/home/agent/.codex/auth.json", []string{"/home/agent/.codex/auth.json"}, true},
		{"target inside a caller-reserved path", outside, "/home/agent/.codex/x", []string{"/home/agent/.codex"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckUserReadOnlyMount(tt.host, tt.target, tt.reserved); (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateRequest_CredentialEnv(t *testing.T) {
	ok := CommandRequest{Command: []string{"codex"}, Profile: "openai_codex", CredentialEnv: map[string]string{"CODEX_API_KEY": "k-123"}}
	if err := ValidateRequest(ok, NetworkModeBridge); err != nil {
		t.Fatalf("a profile's own credential variable with network on: %v", err)
	}
	tests := map[string]func(*CommandRequest){
		"no profile":              func(r *CommandRequest) { r.Profile = "" },
		"unknown profile":         func(r *CommandRequest) { r.Profile = "nope" },
		"name not in the profile": func(r *CommandRequest) { r.CredentialEnv = map[string]string{"OPENAI_API_KEY": "x"} },
		"protected name":          func(r *CommandRequest) { r.CredentialEnv = map[string]string{"BASH_ENV": "x"} },
		"another profile's name":  func(r *CommandRequest) { r.CredentialEnv = map[string]string{"ANTHROPIC_API_KEY": "x"} },
		"empty value":             func(r *CommandRequest) { r.CredentialEnv = map[string]string{"CODEX_API_KEY": ""} },
		"invalid name":            func(r *CommandRequest) { r.CredentialEnv = map[string]string{"A=B": "x"} },
		"also in Env":             func(r *CommandRequest) { r.Env = map[string]string{"CODEX_API_KEY": "y"} },
		"also in SecretEnv":       func(r *CommandRequest) { r.SecretEnv = map[string]string{"CODEX_API_KEY": "y"} },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			req := ok
			req.CredentialEnv = map[string]string{"CODEX_API_KEY": "k-123"}
			mutate(&req)
			if err := ValidateRequest(req, NetworkModeBridge); err == nil {
				t.Error("accepted")
			}
		})
	}
	// SecretEnv with network on stays refused, exactly as before.
	req := CommandRequest{Command: []string{"x"}, SecretEnv: map[string]string{"S": "v"}}
	if err := ValidateRequest(req, NetworkModeBridge); err == nil {
		t.Error("SecretEnv with network egress must stay refused")
	}
	if got := ok.MergedEnv()["CODEX_API_KEY"]; got != "k-123" {
		t.Errorf("MergedEnv = %v", ok.MergedEnv())
	}
}
