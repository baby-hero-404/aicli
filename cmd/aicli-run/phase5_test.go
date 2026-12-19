package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
)

const apiKey = "sk-api-key-without-known-shape-1234"

func (e *env) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.out, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// stdout.log, stderr.log, trace.log and events.jsonl are separate, scrubbed, and run.json is v2.
func TestRun_SeparateStreamsEventsAndResultV2(t *testing.T) {
	e := newEnv(t)
	started := `{"type":"thread.started","thread_id":"thread-secret-id"}`
	done := `{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":2}}`
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		_, _ = req.StdoutLog.Write([]byte(started + "\n" + `{"echo":"` + refreshValue + `"}` + "\n" + done + "\n"))
		_, _ = req.StderrLog.Write([]byte("warning " + refreshValue + "\n"))
		_, _ = req.LogWriter.Write([]byte("combined\n"))
	}
	e.rt.Results = []*sandbox.CommandResult{{
		Stdout: started + "\n" + done + "\n", ToolVersions: map[string]string{"codex": "0.179.0"},
		Image: "sha256:img", ImageInfo: sandbox.ImageInfo{Ref: "example:test", ID: "sha256:img", RepoDigest: "example@sha256:abc"}, NetworkMode: "bridge",
	}}
	if code := e.run(context.Background(), "--model", "gpt-x", "--env", "LANG=C", "--env", "TZ=UTC", "--", "exec", "--json", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	if got := e.read(t, stdoutName); !strings.Contains(got, "thread.started") || strings.Contains(got, "warning") || strings.Contains(got, refreshValue) {
		t.Errorf("stdout.log = %q", got)
	}
	if got := e.read(t, stderrName); !strings.Contains(got, "warning") || strings.Contains(got, "thread.started") || strings.Contains(got, refreshValue) {
		t.Errorf("stderr.log = %q", got)
	}
	events := e.read(t, eventsName)
	if strings.Contains(events, "thread-secret-id") || strings.Contains(events, "session") {
		t.Errorf("events.jsonl names the session: %q", events)
	}
	for _, line := range strings.Split(strings.TrimSpace(events), "\n") {
		var ev struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Kind == "" {
			t.Errorf("events.jsonl line is not an event: %q", line)
		}
	}
	if !strings.Contains(events, "turn.completed") {
		t.Errorf("events.jsonl lacks the completed turn: %q", events)
	}

	r := e.result(t)
	if r.SchemaVersion != 2 || !r.TurnCompleted || r.SessionID != "thread-secret-id" || r.Model != "gpt-x" || r.Image.ID != "sha256:img" || r.Image.Ref != "example:test" || r.Image.RepoDigest != "example@sha256:abc" ||
		r.NetworkMode != "bridge" || r.ExecutedToolVersions["codex"] != "0.179.0" || !slices.Equal(r.EnvNames, []string{"LANG", "TZ"}) ||
		!slices.Equal(r.Argv, []string{"exec", "--json", "-"}) || r.SkippedLines != 0 {
		t.Errorf("run.json = %+v", r)
	}
	raw := e.read(t, resultName)
	for _, key := range []string{`"schema_version"`, `"error_kind"`, `"account_id"`, `"credential_env"`, `"image"`, `"repo_digest"`, `"read_only_mounts"`, `"turn_completed"`, `"tools_denied"`, `"skipped_lines"`, `"success"`, `"exit_code"`, `"aicli_commit"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("run.json lacks %s", key)
		}
	}
	if strings.Contains(raw, "UTC") || strings.Contains(raw, "LANG=") {
		t.Errorf("run.json holds environment values: %s", raw)
	}
	if got := e.outputs(t); strings.Contains(got, refreshValue) {
		t.Errorf("a login value reached an output:\n%s", got)
	}
	if reqs := e.rt.Requests(); reqs[0].Env["LANG"] != "C" {
		t.Errorf("--env did not reach the request: %v", reqs[0].Env)
	}
}

func TestResultReadsLegacyRun(t *testing.T) {
	const legacy = `{"profile":"openai_codex","success":true,"exit_code":0,"tool_versions":{"codex":"0.165.0"},"credential_files":[".codex/auth.json"],"wrote_back":"disabled","duration_ms":25}`
	var result resultFile
	if err := json.Unmarshal([]byte(legacy), &result); err != nil || result.SchemaVersion != 0 || !result.Success || result.DurationMS != 25 || result.ToolVersions["codex"] != "0.165.0" {
		t.Fatalf("legacy result %+v, error %v", result, err)
	}
}

// The argv a run gets must not change because events.jsonl is written.
func TestRun_EventsDoNotChangeArgv(t *testing.T) {
	e := newEnv(t)
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitOK {
		t.Fatal(e.stderr.String())
	}
	if want := []string{"codex", "exec", "-"}; !slices.Equal(e.rt.Requests()[0].Command, want) {
		t.Errorf("Command = %q, want %q", e.rt.Requests()[0].Command, want)
	}
}

func TestRun_PassEnvIsACredentialNotAFile(t *testing.T) {
	e := newEnv(t)
	// No login file at all: the key is the login.
	if err := os.Remove(e.loginPath()); err != nil {
		t.Fatal(err)
	}
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		_, _ = req.LogWriter.Write([]byte("key is " + apiKey + "\n"))
	}
	t.Setenv("CODEX_API_KEY", apiKey)
	if code := e.run(context.Background(), "--pass-env", "CODEX_API_KEY", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	req := e.rt.Requests()[0]
	if req.CredentialEnv["CODEX_API_KEY"] != apiKey || len(req.CredentialFiles) != 0 {
		t.Errorf("request = %+v", req)
	}
	if err := sandbox.ValidateRequest(req, sandbox.NetworkModeBridge); err != nil || req.Profile != "" {
		t.Errorf("custom arguments should pass policy without host trust, profile %q, error %v", req.Profile, err)
	}
	r := e.result(t)
	if !slices.Equal(r.CredentialEnv, []string{"CODEX_API_KEY"}) || len(r.CredentialFiles) != 0 {
		t.Errorf("run.json = %+v", r)
	}
	if got := e.outputs(t); strings.Contains(got, apiKey) || strings.Contains(e.read(t, resultName), apiKey) {
		t.Errorf("the API key reached an output:\n%s", got)
	}
}

func TestRun_AuthDirIsTheLoginSource(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := `{"tokens":{"refresh_token":"another-refresh-value-0001"}}`
	if err := os.WriteFile(filepath.Join(dir, ".codex", "auth.json"), []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := e.run(context.Background(), "--auth-dir", dir, "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	if got := e.rt.Requests()[0].CredentialFiles[containerCred]; got != other {
		t.Errorf("login = %q, want the one from --auth-dir", got)
	}
}

func TestRun_FlagCombinationsAreUsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		extra []string
		want  string
	}{
		{"two login sources", []string{"--auth-dir", "/x", "--pass-env", "CODEX_API_KEY"}, "mutually exclusive"},
		{"relative auth dir", []string{"--auth-dir", "x"}, "absolute"},
		{"write-back with auth-dir", []string{"--auth-dir", "/x", "--write-back"}, "--write-back"},
		{"write-back with pass-env", []string{"--pass-env", "CODEX_API_KEY", "--write-back"}, "--write-back"},
		{"resume without session dir", []string{"--resume", "abc"}, "--session-dir"},
		{"bad network", []string{"--network", "host"}, "--network"},
		{"env without value", []string{"--env", "NOEQUALS"}, "NAME=VALUE"},
		{"env bad name", []string{"--env", "A-B=1"}, "NAME=VALUE"},
		{"env duplicate", []string{"--env", "A=1", "--env", "A=2"}, "twice"},
		{"pass-env not a credential variable", []string{"--pass-env", "PATH"}, "not a credential variable"},
		{"pass-env unset", []string{"--pass-env", "CODEX_API_KEY"}, "not set"},
		{"env that is a credential", []string{"--env", "CODEX_API_KEY=x"}, "--pass-env"},
		{"env that aicli owns", []string{"--env", "HOME=/x"}, "cannot be overridden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			t.Setenv("CODEX_API_KEY", "")
			code := e.run(context.Background(), append(tt.extra, "--", "exec", "-")...)
			if code != exitUsageErr || !strings.Contains(e.stderr.String(), tt.want) {
				t.Errorf("exit = %d, stderr = %q, want a usage error mentioning %q", code, e.stderr.String(), tt.want)
			}
			if len(e.rt.Requests()) != 0 {
				t.Error("a container was created")
			}
		})
	}
}

func TestRun_NetworkAndResumeReachTheRequest(t *testing.T) {
	e := newEnv(t)
	session := filepath.Join(t.TempDir(), "session")
	e.rt.Results = []*sandbox.CommandResult{{Stdout: `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"type":"turn.completed"}` + "\n"}}
	if code := e.run(context.Background(), "--network", "none", "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	req := e.rt.Requests()[0]
	if req.NetworkMode != sandbox.NetworkModeNone {
		t.Errorf("NetworkMode = %q", req.NetworkMode)
	}
	if want := []string{"codex", "exec", "resume", "--json", "t-1", "-"}; !slices.Equal(req.Command, want) {
		t.Errorf("Command = %q, want %q", req.Command, want)
	}
	if r := e.result(t); !r.Success || r.NetworkMode != "none" {
		t.Errorf("run.json = %+v", r)
	}
}

// A resumed run that never says which session it continued is not a success.
func TestRun_ResumeWithoutASessionIDFails(t *testing.T) {
	e := newEnv(t)
	session := filepath.Join(t.TempDir(), "session")
	e.rt.Results = []*sandbox.CommandResult{{Stdout: `{"type":"turn.completed"}` + "\n"}}
	if code := e.run(context.Background(), "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	if r := e.result(t); r.Success || r.ErrorKind != "session_mismatch" {
		t.Errorf("run.json = %+v", r)
	}
}

func TestRun_ResumeDefaultsAndValidation(t *testing.T) {
	e := newEnv(t)
	session := t.TempDir()
	for _, args := range [][]string{
		{"--resume=", "--", "exec", "-"},
		{"--resume=-bad", "--", "exec", "-"},
		{"--resume", "x", "--", "exec", "resume", "other", "-"},
		{"--resume", "x", "--", "other", "-"},
	} {
		if code := e.run(t.Context(), append([]string{"--session-dir", session}, args...)...); code != exitUsageErr || len(e.rt.Requests()) != 0 {
			t.Errorf("args %v, exit %d, launches %d", args, code, len(e.rt.Requests()))
		}
	}
	e.rt.Results = []*sandbox.CommandResult{{Stdout: "{\"type\":\"thread.started\",\"thread_id\":\"x\"}\n{\"type\":\"turn.completed\"}\n"}}
	if code := e.run(t.Context(), "--session-dir", session, "--resume", "x"); code != exitOK || e.result(t).SessionID != "x" {
		t.Fatalf("default resume exit %d, %s", code, e.stderr.String())
	}
}
