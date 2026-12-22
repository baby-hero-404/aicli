package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/baby-hero-404/aicli/sandbox"
)

const authFile = "/home/agent/.codex/auth.json"

// leaseDaemon holds one container of a crashed run. Stopping it works unless stuck is set.
type leaseDaemon struct {
	mu      sync.Mutex
	state   string // "" once removed
	stuck   bool
	filters []string
	calls   []string
}

func (d *leaseDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/info"):
		_ = json.NewEncoder(w).Encode(map[string]string{"ID": "daemon-1"})
		return
	case strings.HasSuffix(p, "/containers/json"):
		d.filters = append(d.filters, r.URL.Query().Get("filters"))
		out := []any{}
		if d.state != "" {
			out = append(out, map[string]string{"Id": "c1", "State": d.state})
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	case strings.HasSuffix(p, "/stop"), strings.HasSuffix(p, "/kill"):
		d.calls = append(d.calls, filepath.Base(p))
		if !d.stuck {
			d.state = "exited"
		}
	case r.Method == http.MethodDelete:
		d.calls = append(d.calls, "remove")
		d.state = ""
	}
	w.WriteHeader(http.StatusNoContent)
}

func newReclaimRuntime(t *testing.T, d http.Handler) *Runtime {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithVersion("1.44"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &Runtime{client: cli, config: Config{Image: "img"}}
}

// stage leaves what a crashed Run leaves for a lease and returns the login file's host path.
func stage(t *testing.T, lease, content string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", stagingPrefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeStagingRecord(dir, lease, map[string]stagedFile{authFile: {Dir: dir, Name: "auth.json"}}); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestReclaim(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"running", "paused", "exited", "created", ""} {
		t.Run("container "+state, func(t *testing.T) {
			d := &leaseDaemon{state: state}
			rt := newReclaimRuntime(t, d)
			file, other := stage(t, "L1", "rotated"), stage(t, "L2", "someone else's")
			for range 2 { // it can be repeated
				files, err := rt.Reclaim(ctx, "L1")
				if err != nil || len(files) != 1 || files[authFile] != "rotated" {
					t.Fatalf("Reclaim = %v, %v", files, err)
				}
			}
			if d.state != "" || !strings.Contains(d.filters[0], "aicli.lease=L1") {
				t.Errorf("container state %q, filters %v", d.state, d.filters)
			}
			if live := state == "running" || state == "paused"; slices.Contains(d.calls, "stop") != live {
				t.Errorf("calls = %v", d.calls)
			}
			if err := rt.Discard(ctx, "L1"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Dir(file)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the staged login is still there: %v", err)
			}
			if _, err := os.Stat(other); err != nil {
				t.Errorf("another lease's login was removed: %v", err)
			}
			if files, err := rt.Reclaim(ctx, "L1"); err != nil || len(files) != 0 {
				t.Errorf("after Discard: %v, %v", files, err)
			}
		})
	}
}

func TestReclaim_RefusesWhatItCannotTell(t *testing.T) {
	ctx := context.Background()
	t.Run("the container does not stop", func(t *testing.T) {
		rt := newReclaimRuntime(t, &leaseDaemon{state: "running", stuck: true})
		stage(t, "L1", "x")
		if _, err := rt.Reclaim(ctx, "L1"); !errors.Is(err, sandbox.ErrNotStopped) {
			t.Errorf("err = %v, want ErrNotStopped", err)
		}
	})
	t.Run("the daemon does not answer", func(t *testing.T) {
		rt := newReclaimRuntime(t, http.NotFoundHandler())
		stage(t, "L1", "x")
		if _, err := rt.Reclaim(ctx, "L1"); !errors.Is(err, sandbox.ErrNotStopped) {
			t.Errorf("err = %v, want ErrNotStopped", err)
		}
		if h, err := rt.Holder(ctx); err == nil {
			t.Errorf("Holder = %+v without a daemon", h)
		}
	})
	t.Run("a login replaced by a link", func(t *testing.T) {
		rt := newReclaimRuntime(t, &leaseDaemon{})
		file := stage(t, "L1", "x")
		_ = os.Remove(file)
		if err := os.Symlink("/etc/hostname", file); err != nil {
			t.Fatal(err)
		}
		if files, err := rt.Reclaim(ctx, "L1"); err == nil {
			t.Errorf("Reclaim followed a link: %v", files)
		}
	})
	t.Run("two copies", func(t *testing.T) {
		rt := newReclaimRuntime(t, &leaseDaemon{})
		stage(t, "L1", "x")
		stage(t, "L1", "y")
		if files, err := rt.Reclaim(ctx, "L1"); err == nil {
			t.Errorf("Reclaim guessed: %v", files)
		}
	})
	t.Run("no lease ID", func(t *testing.T) {
		rt := newReclaimRuntime(t, &leaseDaemon{state: "running"})
		if _, err := rt.Reclaim(ctx, ""); err == nil {
			t.Error("Reclaim without a lease ID")
		}
	})
}

