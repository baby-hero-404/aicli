package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCredentials(t *testing.T) {
	p := Profile{CredentialFiles: []string{".codex/auth.json"}}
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

func TestClone_IsIndependent(t *testing.T) {
	p := Profile{
		Args: []string{"a"}, StreamArgs: []string{"a"}, SessionArgs: []string{"a"}, StateDirs: []string{"a"},
		CredentialFiles: []string{"a"}, CredentialEnv: []string{"a"}, LoginCommand: []string{"a"}, RemoteLoginCommand: []string{"a"}, SignInHosts: []string{"a"},
		StateEnv: map[string]string{"K": "a"}, CredentialAliases: map[string]string{"K": "a"}, CredentialMarkers: map[string]string{"K": "a"},
	}
	c := p.Clone()
	for _, s := range [][]string{c.Args, c.StreamArgs, c.SessionArgs, c.StateDirs, c.CredentialFiles, c.CredentialEnv, c.LoginCommand, c.RemoteLoginCommand, c.SignInHosts} {
		s[0] = "changed"
	}
	c.StateEnv["K"] = "changed"
	c.CredentialAliases["K"] = "changed"
	c.CredentialMarkers["K"] = "changed"
	for name, s := range map[string][]string{
		"Args": p.Args, "StreamArgs": p.StreamArgs, "SessionArgs": p.SessionArgs, "StateDirs": p.StateDirs,
		"CredentialFiles": p.CredentialFiles, "CredentialEnv": p.CredentialEnv, "LoginCommand": p.LoginCommand, "RemoteLoginCommand": p.RemoteLoginCommand,
		"SignInHosts": p.SignInHosts,
	} {
		if s[0] != "a" {
			t.Errorf("%s is shared with the clone", name)
		}
	}
	if p.StateEnv["K"] != "a" {
		t.Error("StateEnv is shared with the clone")
	}
	if p.CredentialAliases["K"] != "a" {
		t.Error("CredentialAliases is shared with the clone")
	}
	if p.CredentialMarkers["K"] != "a" {
		t.Error("CredentialMarkers is shared with the clone")
	}
}
