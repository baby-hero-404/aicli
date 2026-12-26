package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"
)

// Network modes for CommandRequest.NetworkMode.
const (
	// NetworkModeDefault lets the runtime decide (the Docker runtime uses bridge unless
	// networking is disabled in its config).
	NetworkModeDefault = ""
	NetworkModeNone    = "none"
	NetworkModeBridge  = "bridge"
)

// HomeDir is $HOME for the sandbox image's runtime user (the
// sandbox image runs as USER "agent", not root — confirmed via
// `docker image inspect`). CLI credential injection (CredentialFiles) and
// SessionMounts must target paths under here, not /root: mounting to /root succeeds silently, but a
// CLI process running as "agent" has $HOME=/home/agent and never looks
// there, so auth always appears missing even though the mount worked.
const HomeDir = "/home/agent"

// SandboxHomeDir is an alias for HomeDir for backwards-compatibility.
const SandboxHomeDir = HomeDir

// CommandRequest describes one command to run in a sandbox.
type CommandRequest struct {
	// TaskID names the run; it picks the workspace directory when Workspace is empty.
	TaskID string
	// Workspace is the host directory mounted at /workspace.
	Workspace string
	// Command is the argv to execute.
	Command []string
	// Env is the process environment. SecretEnv is merged over it and is only allowed with
	// network egress disabled (see ValidateRequest).
	Env       map[string]string
	SecretEnv map[string]string

	// CredentialEnv holds API keys or tokens the CLI reads from the environment (names allowed
	// by profile.Profile.CredentialEnv). Unlike SecretEnv they are allowed with network egress,
	// because the CLI cannot reach its model without it; in return every name must be one the
	// request's profile lists and may not collide with Env, SecretEnv or a protected name.
	// Values are never logged by aicli.
	CredentialEnv map[string]string
	// LeaseID, if set, names the lease CredentialFiles were lent under. A Reclaimer finds the run
	// by it after a crash. Whoever sets it calls Reclaimer.Discard once changed files are stored.
	LeaseID string
	// CredentialProfile identifies the built-in credential allowlist for a custom
	// invocation. It never authorizes execution on an unconfined runtime.
	CredentialProfile string
	// NetworkMode is NetworkModeDefault, NetworkModeNone or NetworkModeBridge.
	NetworkMode string
	// Timeout is the absolute run time limit; zero means none beyond the context.
	Timeout time.Duration
	// ResizeCh optionally delivers PTY size updates for RunInteractive
	// sessions (e.g. driven by the browser terminal's container size).
	// Runtimes that don't support TTY resize may ignore it.
	ResizeCh <-chan TerminalSize
	// CredentialFiles optionally materializes decrypted CLI credential
	// payloads into the container at specific absolute paths (e.g.
	// "/home/agent/.claude/.credentials.json" -> file content), keyed by target container path.
	// Runtimes that support it must bind-mount these read-write (some CLIs
	// refresh tokens on use) and must take priority over any other
	// convenience credential mount that would target the same path.
	CredentialFiles map[string]string

	// LogsHostDir, if set, is bind-mounted read-write at the fixed container
	// path LogsContainerDir. Tools running inside the container can write logs
	// there so they survive container removal and are visible on the host
	// outside the workspace. Runtimes that don't support
	// bind mounts (e.g. StubRuntime) may ignore it.
	LogsHostDir string

	// SessionMounts defines explicit bind mounts (container absolute path -> host absolute path).
	// The caller maps specific persistence directories (like /home/agent/.claude) to isolated
	// per-account folders under its own data root. Nothing from the host user's HOME is ever
	// mounted implicitly; a run with no SessionMounts starts from the image's fresh /home/agent.
	SessionMounts map[string]string

	// LogFilePath, if set, is an absolute host path a supporting runtime
	// streams the subprocess's combined stdout/stderr into in real time
	// (io.MultiWriter alongside the buffered CommandResult.Stdout/Stderr) as
	// it runs, not just after exit — so a persistent log survives a mid-run
	// container kill. Conventionally a
	// file under LogsHostDir, but the two are independent knobs. The file (mode
	// 0600) gets the raw output, secrets included: run.Request.LogFilePath redacts.
	// A failing disk never stops the run.
	LogFilePath string

	// ReadOnlyMounts are bind mounts the sandbox cannot write: container target path -> host
	// source path, a file or a directory that must already exist. Used for CLI tools installed
	// on the host (see package toolchain). Unlike SessionMounts, nothing is created on the host.
	ReadOnlyMounts map[string]string

	// ToolVersions pins versions of host-installed CLI tools for this request (tool name ->
	// version, e.g. "agy" -> "1.4.10"). Runtimes ignore it; toolchain.Wrap reads it and turns it
	// into ReadOnlyMounts.
	ToolVersions map[string]string

	// LogWriter, if set, receives the process's stdout and stderr interleaved as produced, like
	// LogFilePath but to a writer the caller owns (for example one that scrubs secrets before
	// anything reaches disk). Writes are serialized, and none happens after Run returns. A
	// failing LogWriter never stops the run.
	LogWriter io.Writer
	// StdoutLog and StderrLog receive one stream each, as produced, under the same rules as
	// LogWriter (serialized, nothing after Run returns, a failing writer never stops the run).
	StdoutLog, StderrLog io.Writer

	// Output, if set, receives the subprocess's stdout as it is produced, in addition to
	// CommandResult.Stdout. Only stdout: stderr is not forwarded. A supporting runtime calls
	// Write from its own goroutine while Run is in progress and stops calling it before Run
	// returns; writes are not synchronized with the caller, so Output must not be shared with
	// code that reads it concurrently. Runtimes without live output (StubRuntime) write the
	// final stdout once.
	Output io.Writer

	// IdleTimeout, if > 0, overrides DefaultIdleTimeout: a supporting runtime kills the container if no
	// stdout/stderr byte is observed for this long, distinct from Timeout
	// (an absolute cap regardless of activity) — a long but genuinely
	// active run (e.g. a real 1.5h refactor that keeps printing progress)
	// never trips this, while a hung/silent process does long before
	// Timeout would fire. Zero means "use DefaultIdleTimeout", never
	// "disabled" — callers that truly want no idle enforcement (there are
	// none today) would need a distinct negative sentinel, not added since
	// unused. Runtimes without live log streaming (e.g. StubRuntime) ignore
	// it.
	IdleTimeout time.Duration

	// KillGrace is how long a runtime waits between asking the process to stop (SIGTERM to the
	// process group, or a Docker stop) and killing it, whenever it ends a run itself: idle
	// timeout, loop, output limit, timeout or cancelled context. Zero means DefaultKillGrace.
	// Docker rounds it up to whole seconds.
	KillGrace time.Duration

	// MaxOutputBytes, if > 0, is a hard limit on each of stdout and stderr: the run is killed
	// at the first byte past it and the result has OutputLimitExceeded set, KillReason
	// KillReasonOutputLimit. Use it where a partial stream must never be mistaken for a
	// complete one (a one-shot call whose stdout is one JSON document).
	MaxOutputBytes int64

	// MaxCaptureBytes, if > 0, bounds what CommandResult.Stdout and Stderr hold in memory, each:
	// the first and last half survive and the middle is replaced by a marker
	// (CommandResult.OutputTruncated). LogFilePath and Output still receive everything.
	MaxCaptureBytes int64

	// StructuredStdout says stdout is a machine-readable event stream, where a repeated line is
	// normal (identical progress or tool events). Loop detection then watches stderr only; idle
	// detection still sees both streams.
	StructuredStdout bool

	// InternalProbe marks a run aicli starts for itself, such as a `--version` check. Wrappers
	// do not count it towards health tracking of an installed tool.
	InternalProbe bool

	// Image, if non-empty, overrides the runtime's configured image for this single
	// request. Manager fills it from the detected runtime's manifest.
	Image string

	// ExtraCacheMounts are writable package-cache bind mounts (container path -> host path).
	// Manager fills them from the detected runtime manifest's cache list when it has a cache
	// root; nothing else is mounted for caches.
	ExtraCacheMounts map[string]string

	// Profile is the built-in profile ref (package profile) this request runs, set by run.Runner
	// only when the invocation is exactly the profile's own (no extra arguments or shell
	// snippets). Runtimes without isolation use it to decide whether to run; container runtimes
	// ignore it. It must never be taken from client input.
	Profile string

	// StateDir is an absolute host directory holding the run's own files (prompt, context,
	// schema, catalogs), outside the workspace. A container runtime bind-mounts it read-only at
	// the fixed container path sandbox.StateDir (read-write when StateWritable is set); the host
	// runtime links it at Layout.State. The caller creates it and removes it after the run.
	StateDir string
	// StateWritable mounts StateDir read-write, for a CLI that must write inside it.
	StateWritable bool

	// CollectDir is a directory inside the run's HOME, in the runtime's own paths, whose files are
	// returned in CommandResult.Collected once the command has ended. Only the host runtime collects;
	// the others refuse such a request.
	CollectDir string

	// WorkDir is the directory to start in, in the runtime's own paths (see Layout): the
	// workspace itself or a directory inside it. Empty means the layout's workspace.
	WorkDir string
	// Stdin, if non-nil, is written to the command's standard input from memory and the input
	// is then closed (EOF), so the command sees exactly these bytes. Nil leaves stdin closed
	// and empty, as before. Runtimes that cannot supply stdin refuse a request that sets it.
	Stdin []byte
	// StdinStream is Stdin for a command that must be answered while it runs (read its replies
	// from Output): what the reader returns is passed on at once, and its EOF closes the input.
	// Set at most one of the two. Run does not wait for a blocked Read when the command ends
	// first, so the caller must end its reader once Run has returned.
	StdinStream io.Reader

	// CacheScope namespaces the package-install caches mounted by Manager when it has
	// a cache root (see WithCacheRoot): runs with the same scope share caches, runs with
	// different scopes never do. Use a project or organization ID to keep tenants apart;
	// empty means DefaultCacheScope. Must be a plain name ([A-Za-z0-9._-], max 64).
	CacheScope string
}

