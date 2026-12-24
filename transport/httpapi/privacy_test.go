package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/aiclimock"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	cachemem "github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// What must never be in a log.
const (
	markPrompt  = "MARKPROMPT"
	markLogin   = "MARKLOGIN"
	markRefresh = "MARKREFRESH"
	markOutput  = "MARKOUTPUT"
	markSession = "deadbeef-0000-4000-8000-000000000001"

	claudeLogin = ".claude/.credentials.json"
)

var claudeVersion = pintest.Version("claude_code_notools")

// realRunner is the runner of a host; only the sandbox, the model list and the records are made up.
type realRunner struct {
	*run.Runner
	fake *aiclimock.Runner
}

func (realRunner) CLIVersion(context.Context, run.CLITarget) (string, error) {
	return claudeVersion, nil
}
func (r realRunner) ModelEvidence(ref, v string) (cli.ModelEvidence, error) {
	return r.fake.ModelEvidence(ref, v)
}
func (r realRunner) Evidence(ref, v string) cli.Evidence { return r.fake.Evidence(ref, v) }
func (r realRunner) ListModels(ctx context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	res, err := r.fake.ListModels(ctx, req)
	res.Version = claudeVersion
	return res, err
}

// markedCLI is a sandbox whose CLI ends as end says.
type markedCLI struct {
	sandbox.StubRuntime
	version string
	end     func() (*sandbox.CommandResult, error)
}

func (m *markedCLI) Run(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if req.InternalProbe {
		return &sandbox.CommandResult{Stdout: m.version + " (Claude Code)"}, nil
	}
	res, err := m.end()
	if res != nil {
		if req.Output != nil {
			_, _ = io.WriteString(req.Output, res.Stdout)
		}
		for path := range req.CredentialFiles {
			res.UpdatedCredentialFiles = map[string]string{path: markRefresh}
		}
	}
	return res, err
}

func claudeLines(last string) string {
	return `{"type":"system","subtype":"init","session_id":"` + markSession + `"}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + markOutput + `"}]}}
` + last + "\n"
}

func TestNoLogHoldsWhatPassesThrough(t *testing.T) {
	good := claudeLines(`{"type":"result","subtype":"success","session_id":"` + markSession + `","result":"` + markOutput + `"}`)
	cut := claudeLines("")
	ends := func(res sandbox.CommandResult, err error) func() (*sandbox.CommandResult, error) {
		return func() (*sandbox.CommandResult, error) { r := res; return &r, err }
	}
	for _, tt := range []struct {
		name    string
		version string
		end     func() (*sandbox.CommandResult, error)
		code    string // of POST /ask
	}{
		{"an answer", "", ends(sandbox.CommandResult{Stdout: good}, nil), ""},
		{"quota", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: 1, Stderr: "429 rate limit exceeded " + markOutput}, nil), "quota_exhausted"},
		{"login", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: 1, Stderr: "401 Unauthorized: not logged in " + markOutput}, nil), "auth_failed"},
		{"exit status", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: 3, Stderr: markOutput}, nil), "cli_failed"},
		{"a failed turn", "", ends(sandbox.CommandResult{Stdout: claudeLines(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"` + markOutput + `"}`)}, nil), "cli_failed"},
		{"unreadable output", "", ends(sandbox.CommandResult{Stdout: `{"type":"` + markOutput + "\n" + markOutput + "\n"}, nil), "cli_failed"},
		{"too much output", "", ends(sandbox.CommandResult{Stdout: cut, OutputLimitExceeded: true, Killed: true, KillReason: sandbox.KillReasonOutputLimit, ExitCode: 137}, nil), "output_limit"},
		{"timeout", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: 137, Killed: true, KillReason: sandbox.KillReasonDeadline}, context.DeadlineExceeded), "timeout"},
		{"the runtime fails", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: -1}, errors.New("the daemon is gone")), "cli_failed"},
		{"the CLI does not stop", "", ends(sandbox.CommandResult{Stdout: cut, ExitCode: -1}, sandbox.ErrNotStopped), "internal"},
		{"another version", "9.9.9", ends(sandbox.CommandResult{Stdout: good}, nil), "unsupported_capability"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rt := &markedCLI{version: tt.version, end: tt.end}
			if rt.version == "" {
				rt.version = claudeVersion
			}
			for _, surface := range []string{"ask", "run", "conversation"} {
				h, l := newReal(t, rt)
				var code string
				switch surface {
				case "ask":
					w := post(h, "/ask", `{"prompt":"`+markPrompt+`"}`, nil)
					if code = codeOf(t, w.Body.Bytes()); code != tt.code {
						t.Errorf("ask: %d %s, want %q", w.Code, w.Body, tt.code)
					}
				case "run":
					w := post(h, "/runs", `{"task":"repo","prompt":"`+markPrompt+`"}`, nil)
					code = codeOf(t, w.Body.Bytes())
				case "conversation":
					converse(t, h, l)
				}
				log := l.String()
				if !strings.Contains(log, `"msg":"dispatch: attempt"`) {
					t.Errorf("%s: no attempt in the log:\n%s", surface, log)
				}
				if tt.code == "" && !strings.Contains(log, `"state":"refreshed"`) {
					t.Errorf("%s: the refreshed login is not in the log:\n%s", surface, log)
				}
				for _, mark := range []string{markPrompt, markLogin, markRefresh, markOutput, markSession} {
					if strings.Contains(log, mark) {
						t.Errorf("%s: %s is in the log:\n%s", surface, mark, log)
					}
				}
			}
		})
	}
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func codeOf(t *testing.T, body []byte) string {
	t.Helper()
	var b struct{ Error struct{ Code string } }
	if err := json.Unmarshal(body, &b); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return b.Error.Code
}

