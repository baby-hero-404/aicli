package main

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"

	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// resultSchemaVersion is run.json's schema_version.
const resultSchemaVersion = 2

// eventLog writes events.jsonl: one scrubbed normalized event per line.
type eventLog struct {
	mu  sync.Mutex
	f   *os.File
	s   *scrubber
	err error // the first failed write
}

func openEvents(path string, s *scrubber) (*eventLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &eventLog{f: f, s: s}, nil
}

// Add appends one event; a failing disk never fails the run. The session ID is never written:
// events reach here without it, and the line is scrubbed again.
func (e *eventLog) Add(ev stream.Event) {
	ev.SessionID = ""
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.f.WriteString(e.s.Scrub(string(b)) + "\n"); err != nil && e.err == nil {
		e.err = err
	}
}

// Finish says whether events are missing.
func (e *eventLog) Finish() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

func (e *eventLog) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.f.Close()
}

type resultMount struct {
	Host      string `json:"host"`
	Container string `json:"container"`
}

// resultFile is run.json. It never holds credential content, only the names of the files read.
type resultFile struct {
	SchemaVersion        int               `json:"schema_version"`
	RunID                string            `json:"run_id"`
	Profile              string            `json:"profile"`
	Argv                 []string          `json:"argv,omitempty"`
	ErrorKind            string            `json:"error_kind"`
	TurnCompleted        bool              `json:"turn_completed"`
	SessionID            string            `json:"session_id"`
	Model                string            `json:"model"`
	AccountID            string            `json:"account_id"`
	ToolsDenied          int               `json:"tools_denied"`
	SkippedLines         int               `json:"skipped_lines"`     // the sum of the next two
	UndecodableLines     int               `json:"undecodable_lines"` // not in the CLI's format
	OverlongLines        int               `json:"overlong_lines"`
	LogIncomplete        bool              `json:"log_incomplete"` // a log or events.jsonl lacks output
	Image                sandbox.ImageInfo `json:"image"`
	NetworkMode          string            `json:"network_mode"`
	EnvNames             []string          `json:"env_names"`
	CredentialEnv        []string          `json:"credential_env"`
	ExecutedToolVersions map[string]string `json:"executed_tool_versions"`
	Telemetry            *run.Telemetry    `json:"telemetry"`
	Command              string            `json:"command,omitempty"`
	ExitCode             int               `json:"exit_code"`   // -1 when it is not known
	KillReason           string            `json:"kill_reason"` // empty when the command ended by itself
	Success              bool              `json:"success"`
	Error                string            `json:"error,omitempty"`
	QuotaExceeded        bool              `json:"quota_exceeded"`
	AuthInvalid          bool              `json:"auth_invalid"`
	AuthInvalidConfirmed bool              `json:"auth_invalid_confirmed"`
	IdleTimeout          bool              `json:"idle_timeout"`
	LoopKilled           bool              `json:"loop_killed"`
	AwaitingInput        bool              `json:"awaiting_input"`
	DurationMS           int64             `json:"duration_ms"`
	ReadOnlyMounts       []resultMount     `json:"read_only_mounts"`
	ToolVersions         map[string]string `json:"tool_versions"`
	CredentialFiles      []string          `json:"credential_files"`
	WroteBack            string            `json:"wrote_back"`
	AICLICommit          commitInfo        `json:"aicli_commit"`
	SessionDir           string            `json:"session_dir,omitempty"`
}

func writeResult(path string, r resultFile) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// traceWriter writes trace.log with secrets already removed: the output is scrubbed line by line
// as it streams, so the file never holds an unscrubbed byte, whatever happens to the process.
// A secret is removed only when it is whole inside the text scrubbed at once, so complete lines
// are held back until their newline arrives (and an over-long line is cut with an overlap).
type traceWriter struct {
	mu      sync.Mutex
	f       *os.File
	s       *scrubber
	pending []byte
	wrote   bool
	err     error // the first failed write
}

// traceHoldMax bounds how much of an unfinished line is held; traceHoldTail stays unwritten when
// the limit forces a cut, so a secret straddling the cut is still seen whole later.
const (
	traceHoldMax  = 256 << 10
	traceHoldTail = 4 << 10
)

func openTrace(path string, s *scrubber) (*traceWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &traceWriter{f: f, s: s}, nil
}

// Write implements io.Writer; a failing disk never fails the run.
func (t *traceWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending = append(t.pending, p...)
	if i := bytes.LastIndexByte(t.pending, '\n'); i >= 0 {
		t.emit(t.pending[:i+1])
		t.pending = append([]byte(nil), t.pending[i+1:]...)
	}
	tail := traceHoldTail
	if len(t.s.secrets) > 0 {
		tail = max(tail, len(t.s.secrets[0]))
	}
	if len(t.pending) > max(traceHoldMax, 2*tail) {
		// Redact across the boundary before splitting. An unfinished secret
		// fits in the retained suffix, even for long opaque credentials.
		t.pending = []byte(t.s.Scrub(string(t.pending)))
		cut := max(0, len(t.pending)-tail)
		for cut > 0 && t.pending[cut]&0xC0 == 0x80 {
			cut--
		}
		t.emit(t.pending[:cut])
		t.pending = append([]byte(nil), t.pending[cut:]...)
	}
	return len(p), nil
}

func (t *traceWriter) emit(b []byte) {
	if len(b) == 0 {
		return
	}
	t.wrote = true
	if _, err := t.f.WriteString(t.s.Scrub(string(b))); err != nil && t.err == nil {
		t.err = err
	}
}

// Finish writes what is still held and, when nothing was streamed at all, the runner's own
// (already redacted) output instead. An error means that the file is incomplete.
func (t *traceWriter) Finish(fallback string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emit(t.pending)
	t.pending = nil
	if !t.wrote {
		t.emit([]byte(fallback))
	}
	if t.err != nil {
		return t.err
	}
	return t.f.Sync()
}

// Close closes the file.
func (t *traceWriter) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.f.Close()
}