// StdinReader returns what the command reads on stdin: StdinStream, or the bytes of Stdin.
func (r CommandRequest) StdinReader() io.Reader {
	if r.StdinStream != nil {
		return r.StdinStream
	}
	return bytes.NewReader(r.Stdin)
}

// DefaultIdleTimeout is the idle-activity timeout applied when
// CommandRequest.IdleTimeout is unset.
const DefaultIdleTimeout = 15 * time.Minute

// DefaultKillGrace is CommandRequest.KillGrace when it is unset.
const DefaultKillGrace = 3 * time.Second

// StateDir is the fixed in-container path CommandRequest.StateDir is bind-mounted to.
const StateDir = "/run/aicli"

// ToolsContainerRoot is where host-installed CLIs (package toolchain) are mounted read-only:
// <ToolsContainerRoot>/<tool>. ToolsProfileTarget is the PATH script mounted next to them.
const (
	ToolsContainerRoot = "/opt/aicli/tools"
	ToolsProfileTarget = "/etc/profile.d/aicli-tools.sh"
)

// LogsContainerDir is the fixed in-container path CommandRequest.LogsHostDir
// is bind-mounted to.
const LogsContainerDir = "/var/log/aicli"

// TerminalSize describes a PTY's dimensions in character cells.
type TerminalSize struct {
	Rows uint
	Cols uint
}

