package run

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// A runtime reports how a command that it had to stop ended beside its error.
func TestRun_ErrorKeepsHowTheCommandEnded(t *testing.T) {
	stopped := &sandbox.CommandResult{ExitCode: 137, NetworkMode: "none", ImageInfo: sandbox.ImageInfo{Ref: "img", ID: "sha256:1"}}
	for name, tt := range map[string]struct {
		err    error
		result *sandbox.CommandResult
		reason string
	}{
		"deadline":         {context.DeadlineExceeded, stopped, sandbox.KillReasonDeadline},
		"cancelled":        {context.Canceled, stopped, sandbox.KillReasonCancelled},
		"daemon trouble":   {errors.New("lost"), stopped, ""},
		"nothing is known": {errors.New("lost"), nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Err: tt.err}
			if tt.result != nil {
				rt.Results = []*sandbox.CommandResult{tt.result}
			}
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), baseReq(t))
			if !errors.Is(err, tt.err) {
				t.Fatalf("err = %v", err)
			}
			if tt.result == nil {
				if res != nil {
					t.Errorf("res = %+v, want none", res)
				}
				return
			}
			if res == nil {
				t.Fatal("how the command ended is lost")
			}
			if res.Success || res.ExitCode != 137 || res.KillReason != tt.reason || res.ImageInfo.ID != "sha256:1" || res.NetworkMode != "none" {
				t.Errorf("res = %+v, want reason %q", res, tt.reason)
			}
		})
	}
}

func TestRun_LogFile(t *testing.T) {
	const secret = "value-of-the-login-0123456789"
	path := filepath.Join(t.TempDir(), "logs", "run.log")
	var raw strings.Builder
	req := baseReq(t)
	req.LogFilePath, req.LogWriter = path, &raw
	req.CredentialFiles = map[string]string{".claude/.credentials.json": `{"token":"` + secret + `"}`}
	rt := &sandboxmock.Runtime{OnRun: func(r sandbox.CommandRequest) {
		if r.LogFilePath != "" {
			t.Error("the runtime would write the raw output itself")
		}
		for _, part := range []string{"before " + secret[:9], secret[9:] + " after\nlast ", secret} {
			_, _ = r.LogWriter.Write([]byte(part))
		}
	}}
	for range 2 { // a second run appends
		if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if want := strings.Repeat("before [REDACTED] after\nlast [REDACTED]", 2); err != nil || string(b) != want {
		t.Errorf("log = %q, %v; want %q", b, err, want)
	}
	if !strings.Contains(raw.String(), secret) {
		t.Error("LogWriter still gets the output as it is")
	}
	for p, want := range map[string]fs.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(p); err != nil {
			t.Error(err)
		} else if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
		}
	}
}

func TestRun_LogFileThatCannotBeOpened(t *testing.T) {
	req := baseReq(t)
	req.LogFilePath = t.TempDir() // a directory
	rt := &sandboxmock.Runtime{}
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err == nil || len(rt.Requests()) != 0 {
		t.Errorf("err = %v after %d runs, want the run refused", err, len(rt.Requests()))
	}
}
