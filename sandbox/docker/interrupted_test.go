package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/baby-hero-404/aicli/sandbox"
)

// fakeDaemon answers the calls Run makes. Its only container never exits by itself; on start it
// rewrites the login file staged for it, as a CLI refreshing its token does.
type fakeDaemon struct {
	t *testing.T
	// broken makes stop, kill and remove fail; state is what a listing then reports for the
	// container ("" lists none, "error" fails the listing).
	broken bool
	state  string
	source string // host directory mounted at the CLI's config directory
	start  func()
	// refuse is how many stop and kill calls fail first; stopped runs when one succeeds.
	refuse  int
	stopped func()
	// noStart fails the start call.
	noStart bool
}

func (d *fakeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	failed := map[string]string{"message": "daemon trouble"}
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/containers/create"):
		var body struct {
			HostConfig struct {
				Mounts []struct{ Source, Target string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			d.t.Error(err)
		}
		for _, m := range body.HostConfig.Mounts {
			if m.Target == "/home/agent/.codex" {
				d.source = m.Source
			}
		}
		reply(http.StatusCreated, map[string]any{"Id": "c1"})
	case strings.HasSuffix(p, "/start") && d.noStart:
		reply(http.StatusInternalServerError, failed)
	case strings.HasSuffix(p, "/start"):
		if err := os.WriteFile(filepath.Join(d.source, "auth.json"), []byte("refreshed"), 0o600); err != nil {
			d.t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
		d.start()
	case strings.HasSuffix(p, "/logs"), strings.HasSuffix(p, "/wait"):
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	case strings.HasSuffix(p, "/containers/json"):
		switch d.state {
		case "error":
			reply(http.StatusInternalServerError, failed)
		case "":
			reply(http.StatusOK, []any{})
		default:
			reply(http.StatusOK, []any{map[string]string{"Id": "c1", "State": d.state}})
		}
	case d.broken:
		reply(http.StatusInternalServerError, failed)
	case d.refuse > 0:
		d.refuse--
		reply(http.StatusInternalServerError, failed)
	default: // stop, kill, remove
		if d.stopped != nil {
			d.stopped()
			d.stopped = nil
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func TestRun_CancelReturnsTheRefreshedLoginAndConfirmsTheStop(t *testing.T) {
	tests := []struct {
		name       string
		broken     bool
		state      string
		notStopped bool
		before     string // the login that was lent; the CLI leaves "refreshed"
		lease      string
		kept       bool
	}{
		{"stopped and removed", false, "", false, "old", "L1", true},
		{"stopped, login unchanged", false, "", false, "refreshed", "L1", false},
		{"stopped, no lease", false, "", false, "old", "", false},
		{"removal failed but the container is gone", true, "", false, "old", "L1", true},
		{"removal failed but the container exited", true, "exited", false, "old", "L1", true},
		{"still running", true, "running", true, "old", "L1", true},
		{"still running, login unchanged", true, "running", true, "refreshed", "L1", true},
		{"daemon does not answer", true, "error", true, "old", "L1", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			d := &fakeDaemon{t: t, broken: tt.broken, state: tt.state, start: func() { time.AfterFunc(50*time.Millisecond, cancel) }}
			srv := httptest.NewServer(d)
			defer srv.Close()
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithVersion("1.44"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			const target = "/home/agent/.codex/auth.json"
			res, err := (&Runtime{client: cli, config: Config{Image: "img"}}).Run(ctx, sandbox.CommandRequest{
				Workspace: t.TempDir(), Command: []string{"codex"}, KillGrace: time.Millisecond, LeaseID: tt.lease,
				CredentialFiles: map[string]string{target: tt.before},
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if errors.Is(err, sandbox.ErrNotStopped) != tt.notStopped {
				t.Errorf("err = %v, want ErrNotStopped: %v", err, tt.notStopped)
			}
			if res == nil || (res.UpdatedCredentialFiles[target] == "refreshed") != (tt.before == "old") {
				t.Errorf("result = %+v, want the refreshed login", res)
			}
			// Kept: what a command may still use, and a new login that nobody has stored yet.
			dirs, err := filepath.Glob(filepath.Join(os.TempDir(), stagingPrefix+"*"))
			if err != nil || (len(dirs) == 1) != tt.kept {
				t.Errorf("staged logins left: %v, %v, want them kept: %v", dirs, err, tt.kept)
			}
		})
	}
}

// interruptedRun cancels a run on d and returns what Run says about its login.
func interruptedRun(t *testing.T, d *fakeDaemon) (*sandbox.CommandResult, error, []string) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.t, d.start = t, func() { time.AfterFunc(20*time.Millisecond, cancel) }
	srv := httptest.NewServer(d)
	defer srv.Close()
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithVersion("1.44"))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	res, err := (&Runtime{client: cli, config: Config{Image: "img"}}).Run(ctx, sandbox.CommandRequest{
		Workspace: t.TempDir(), Command: []string{"codex"}, KillGrace: time.Millisecond, LeaseID: "L1",
		CredentialFiles: map[string]string{"/home/agent/.codex/auth.json": "old"},
	})
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), stagingPrefix+"*"))
	return res, err, dirs
}

// The first stop and kill fail, and the CLI changes its token once more before the cleanup stops it.
func TestRun_TokenRotatedAfterAFailedStop(t *testing.T) {
	d := &fakeDaemon{refuse: 2}
	d.stopped = func() {
		if err := os.WriteFile(filepath.Join(d.source, "auth.json"), []byte("rotated again"), 0o600); err != nil {
			t.Error(err)
		}
	}
	res, err, dirs := interruptedRun(t, d)
	if !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrNotStopped) {
		t.Errorf("err = %v, want only context.Canceled", err)
	}
	if res == nil || res.UpdatedCredentialFiles["/home/agent/.codex/auth.json"] != "rotated again" || len(dirs) != 1 {
		t.Errorf("result = %+v, staged %v", res, dirs)
	}
}

// A login file that cannot be read back is not an unchanged one: it is kept and the login is in doubt.
func TestRun_UnreadableLoginIsKept(t *testing.T) {
	d := &fakeDaemon{}
	d.stopped = func() {
		file := filepath.Join(d.source, "auth.json")
		if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
			t.Error(err)
		}
	}
	if _, err, dirs := interruptedRun(t, d); !errors.Is(err, sandbox.ErrNotStopped) || !errors.Is(err, context.Canceled) || len(dirs) != 1 {
		t.Errorf("err = %v, staged %v", err, dirs)
	}
	// One that the command deleted holds nothing.
	d = &fakeDaemon{}
	d.stopped = func() { _ = os.Remove(filepath.Join(d.source, "auth.json")) }
	if _, err, dirs := interruptedRun(t, d); errors.Is(err, sandbox.ErrNotStopped) || len(dirs) != 0 {
		t.Errorf("deleted: err = %v, staged %v", err, dirs)
	}
}

// Nobody knows how a command ended that may never have started: 137 would say it was killed.
func TestRun_NoExitCodeWithoutAStart(t *testing.T) {
	res, err, _ := interruptedRun(t, &fakeDaemon{noStart: true})
	if err == nil || res == nil || res.ExitCode != -1 {
		t.Errorf("result = %+v, %v, want exit code -1 beside the error", res, err)
	}
}