// CommandResult is the outcome of a Run.
type CommandResult struct {
	// ExitCode is -1 when it is not known, for example beside the error of a
	// command that could not be started.
	ExitCode int
	Stdout   string
	Stderr   string

	// UpdatedCredentialFiles holds the post-run content of every path in
	// CommandRequest.CredentialFiles whose content changed during the run
	// (e.g. a CLI silently refreshing an OAuth token on use), keyed the same
	// way as CredentialFiles (target container path -> content). Only
	// populated by runtimes where the credential mount is a live bind (not a
	// copy), so a write inside the container is visible on the host the
	// moment the container stops — nil/empty otherwise.
	UpdatedCredentialFiles map[string]string

	// Collected has the files found below CommandRequest.CollectDir, the newest last. A runtime
	// bounds their number and size and leaves out what goes beyond.
	Collected [][]byte

	// Killed is true when the runtime itself force-terminated the container
	// (idle timeout or loop detection) rather than the subprocess
	// exiting on its own. Run still returns a normal (nil-error) result
	// with whatever Stdout/Stderr was captured up to the kill — the caller
	// decides how to treat it via KillReason, same as it already does for
	// non-zero ExitCode.
	Killed bool
	// KillReason is one of the KillReason constants when Killed is true, ""
	// otherwise.
	KillReason string

	// OutputLimitExceeded is true when stdout or stderr passed CommandRequest.MaxOutputBytes
	// and the run was killed for it. Stdout and Stderr then hold the head and tail only.
	OutputLimitExceeded bool
	// OutputTruncated is true when CommandRequest.MaxCaptureBytes dropped part of Stdout or
	// Stderr. The full text is in the log file when one was requested.
	OutputTruncated bool
	// Image is the image the command ran in (its ID when the runtime could inspect it) and
	// NetworkMode the network mode it ran with, as the runtime resolved them. A runtime without
	// containers reports an empty Image and "host".
	Image, NetworkMode string
	// ImageInfo identifies the immutable image behind a possibly mutable tag.
	ImageInfo ImageInfo

	// ToolVersions holds the host-installed tool versions the run executed with (tool ->
	// version), filled in by toolchain.Wrap; nil from a bare runtime.
	ToolVersions map[string]string
}

