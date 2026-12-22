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
	default: // stop, kill, remove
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
