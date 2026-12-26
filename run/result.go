package run

import (
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// ErrorKind says why a run failed.
type ErrorKind string

// Values of Result.ErrorKind.
const (
	ErrorKindOutputLimit      ErrorKind = "output_limit"
	ErrorKindIdleTimeout      ErrorKind = "idle_timeout"
	ErrorKindLoop             ErrorKind = "loop"
	ErrorKindOutOfMemory      ErrorKind = "out_of_memory"
	ErrorKindAuth             ErrorKind = "auth"
	ErrorKindQuota            ErrorKind = "quota"
	ErrorKindAwaitingInput    ErrorKind = "awaiting_input"
	ErrorKindExit             ErrorKind = "exit"
	ErrorKindIncompleteStream ErrorKind = "incomplete_stream"
	ErrorKindTurnFailed       ErrorKind = "turn_failed"
	ErrorKindSessionMismatch  ErrorKind = "session_mismatch"
)

// Result is the classified outcome of a run.
type Result struct {
	// Success is true only for a clean exit with none of the failure signals below.
	Success bool
	// ExitCode is -1 when it is not known, for example because the command never started.
	ExitCode int
	// Output is the combined stdout/stderr with secrets redacted and capture blocks removed.
	Output string
	// Command is the redacted shell-quoted invocation, for logs.
	Command string
	// Error is a human-readable reason when Success is false.
	Error string
	// ErrorKind classifies a failure for callers that branch on it; empty on success. Error
	// is a fixed sentence per kind and never carries CLI output (see SafeError).
	ErrorKind ErrorKind
	// SafeError equals Error: both are safe to log and to show to a client, in every mode.
	SafeError string
	// TurnCompleted is true when a decoder reported a successful turn.
	TurnCompleted bool
	// FinalMessage is the assistant's closing message of a streamed turn (the text after its
	// last tool call), redacted. Available for decoded output.
	FinalMessage string
	// ToolsDenied counts tool calls the CLI refused in a streamed turn; a refusal is not a
	// failure of the run. CLIs whose decoder cannot tell a refusal always report 0.
	ToolsDenied int
	// ToolVersions holds the host-installed tool versions the run executed with, as the
	// toolchain wrapper reported them, plus any verified version pin.
	ToolVersions map[string]string
	// SchemaApplied is true when Request.OutputSchema was passed to the CLI.
	SchemaApplied bool
	// OutputTruncated means Output lost its middle to Request.MaxCaptureBytes; OutputLimitExceeded
	// means the runtime killed the run for writing more than its hard output limit.
	OutputTruncated     bool
	OutputLimitExceeded bool

	LoopKilled bool
	// KillReason says why the command was stopped, as one of the sandbox.KillReason constants; empty
	// when it ended by itself.
	KillReason     string
	IdleTimeoutHit bool
	// QuotaExceeded means the credential hit a rate or usage limit (transient);
	// QuotaCooldown is the parsed wait, when the CLI reported one.
	QuotaExceeded bool
	QuotaCooldown time.Duration
	// QuotaScope is what the limit covers, when the CLI said it.
	QuotaScope cli.QuotaScope
	// RateLimit holds the last rate-limit state emitted during a streamed turn, when the CLI
	// reports one (for example Claude Code's rate_limit_event), with the latest report of each window.
	RateLimit *stream.RateLimit
	// AuthInvalid means the output matches a "not authenticated" signature;
	// AuthInvalidConfirmed means it matched a profile-specific one (safe to treat as permanent).
	AuthInvalid          bool
	AuthInvalidConfirmed bool
	// AwaitingInput means the process stopped to ask a question nobody could answer.
	AwaitingInput bool

	// Files holds the CaptureFiles that existed after the run.
	Files map[string]string
	// Images are the pictures the run of an image profile left behind; see OneShotResult.Images.
	Images [][]byte
	// UpdatedCredentialFiles holds credential files the CLI rewrote during the run (a refreshed
	// token), keyed by path relative to HOME. Persist them or the next run replays a stale one.
	// They are returned even beside an error (a cancelled run). The rest of the result then says only
	// how the command ended (ExitCode, KillReason) and what it ran in, not what it did.
	UpdatedCredentialFiles map[string]string
	// SessionID is the CLI's own session/conversation ID as reported on the event stream. It
	// is set when a decoder reports one. Treat it like a
	// credential for the conversation: keep it server side.
	SessionID string
	// ReportedModel is the model the CLI said it ran, if its event stream names one.
	ReportedModel string
	// SessionMismatch is true when the run was asked to resume ResumeSessionID but the CLI did not go on
	// with that session. Either it has no such session, and SessionID is empty, or it started a
	// different one: then the run was stopped, no events were forwarded from that point, and SessionID
	// holds the unwanted session's ID, which the caller should discard. A run that ended for a reason of
	// its own before a session was named, such as a dead login, does not set it.
	SessionMismatch bool
	// SkippedLines counts the stdout lines that gave no event for one of two reasons:
	// UndecodableLines were not in the CLI's format, which may have changed, and OverlongLines were
	// longer than stream.DefaultMaxLine.
	SkippedLines, UndecodableLines, OverlongLines int
	// LogIncomplete means that Request.LogFilePath could not be written in full, for example
	// because the disk is full. It does not fail the run.
	LogIncomplete bool
	// Telemetry is set when the CLI reported usage.
	Telemetry *Telemetry
	// Image and NetworkMode are what the runtime reported it ran with (see
	// sandbox.CommandResult).
	Image, NetworkMode string
	ImageInfo          sandbox.ImageInfo
}