// ImageInfo describes the requested image and the image Docker actually used.
// Locally built images may have no repository digest.
type ImageInfo struct {
	Ref        string `json:"ref"`
	ID         string `json:"id"`
	RepoDigest string `json:"repo_digest"`
}

// Values of CommandResult.KillReason.
const (
	// KillReasonIdleTimeout: no output for longer than the idle timeout.
	KillReasonIdleTimeout = "idle_timeout"
	// KillReasonLoopDetected: the same output line repeated past the loop threshold.
	KillReasonLoopDetected = "loop_detected"
	// KillReasonOOM marks a container terminated by the kernel/cgroup OOM
	// killer rather than by our own watchForStall watchdog: the process
	// receives SIGKILL externally (exit code 137) with no stallReason set,
	// so without this the run looked like a plain crash instead of a
	// resumable interruption.
	KillReasonOOM = "oom_killed"
	// KillReasonOutputLimit: stdout or stderr passed CommandRequest.MaxOutputBytes.
	KillReasonOutputLimit = "output_limit"
	// KillReasonDeadline and KillReasonCancelled: the context of the run ended. A runtime reports
	// that as its error; package run turns it into the reason.
	KillReasonDeadline  = "deadline_exceeded"
	KillReasonCancelled = "cancelled"
)

// BinaryResolver is implemented by a Runtime that can say which program a command would start,
// so a caller can cache what it learned about it (for example its --version output). The
// identity must change whenever the program a Run would execute changes: a new file, a new
// installed version, a new image. An empty identity means "cannot tell": nothing may be cached.
type BinaryResolver interface {
	BinaryIdentity(ctx context.Context, req CommandRequest, command string) (string, error)
}

// ErrNotStopped is part of a Run error when the runtime could not confirm that the command it
// started is gone, or could not read back a credential file that the command may have changed. Either
// way the login is in doubt: the command may still be using it, or hold the only copy of a new token.
var ErrNotStopped = errors.New("sandbox: could not confirm that the command stopped")

