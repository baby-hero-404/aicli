package docker

import (
	"context"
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
		{name: "zero config keeps Docker defaults"},
		{
			name:            "hardening applied",
			config:          Config{CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, PidsLimit: 512},
			wantCapDrop:     []string{"ALL"},
			wantSecurityOpt: []string{"no-new-privileges"},
			wantPids:        int64Ptr(512),
		},
		{name: "zero pids limit means unset", config: Config{PidsLimit: 0}},
		{name: "negative pids limit means unset", config: Config{PidsLimit: -1}},
		{name: "empty slices stay nil", config: Config{CapDrop: []string{}, SecurityOpt: []string{}}},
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

// A zero Config must give exactly the HostConfig the runtime built before the hardening fields existed.
func TestHostConfig_ZeroConfigMatchesLegacy(t *testing.T) {
	r := &Runtime{config: Config{MemoryBytes: 1 << 30, NanoCPUs: 2e9}}
	mounts := []mount.Mount{{Type: mount.TypeBind, Source: "/a", Target: "/b", ReadOnly: true}}
	want := &container.HostConfig{
		NetworkMode: "none",
		Resources:   container.Resources{Memory: 1 << 30, NanoCPUs: 2e9},
		Mounts:      mounts,
	}
	if got := r.hostConfig("none", mounts); !reflect.DeepEqual(got, want) {
		t.Errorf("hostConfig = %#v, want %#v", got, want)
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
