package docker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
)

func TestResolveNetworkMode(t *testing.T) {
	egressEnabled := &Runtime{config: Config{DisableNetworking: false}}
	egressDisabled := &Runtime{config: Config{DisableNetworking: true}}

	if got := egressEnabled.resolveNetworkMode(sandbox.NetworkModeDefault); got != "bridge" {
		t.Errorf("default with egress enabled: expected bridge (not host — see sandbox-network-isolation-fix), got %q", got)
	}
	if got := egressDisabled.resolveNetworkMode(sandbox.NetworkModeDefault); got != sandbox.NetworkModeNone {
		t.Errorf("default with egress disabled: expected none, got %q", got)
	}
	// Bridge is explicitly requested here even though DisableNetworking is
	// true on this runtime instance — resolveNetworkMode only consults
	// DisableNetworking for the sandbox.NetworkModeDefault case; an explicit
	// sandbox.NetworkModeBridge request always resolves to bridge regardless.
	if got := egressDisabled.resolveNetworkMode(sandbox.NetworkModeBridge); got != "bridge" {
		t.Errorf("explicit bridge: expected bridge, got %q", got)
	}
	if got := egressEnabled.resolveNetworkMode(sandbox.NetworkModeNone); got != sandbox.NetworkModeNone {
		t.Errorf("explicit none: expected none, got %q", got)
	}
}

func TestReadRegularFile_RejectsSymlinksAndHugeFiles(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "host-secret")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok := filepath.Join(dir, "cred.json")
	if err := os.WriteFile(ok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, make([]byte, maxCredentialReadBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}

	// The same trick one level up: the directory of the login is replaced.
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, ".cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(home, ".cli", "state")); err != nil {
		t.Fatal(err)
	}

	if b, err := (stagedFile{dir, "cred.json"}).read(); err != nil || string(b) != "{}" {
		t.Errorf("regular file: %q, %v", b, err)
	}
	for name, f := range map[string]stagedFile{
		"symlink": {dir, "link.json"}, "oversized": {dir, "big.json"}, "missing": {dir, "missing"},
		"below a symlink": {home, ".cli/state/host-secret"}, "outside": {home, "../host-secret"},
	} {
		if b, err := f.read(); err == nil {
			t.Errorf("%s: read %q", name, b)
		}
	}
	if err := (stagedFile{home, ".cli/state/host-secret"}).remove(); err == nil {
		t.Error("removed a host file through a link")
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("the host file is gone: %v", err)
	}
}