// converse sends one message and waits until its turn is over.
func converse(t *testing.T, h http.Handler, l *logBuffer) {
	t.Helper()
	var c struct{ ID string }
	created := post(h, "/conversations", `{"task":"repo","title":"`+markPrompt+`"}`, nil)
	if err := json.Unmarshal(created.Body.Bytes(), &c); err != nil || c.ID == "" {
		t.Fatal(created.Body)
	}
	sent := post(h, "/conversations/"+c.ID+"/messages", `{"message":"`+markPrompt+`","clientMessageId":"m1"}`, nil)
	if sent.Code != http.StatusAccepted {
		t.Fatal(sent.Body)
	}
	id := sent.Header().Get("X-Request-ID")
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if slices.ContainsFunc(l.about(t, id), func(r map[string]any) bool {
			return r["msg"] == "conversation" && (r["outcome"] == "completed" || r["outcome"] == "failed")
		}) {
			return
		}
	}
	t.Fatalf("the turn did not end:\n%s", l)
}

func newReal(t *testing.T, rt sandbox.Runtime) (http.Handler, *logBuffer) {
	t.Helper()
	l := &logBuffer{}
	log := slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := realRunner{&run.Runner{Runtime: rt}, &aiclimock.Runner{Models: map[string][]model.Entry{
		markLogin: {{ID: "spring", Efforts: model.Observe([]string{"low"})}},
	}}}
	store := accountmock.New(nil)
	if _, err := store.Put(t.Context(), account.Account{ID: "c", Provider: "cli:claude", Profile: "claude_code"},
		&account.Credentials{Files: map[string][]byte{claudeLogin: []byte(markLogin)}}, account.PutCreate); err != nil {
		t.Fatal(err)
	}
	rules, err := model.NewRules(model.Rule{CLI: "claude", ID: "spring", Class: model.Class{Canonical: "spring", Tier: model.Medium}})
	if err != nil {
		t.Fatal(err)
	}
	models, err := discovery.New(discovery.Config{Accounts: store, Cache: cachemem.New(), Runner: runner, Rules: rules, Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	if err := models.Refresh(t.Context(), "c"); err != nil {
		t.Fatal(err)
	}
	host := aiclimock.New(t, func(c *aicli.Config) {
		c.Runner, c.Accounts, c.Models, c.Logger = runner, store, models, log
		c.Providers = slices.DeleteFunc(slices.Clone(c.Providers), func(p aicli.Provider) bool { return p.Name != "claude" })
	})
	h, err := NewHandler(Config{
		Client: host.Client, AllowNoOrigin: true, Logger: log,
		Subject: func(r *http.Request) (account.Subject, error) {
			return account.Subject{UserID: r.Header.Get("X-User")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, l
}