func TestHolderIsStable(t *testing.T) {
	d := &leaseDaemon{}
	a, b := newReclaimRuntime(t, d), newReclaimRuntime(t, d)
	ha, err := a.Holder(context.Background())
	if err != nil || ha.Machine == "" || ha.Runtime != "docker/daemon-1" {
		t.Fatalf("Holder = %+v, %v", ha, err)
	}
	if hb, err := b.Holder(context.Background()); err != nil || hb != ha {
		t.Errorf("a second runtime on the same daemon: %+v, %v", hb, err)
	}
}

const (
	crashWorkspaceEnv = "AICLI_TEST_CRASH_WORKSPACE"
	crashLease        = "aicli-test-crashed-lease"
)

// TestDockerCrashWorker is the worker that TestDockerReclaimAfterAKilledWorker kills.
func TestDockerCrashWorker(t *testing.T) {
	ws := os.Getenv(crashWorkspaceEnv)
	if ws == "" {
		t.Skip("helper process")
	}
	rt, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in CLI redeems its token, says so and keeps running.
	script := `printf rotated > "$HOME/.codex/auth.json.new" && mv "$HOME/.codex/auth.json.new" "$HOME/.codex/auth.json" && touch /workspace/ready && sleep 300`
	_, err = rt.Run(context.Background(), sandbox.CommandRequest{
		Workspace: ws, Command: []string{"bash", "-c", script}, LeaseID: crashLease,
		CredentialFiles: map[string]string{authFile: "old"},
	})
	t.Fatalf("the run ended: %v", err)
}

// A worker is killed while its CLI goes on with a token nobody stored. Another process stops the
// CLI and gets the token.
func TestDockerReclaimAfterAKilledWorker(t *testing.T) {
	requireDockerTests(t)
	t.Setenv("TMPDIR", leakyTempDir(t))
	ws := leakyTempDir(t)
	if err := os.Chmod(ws, 0o777); err != nil {
		t.Fatal(err)
	}
	rt, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	worker := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDockerCrashWorker$")
	worker.Env = append(os.Environ(), crashWorkspaceEnv+"="+ws)
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rt.Reclaim(context.Background(), crashLease) })
	for {
		if _, err := os.Stat(filepath.Join(ws, "ready")); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the CLI did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = worker.Process.Kill()
	_ = worker.Wait()

	containers := func() (n int) {
		list, err := rt.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", LabelLease+"="+crashLease)})
		if err != nil {
			t.Fatal(err)
		}
		return len(list.Items)
	}
	if n := containers(); n != 1 {
		t.Fatalf("%d containers after the kill, want the CLI still running", n)
	}
	files, err := rt.Reclaim(ctx, crashLease)
	if err != nil || files[authFile] != "rotated" {
		t.Fatalf("Reclaim = %v, %v, want the rotated token", files, err)
	}
	if n := containers(); n != 0 {
		t.Errorf("%d containers left", n)
	}
	if err := rt.Discard(ctx, crashLease); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), stagingPrefix+"*")); len(left) != 0 {
		t.Errorf("staged logins left: %v", left)
	}
}

// A run that ended leaves a changed login where Reclaim finds it until it is discarded, also when the
// CLI wrote it into a session directory.
func TestDockerChangedLoginWaitsForDiscard(t *testing.T) {
	requireDockerTests(t)
	rt, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	const lease = "aicli-test-finished-lease"
	for _, session := range []bool{false, true} {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("session %v, changed %v", session, changed), func(t *testing.T) {
				t.Setenv("TMPDIR", leakyTempDir(t))
				req := sandbox.CommandRequest{Command: []string{"true"}, LeaseID: lease, CredentialFiles: map[string]string{authFile: "old"}, Workspace: leakyTempDir(t)}
				if changed {
					req.Command = []string{"bash", "-c", `printf rotated > "$HOME/.codex/auth.json"`}
				}
				dir := leakyTempDir(t)
				if err := os.Chmod(dir, 0o777); err != nil {
					t.Fatal(err)
				}
				if session {
					req.SessionMounts = map[string]string{"/home/agent/.codex": dir}
				}
				res, err := rt.Run(t.Context(), req)
				if err != nil || res.ExitCode != 0 || (len(res.UpdatedCredentialFiles) == 1) != changed {
					t.Fatalf("%+v, %v", res, err)
				}
				files, err := rt.Reclaim(t.Context(), lease)
				if err != nil || (files[authFile] == "rotated") != changed || len(files) > 1 {
					t.Errorf("Reclaim = %v, %v", files, err)
				}
				if err := rt.Discard(t.Context(), lease); err != nil {
					t.Fatal(err)
				}
				if left, _ := filepath.Glob(filepath.Join(os.TempDir(), stagingPrefix+"*")); len(left) != 0 {
					t.Errorf("staged logins left: %v", left)
				}
				if _, err := os.Stat(filepath.Join(dir, "auth.json")); session && changed && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the login is still in the session directory: %v", err)
				}
			})
		}
	}
}