// Runtime executes sandboxed commands. sandbox/docker provides the Docker implementation.
//
// When Run fails after the command started (a cancelled ctx, a lost connection), the result, if
// any, is returned beside the error with the output seen and the credential files rewritten so far.
type Runtime interface {
	Run(ctx context.Context, req CommandRequest) (*CommandResult, error)
	RunInteractive(ctx context.Context, req CommandRequest, stdin io.Reader, stdout, stderr io.Writer) error
	Prewarm(ctx context.Context) error
}

// SessionRuntime is implemented by a Runtime that can also keep a command open on pipes rather
// than running it once to completion: start it before there is anything to send, then write and
// read turns as they become available (see run.Session, which builds the CLI-level turn protocol
// on top of this). RunInteractive does not serve this: it allocates a PTY, which echoes input and
// rewrites "\n" to "\r\n", corrupting a newline-delimited-JSON protocol. The host runtime
// (sandbox/host) implements SessionRuntime; a container runtime does not yet, so every account
// shares the host runtime's own isolation (private HOME/credential files per request) rather than
// a container per process, same as Run does today.
type SessionRuntime interface {
	Start(ctx context.Context, req CommandRequest) (Process, error)
}

// Process is one long-lived sandboxed command started by SessionRuntime.Start. The caller owns
// its lifecycle: write to Stdin, read from Stdout, and either let the process exit on its own
// (closing Stdin signals EOF) or call Kill, then always call Wait exactly once to reap it and
// collect its result.
type Process interface {
	// Stdin is the command's standard input. Lines written here must be complete (callers add
	// their own trailing "\n"); closing it signals EOF to the child.
	Stdin() io.WriteCloser
	// Stdout streams the command's standard output as the OS delivers it. Stderr is not
	// exposed; implementations capture it internally for CommandResult.Stderr, the same as Run.
	Stdout() io.Reader
	// Wait blocks until the process has exited and returns its result, in the same shape Run
	// does (ExitCode, Stderr, UpdatedCredentialFiles, Killed/KillReason). It must be called
	// exactly once, after the caller has finished reading Stdout (or killed the process) —
	// calling it concurrently with unread Stdout data may deadlock, exactly as os/exec's Wait
	// documents for a pipe obtained via StdoutPipe.
	Wait() (*CommandResult, error)
	// Kill ends the process (and, for an isolated runtime, everything it started) with reason
	// recorded in the CommandResult Wait later returns. Calling it more than once, or after the
	// process has already exited, is a no-op.
	Kill(reason string) error
}

// StubRuntime validates requests but executes nothing. Useful for local development without
// Docker; for tests prefer sandbox/sandboxmock, which records requests and scripts results.
type StubRuntime struct{}

// NewStubRuntime returns a StubRuntime.
func NewStubRuntime() *StubRuntime {
	return &StubRuntime{}
}

// RunInteractive implements Runtime and does nothing.
func (r *StubRuntime) RunInteractive(ctx context.Context, req CommandRequest, stdin io.Reader, stdout, stderr io.Writer) error {
	return nil
}

// Prewarm implements Runtime and does nothing.
func (r *StubRuntime) Prewarm(ctx context.Context) error {
	return nil
}

// Run validates req and returns a fixed successful result without executing anything.
func (r *StubRuntime) Run(ctx context.Context, req CommandRequest) (*CommandResult, error) {
	// The stub runs nothing, so treat every request as network-isolated.
	if err := ValidateRequest(req, NetworkModeNone); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	stdout := fmt.Sprintf("stub sandbox executed: %s", strings.Join(req.Command, " "))
	if req.Output != nil {
		_, _ = io.WriteString(req.Output, stdout)
	}
	return &CommandResult{
		ExitCode: 0,
		Stdout:   stdout,
		Stderr:   "",
	}, nil
}

// MergedEnv returns Env overlaid with SecretEnv and CredentialEnv, the environment a runtime passes to the process.
func (req CommandRequest) MergedEnv() map[string]string {
	env := make(map[string]string, len(req.Env)+len(req.SecretEnv)+len(req.CredentialEnv))
	maps.Copy(env, req.Env)
	maps.Copy(env, req.SecretEnv)
	maps.Copy(env, req.CredentialEnv)
	return env
}
