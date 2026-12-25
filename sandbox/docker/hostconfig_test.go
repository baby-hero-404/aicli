package docker

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

func TestHostConfig(t *testing.T) {
	mounts := []mount.Mount{{Type: mount.TypeBind, Source: "/a", Target: "/b"}}
	tests := []struct {
		name            string
		config          Config
		wantCapDrop     []string
		wantSecurityOpt []string
		wantPids        *int64
	}{
		{
			name:            "zero config is hardened",
			wantCapDrop:     []string{"ALL"},
			wantSecurityOpt: []string{"no-new-privileges"},
			wantPids:        int64Ptr(DefaultPidsLimit),
		},
		{
			name:            "hardening applied",
			config:          Config{CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, PidsLimit: 512},
			wantCapDrop:     []string{"ALL"},
			wantSecurityOpt: []string{"no-new-privileges"},
			wantPids:        int64Ptr(512),
		},
		{
			name: "zero pids limit means the default", config: Config{PidsLimit: 0, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}},
			wantCapDrop: []string{"ALL"}, wantSecurityOpt: []string{"no-new-privileges"}, wantPids: int64Ptr(DefaultPidsLimit),
		},
		{
			name: "negative pids limit opts out of the cap", config: Config{PidsLimit: -1},
			wantCapDrop: []string{"ALL"}, wantSecurityOpt: []string{"no-new-privileges"},
		},
		{name: "non-nil empty slices opt out", config: Config{CapDrop: []string{}, SecurityOpt: []string{}, PidsLimit: -1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runtime{config: tc.config}
			hc := r.hostConfig(container.NetworkMode("bridge"), mounts)

			if !reflect.DeepEqual([]string(hc.CapDrop), tc.wantCapDrop) {
				t.Errorf("CapDrop = %#v, want %#v", hc.CapDrop, tc.wantCapDrop)
			}
			if !reflect.DeepEqual(hc.SecurityOpt, tc.wantSecurityOpt) {
				t.Errorf("SecurityOpt = %#v, want %#v", hc.SecurityOpt, tc.wantSecurityOpt)
			}
			if !reflect.DeepEqual(hc.Resources.PidsLimit, tc.wantPids) {
				t.Errorf("PidsLimit = %v, want %v", hc.Resources.PidsLimit, tc.wantPids)
			}
			if hc.NetworkMode != "bridge" || !reflect.DeepEqual(hc.Mounts, mounts) {
				t.Errorf("network or mounts changed: %q %v", hc.NetworkMode, hc.Mounts)
			}
		})
	}
}

// A zero Config is the hardened HostConfig, and nothing else differs from a bare one.
func TestHostConfig_ZeroConfigIsHardened(t *testing.T) {
	r := &Runtime{config: Config{MemoryBytes: 1 << 30, NanoCPUs: 2e9}}
	mounts := []mount.Mount{{Type: mount.TypeBind, Source: "/a", Target: "/b", ReadOnly: true}}
	want := &container.HostConfig{
		NetworkMode: "none",
		Resources:   container.Resources{Memory: 1 << 30, NanoCPUs: 2e9, PidsLimit: int64Ptr(DefaultPidsLimit)},
		Mounts:      mounts,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
	}
	if got := r.hostConfig("none", mounts); !reflect.DeepEqual(got, want) {
		t.Errorf("hostConfig = %#v, want %#v", got, want)
	}
}

func TestHostConfig_ReadonlyRootfs(t *testing.T) {
	r := &Runtime{config: Config{ReadonlyRootfs: true}}
	hc := r.hostConfig("none", nil)
	want := map[string]string{"/tmp": "exec,mode=1777", sandbox.HomeDir: "exec,mode=0777"}
	if !hc.ReadonlyRootfs || !reflect.DeepEqual(hc.Tmpfs, want) {
		t.Errorf("ReadonlyRootfs = %v, Tmpfs = %v, want %v", hc.ReadonlyRootfs, hc.Tmpfs, want)
	}
}

func TestHostConfig_CopiesSlices(t *testing.T) {
	caps := []string{"ALL"}
	opts := []string{"no-new-privileges"}
	r := &Runtime{config: Config{CapDrop: caps, SecurityOpt: opts}}
	hc := r.hostConfig("bridge", nil)
	caps[0], opts[0] = "CHANGED", "CHANGED"
	if hc.CapDrop[0] != "ALL" || hc.SecurityOpt[0] != "no-new-privileges" {
		t.Errorf("hostConfig aliases the caller's slices: %v %v", hc.CapDrop, hc.SecurityOpt)
	}
}

func int64Ptr(v int64) *int64 { return &v }

// TestRuntime_Hardening checks that the options reach a real container: no capabilities,
// no-new-privileges, and a process cap.
func TestRuntime_Hardening(t *testing.T) {
	requireDockerTests(t)
	cfg := testConfig()
	cfg.CapDrop = []string{"ALL"}
	cfg.SecurityOpt = []string{"no-new-privileges"}
	cfg.PidsLimit = 321
	rt, err := New(cfg)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	res, err := rt.Run(context.Background(), sandbox.CommandRequest{
		Command: []string{"bash", "-c", "grep -E '^(CapEff|NoNewPrivs):' /proc/self/status; cat /sys/fs/cgroup/pids.max"},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"CapEff:\t0000000000000000", "NoNewPrivs:\t1", "321"} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, res.Stdout)
		}
	}
}

// The credential files are staged in a directory only the host user can enter, whatever the
// modes inside it (the container user, which may have another UID, needs them readable).
func TestRuntime_CredentialStagingRootIsPrivate(t *testing.T) {
	requireDockerTests(t)
	rt, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan os.FileMode, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "aicli-cred-*"))
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil {
					seen <- info.Mode().Perm()
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	_, err = rt.Run(context.Background(), sandbox.CommandRequest{
		Command:         []string{"sleep", "3"},
		CredentialFiles: map[string]string{"/home/agent/.tool/auth.json": `{"t":"v"}`},
		Timeout:         30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	select {
	case mode := <-seen:
		if mode != 0o700 {
			t.Errorf("staging root mode = %o, want 700", mode)
		}
	default:
		t.Error("no staging root was seen")
	}
}
