package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// ErrInvalidRequest marks a permanent configuration problem (missing command, bad path).
// Retrying cannot help: the same request fails identically until it is fixed.
var ErrInvalidRequest = errors.New("run: invalid request")

const (
	preflightTimeout = 30 * time.Second
	// DefaultTimeout is the wall-clock backstop when a request sets none. Stalls are caught by
	// the idle timeout, not by this cap, so it is generous: long agentic runs are normal.
	DefaultTimeout = 5 * time.Hour

	// DefaultMaxCaptureBytes is Request.MaxCaptureBytes when it is zero.
	DefaultMaxCaptureBytes = 8 << 20

	captureStart = "===AICLI_CAPTURE_START:"
	captureEnd   = "===AICLI_CAPTURE_END==="
)

// Request describes one headless CLI invocation.
type Request struct {
	// Profile is the profile ref (e.g. "claude_code") selecting output-classification rules;
	// empty or unknown refs use the generic rules.
	Profile string
	// Command and Args are the CLI to run. Args may contain {prompt_file} and {workdir}.
	Command string
	Args    []string
	// AuthCheckCommand, when set, is run by Preflight to verify the login.
	AuthCheckCommand string
	// Prompt is the task text. It is written to a file the CLI is pointed at, not passed in
	// argv, to avoid argument length and escaping limits.
	Prompt string
	// PromptViaStdin feeds the prompt over stdin instead of asking the CLI to open a file, which it
	// would show among its tool calls. With the registry's exact invocation, Claude and Codex receive
	// text and agy receives one stream-json turn. Required for openai_codex_notools.
	PromptViaStdin bool

	// Workspace is the host directory the runtime exposes to the CLI (bind-mounted at
	// /workspace in a container).
	Workspace string
	// WorkDir is the directory to run in, in the runtime's own paths (see sandbox.Layout);
	// default is the layout's workspace, /workspace in a container.
	WorkDir string
	Image   string
	Env     map[string]string
	// NetworkMode is passed to the sandbox runtime.
	NetworkMode string
	// Timeout is the absolute cap (default DefaultTimeout); IdleTimeout kills a silent
	// process (zero uses the sandbox default).
	Timeout     time.Duration
	IdleTimeout time.Duration

	// CredentialFiles maps a path relative to the sandbox HOME (e.g. ".claude/.credentials.json")
	// to its content. Paths cannot escape HOME.
	CredentialFiles map[string]string
	// SessionDir is this account's host directory for persistent CLI state (see
	// sandbox.SessionDir). When set, each of the profile's StateDirs is mounted from a
	// subdirectory of it, so logins and sessions persist across runs and accounts never share
	// state. Requires a known Profile.
	SessionDir string
	// SessionMounts maps additional container directories to host directories. Entries here
	// take precedence over the ones derived from SessionDir.
	SessionMounts map[string]string
	// ReadOnlyMounts maps container paths to host paths mounted read-only (reference material
	// for the CLI). The caller must have validated them (sandbox.CheckUserReadOnlyMount); the
	// runtime's own policy still applies.
	ReadOnlyMounts map[string]string
	// ContextFiles are extra files (relative path -> content) placed under
	// <state dir>/context (outside the workspace); the directory is exported as AICLI_CONTEXT_DIR.
	ContextFiles map[string]string
	// CaptureFiles are paths relative to WorkDir whose content is read back after the run.
	CaptureFiles []string
	// ResumeSessionID continues a previous session when the profile supports it.
	ResumeSessionID string
	// ToolVersions pins host-installed CLI versions for this run (tool -> version); empty
	// means each tool's current version. It only has an effect when the runtime is wrapped with
	// toolchain.Wrap. Set it from server-side state, never from client input.
	ToolVersions map[string]string
	// ExtraArgs are appended after Args and any resume arguments.
	ExtraArgs []string
	// Setup and Cleanup are shell snippets run before the CLI and after it; Cleanup always runs.
	Setup, Cleanup string
	// OnEvent, if set, receives the CLI's output as normalized events while it runs. The
	// profile must support streaming (profile.Profile.StreamArgs) or Run fails with
	// ErrInvalidRequest. The CLI is switched to its streaming output format, so Result.Output
	// then holds NDJSON events rather than a JSON summary. Events are redacted before they are
	// passed on and never carry the CLI's session ID (see Result.SessionID). OnEvent is called
	// from the runtime's output goroutine, one event at a time, and is not called after Run
	// returns.
	OnEvent func(stream.Event)
	// OnSession, if set, is told the CLI's session ID as soon as the event stream names it, and again
	// if a later event corrects it. When the run resumes a session it is only called for that one. It
	// runs on the output goroutine, so the CLI waits for it.
	OnSession func(id string)
	// OnDecodedEvent observes events without changing argv. The final arguments determine
	// whether stdout has a decoder (plain text produces no events); when it has one, the run
	// is classified from the stream whether or not any callback is set (completed turn, no
	// undecodable line). It cannot be combined with OnEvent.
	OnDecodedEvent func(stream.Event)
	// StdoutLog and StderrLog receive each stream as produced, unredacted (see
	// sandbox.CommandRequest.StdoutLog). A caller that persists them must scrub them first.
	StdoutLog, StderrLog io.Writer

	// CredentialEnv holds API keys or tokens passed to the CLI as environment variables. Each
	// name must be one the profile lists (profile.Profile.CredentialEnv); anything else is
	// rejected with ErrInvalidRequest. The values are removed from Result.Output, events and
	// logs by exact value as well as by shape.
	CredentialEnv map[string]string
	// Model asks the CLI for a specific model and OutputSchema (a JSON object) for a structured
	// final answer, when the CLI's adapter supports the flag. Both come from trusted code, never
	// from a client request. A profile without OutputSchemaFlag runs without the schema and
	// reports SchemaApplied false.
	Model        string
	OutputSchema json.RawMessage
	// Effort sets the CLI's reasoning effort: one of the levels its adapter declares
	// (cli.Capabilities.Efforts), else ErrInvalidRequest. Empty keeps the CLI's default.
	Effort string
	// EffortListed says that the CLI itself lists Effort for Model, so it need not be one of the
	// adapter's own levels.
	EffortListed bool
	// CLIVersion, when set, is the only CLI version that may get the prompt: any other fails with
	// ErrVersionMismatch before anything is sent.
	CLIVersion string
	// MaxOutputBytes, if > 0, kills the run that writes more than this to stdout or stderr
	// (see sandbox.CommandRequest.MaxOutputBytes).
	MaxOutputBytes int64

	// MaxCaptureBytes bounds the output Run keeps in memory, per stream: the head and tail
	// survive and Result.OutputTruncated is set. Zero means DefaultMaxCaptureBytes, negative
	// means unbounded. LogFilePath, LogsHostDir and OnEvent still see everything.
	MaxCaptureBytes int64

	// TaskID names the run for the sandbox runtime (workspace naming, logs).
	TaskID string
	// LeaseID names the account lease CredentialFiles come from, so that the run can be found
	// after a crash (see sandbox.Reclaimer). account.Pool sets it. Whoever sets it calls Discard
	// after storing UpdatedCredentialFiles: until then the runtime may keep them, also in SessionDir.
	LeaseID     string
	LogsHostDir string
	// LogFilePath is an absolute host path that stdout and stderr are appended to while the command
	// runs. Credentials and secret-shaped strings are removed first; the file (mode 0600) still holds
	// what the CLI said, so treat it as private. A failing disk never stops the run.
	LogFilePath string
	// LogWriter receives stdout and stderr as produced (see sandbox.CommandRequest.LogWriter).
	// What it receives is raw: a caller that persists it must scrub it first.
	LogWriter io.Writer
}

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
	// AuthInvalid means the output matches a "not authenticated" signature;
	// AuthInvalidConfirmed means it matched a profile-specific one (safe to treat as permanent).
	AuthInvalid          bool
	AuthInvalidConfirmed bool
	// AwaitingInput means the process stopped to ask a question nobody could answer.
	AwaitingInput bool

	// Files holds the CaptureFiles that existed after the run.
	Files map[string]string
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
	// SessionMismatch is true when the run was asked to resume ResumeSessionID but the CLI
	// started a different session (agy does this without any error for an unknown ID). The run
	// was stopped, no events were forwarded from that point, and SessionID holds the unwanted
	// new session's ID, which the caller should discard. Missing confirmation
	// in a structured run also sets SessionMismatch.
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

// Runner runs CLIs on a sandbox runtime.
type Runner struct {
	Runtime sandbox.Runtime
	// CLIs holds the CLI adapters and profiles. Nil means the built-in ones (cli/builtin).
	// Every vendor-specific behavior is reached through it; Runner never names a CLI.
	CLIs *cli.Registry
	// StateRoot is the host directory under which each run's private state directory (prompt,
	// context files, CLI catalog) is created. Empty means the system temporary directory. It
	// must not be inside a workspace.
	StateRoot string

	verMu    sync.Mutex
	verified map[string]string // binary identity -> version its --version reported
}

// registry returns r.CLIs, or the built-in registry when it is nil.
func (r *Runner) registry() (*cli.Registry, error) {
	if r.CLIs != nil {
		return r.CLIs, nil
	}
	reg, err := builtin.New()
	if err != nil {
		return nil, fmt.Errorf("run: built-in CLI registry: %w", err)
	}
	return reg, nil
}

// Capabilities returns the per-run choices (model, effort levels) of the profile ref's CLI;
// false for an unknown ref or an unusable registry.
func (r *Runner) Capabilities(ref string) (cli.Capabilities, bool) {
	reg, err := r.registry()
	if err != nil {
		return cli.Capabilities{}, false
	}
	return reg.Capabilities(ref)
}

// layout returns where the runtime places req's workspace and HOME.
func (r *Runner) layout(req Request) (sandbox.Layout, error) {
	l, err := sandbox.LayoutOf(r.Runtime, sandbox.CommandRequest{TaskID: req.TaskID, Workspace: req.Workspace})
	if err != nil {
		return sandbox.Layout{}, fmt.Errorf("%w: sandbox layout: %w", ErrInvalidRequest, err)
	}
	return l, nil
}

// registryRun returns req.Profile when the CLI invocation Run builds is exactly the built-in
// profile's own: same command and arguments, and no caller-supplied extra arguments or shell
// snippets. Otherwise it returns "". The result is sandbox.CommandRequest.Profile, which runtimes
// without isolation use to decide whether a run is allowed, so anything that could change what
// the CLI does must make it empty.
func registryRun(req Request) string {
	p, ok := profileset.Lookup(req.Profile)
	if !ok || req.Command != p.Command || !slices.Equal(req.Args, p.Args) {
		return ""
	}
	if len(req.ExtraArgs) > 0 || req.Setup != "" || req.Cleanup != "" {
		return ""
	}
	return req.Profile
}

// registryPreflight is registryRun for Preflight, which runs the profile's auth check instead of
// its arguments.
func registryPreflight(req Request) string {
	p, ok := profileset.Lookup(req.Profile)
	if !ok || req.Command != p.Command || req.AuthCheckCommand != p.AuthCheckCommand {
		return ""
	}
	return req.Profile
}

// sessionLayout returns the mounts and environment that keep the profile's state in place:
// the profile's StateEnv (so the CLI writes only inside its StateDirs) and, when SessionDir is
// set, one mount per StateDir. Explicit Env and SessionMounts entries win.
func sessionLayout(req Request, layout sandbox.Layout, reg *cli.Registry) (map[string]string, map[string]string, error) {
	p, _, known := reg.Lookup(req.Profile)
	if req.SessionDir != "" {
		if !known {
			return nil, nil, fmt.Errorf("%w: SessionDir needs a known profile, got %q", ErrInvalidRequest, req.Profile)
		}
		if !filepath.IsAbs(req.SessionDir) {
			return nil, nil, fmt.Errorf("%w: SessionDir must be an absolute host path", ErrInvalidRequest)
		}
	}

	env := withDefaults(layout.Home, nil)
	if known {
		for k, v := range p.Env(layout.Home) {
			env[k] = v
		}
	}
	var stateEnv map[string]string
	if known {
		stateEnv = p.Env(layout.Home)
	}
	for k, v := range req.Env {
		if sandbox.ProtectedEnvName(k, stateEnv) {
			return nil, nil, fmt.Errorf("%w: environment variable %q is set by aicli and cannot be overridden", ErrInvalidRequest, k)
		}
		env[k] = v
	}
	env["CI"] = "1" // never let a CLI think it may prompt

	var mounts map[string]string
	if req.SessionDir != "" {
		mounts = make(map[string]string, len(p.StateDirs)+len(req.SessionMounts))
		for _, dir := range p.StateDirs {
			host := filepath.Join(req.SessionDir, filepath.FromSlash(dir))
			if err := os.MkdirAll(host, 0o755); err != nil {
				return nil, nil, fmt.Errorf("run: create session state dir: %w", err)
			}
			mounts[layout.Home+"/"+dir] = host
		}
	}
	if len(req.SessionMounts) > 0 && mounts == nil {
		mounts = make(map[string]string, len(req.SessionMounts))
	}
	for k, v := range req.SessionMounts {
		mounts[k] = v
	}
	return mounts, env, nil
}

// CheckResult is what Check found out about a login.
type CheckResult struct {
	// Warning is non-empty when the check could not be strict (no auth check configured).
	Warning string
	// Checked is true when an auth check command ran and exited 0.
	Checked bool
	// ExitCode is the auth check's exit status.
	ExitCode int
	// AuthInvalid means the check's output says "not authenticated"; AuthInvalidConfirmed that it
	// matched a vendor-specific signature, so the login is dead and not just doubtful. A check
	// that exited non-zero (Checked is false) sets both only for such a signature.
	AuthInvalid, AuthInvalidConfirmed bool
	// UpdatedCredentialFiles holds login files the check rewrote (a refreshed token), keyed by
	// path relative to HOME. Keep them or the next run replays a stale one.
	UpdatedCredentialFiles map[string]string
}

// OK reports whether the login passed: the check ran, exited 0 and did not report a logout.
func (c *CheckResult) OK() bool { return c.Checked && !c.AuthInvalid }

// Preflight verifies that the CLI binary exists in the sandbox and, when AuthCheckCommand is set,
// that the login is valid. A non-empty warning means the check could not be strict (no
// auth check configured); err is non-nil when the run should not proceed.
func (r *Runner) Preflight(ctx context.Context, req Request) (warning string, err error) {
	res, err := r.Check(ctx, req)
	if err != nil {
		return "", err
	}
	switch {
	case res.Warning != "":
		return res.Warning, nil
	case res.Checked && res.AuthInvalid:
		return "", fmt.Errorf("run: auth check reports not authenticated")
	case !res.Checked && res.ExitCode != 0:
		return "", fmt.Errorf("run: auth check exited %d", res.ExitCode)
	}
	return "", nil
}

// Check is Preflight with the details: it reports how the login check ended instead of turning
// it into an error. err is set only when the check could not run (an invalid request, a sandbox
// failure, a missing binary). Request.CredentialEnv is passed to the auth check like in Run.
func (r *Runner) Check(ctx context.Context, req Request) (*CheckResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalidRequest)
	}
	layout, err := r.layout(req)
	if err != nil {
		return nil, err
	}
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	if err := checkCredentialEnv(reg, req); err != nil {
		return nil, err
	}
	mounts, env, err := sessionLayout(req, layout, reg)
	if err != nil {
		return nil, err
	}
	creds := credentialTargets(layout.Home, req.CredentialFiles)
	base := sandbox.CommandRequest{
		TaskID: req.TaskID, LeaseID: req.LeaseID, Workspace: req.Workspace, Image: req.Image,
		NetworkMode: req.NetworkMode, Timeout: preflightTimeout, CredentialFiles: creds,
		SessionMounts: mounts, ToolVersions: req.ToolVersions, Profile: registryPreflight(req),
		CredentialEnv: req.CredentialEnv, CredentialProfile: req.Profile,
	}

	check := base
	check.Command = []string{"bash", "-lc", "command -v " + shellQuote(req.Command) + " >/dev/null 2>&1"}
	check.Env = map[string]string{"CI": "1", "HOME": layout.Home}
	res, err := r.Runtime.Run(ctx, check)
	if err != nil {
		return nil, fmt.Errorf("run: preflight failed to run: %w", err)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("run: command %q not found in sandbox", req.Command)
	}

	if strings.TrimSpace(req.AuthCheckCommand) == "" {
		if len(req.Env) == 0 {
			return &CheckResult{Warning: "no auth check command and no env configured: authentication is not verified, so a stale token fails mid-run instead of at preflight"}, nil
		}
		return &CheckResult{}, nil
	}

	auth := base
	auth.Command = []string{"bash", "-lc", req.AuthCheckCommand}
	auth.Env = env
	authRes, err := r.Runtime.Run(ctx, auth)
	if err != nil {
		if files := refreshedLogin(layout.Home, authRes); len(files) > 0 {
			return &CheckResult{UpdatedCredentialFiles: files}, fmt.Errorf("run: auth check failed to run: %w", err)
		}
		return nil, fmt.Errorf("run: auth check failed to run: %w", err)
	}
	out := &CheckResult{ExitCode: authRes.ExitCode, UpdatedCredentialFiles: relativeToHome(layout.Home, authRes.UpdatedCredentialFiles)}
	if authRes.ExitCode != 0 {
		// `agy models` and `codex login status` exit non-zero for a dead login. The same exit
		// also covers a network fault, so only the vendor's own signature counts here. With a login in
		// the environment the answer is not about it: `codex login status` ignores CODEX_API_KEY.
		if len(req.CredentialEnv) == 0 && reg.DetectAuthInvalid(req.Profile, joinOutput(authRes.Stdout, authRes.Stderr)) == rules.AuthInvalidConfirmed {
			out.AuthInvalid, out.AuthInvalidConfirmed = true, true
		}
		return out, nil
	}
	out.Checked = true
	// Some CLIs' status commands exit 0 regardless of login state and report it in their output,
	// so exit code alone would let a logged-out credential through. The output is the
	// command's own small response, so any confidence level blocks here.
	switch reg.DetectAuthInvalid(req.Profile, joinOutput(authRes.Stdout, authRes.Stderr)) {
	case rules.AuthInvalidNone:
	case rules.AuthInvalidConfirmed:
		out.AuthInvalid, out.AuthInvalidConfirmed = true, true
	default:
		out.AuthInvalid = true
	}
	return out, nil
}

// checkCredentialEnv rejects CredentialEnv names the profile does not list.
func checkCredentialEnv(reg *cli.Registry, req Request) error {
	p, _, known := reg.Lookup(req.Profile)
	if !known {
		if len(req.CredentialEnv) == 0 {
			return nil
		}
		return fmt.Errorf("%w: CredentialEnv needs a known profile, got %q", ErrInvalidRequest, req.Profile)
	}
	for name := range req.Env {
		if slices.Contains(p.CredentialEnv, name) {
			return fmt.Errorf("%w: use CredentialEnv for %q", ErrInvalidRequest, name)
		}
	}
	for name, value := range req.CredentialEnv {
		if value == "" || !slices.Contains(p.CredentialEnv, name) || sandbox.ProtectedEnvName(name, p.StateEnv) {
			return fmt.Errorf("%w: %q is not a credential variable of profile %q", ErrInvalidRequest, name, req.Profile)
		}
	}
	return nil
}

// ErrVersionMismatch means a profile pins a CLI version and the binary that would run does not
// report it, or its version could not be determined. It is returned before the prompt is sent.
var ErrVersionMismatch = errors.New("run: CLI version does not match the profile's pinned version")

// versionProbeTimeout and versionProbeMaxOutput bound the `--version` run.
const (
	versionProbeTimeout   = 30 * time.Second
	versionProbeMaxOutput = 64 << 10
)

// verifyVersion checks, before anything is sent, that the CLI is the version want (see probeVersion).
func (r *Runner) verifyVersion(ctx context.Context, req Request, ref, want string, adapter cli.Adapter, layout sandbox.Layout) error {
	probe := versionProbe(req, ref, layout)
	got, err := r.probeVersion(ctx, probe, ref, adapter)
	switch {
	case errors.Is(err, errNoVersion):
		return fmt.Errorf("%w: %w", ErrVersionMismatch, err)
	case err != nil:
		return err
	}
	if got != want {
		return fmt.Errorf("%w: profile %q needs version %s, %q reports %s", ErrVersionMismatch, ref, want, req.Command, got)
	}
	return nil
}

// errNoVersion means that `<cli> --version` ran and did not tell a version.
var errNoVersion = errors.New("run: the CLI did not report its version")

func versionProbe(req Request, ref string, layout sandbox.Layout) sandbox.CommandRequest {
	return sandbox.CommandRequest{
		TaskID: req.TaskID, Workspace: req.Workspace, Image: req.Image, NetworkMode: req.NetworkMode,
		Command: []string{req.Command, "--version"}, Env: map[string]string{"CI": "1", "HOME": layout.Home},
		Timeout: versionProbeTimeout, ToolVersions: req.ToolVersions, Profile: ref,
		InternalProbe: true, MaxOutputBytes: versionProbeMaxOutput,
	}
}

// probeVersion runs `<command> --version` through the runtime (an internal probe, so health tracking
// ignores it) and parses the answer with the adapter. A runtime that can name the binary
// (sandbox.BinaryResolver) gets the answer cached per binary identity; any other runtime is probed
// every time.
func (r *Runner) probeVersion(ctx context.Context, probe sandbox.CommandRequest, ref string, adapter cli.Adapter) (string, error) {
	command := probe.Command[0]
	key := ""
	if rr, ok := r.Runtime.(sandbox.BinaryResolver); ok {
		if id, err := rr.BinaryIdentity(ctx, probe, command); err == nil && id != "" {
			key = ref + "|" + id
		}
	}
	if key != "" {
		r.verMu.Lock()
		got, cached := r.verified[key]
		r.verMu.Unlock()
		if cached {
			return got, nil
		}
	}
	res, err := r.Runtime.Run(ctx, probe)
	if err != nil {
		return "", fmt.Errorf("run: version probe of %q: %w", command, err)
	}
	if res.ExitCode != 0 || res.Killed || res.OutputLimitExceeded {
		return "", fmt.Errorf("%w: %q --version exited %d", errNoVersion, command, res.ExitCode)
	}
	v, ok := adapter.ParseVersion([]byte(joinOutput(res.Stdout, res.Stderr)))
	if !ok {
		return "", fmt.Errorf("%w: no version in the output of %q --version", errNoVersion, command)
	}
	if key != "" {
		r.verMu.Lock()
		if r.verified == nil {
			r.verified = map[string]string{}
		}
		r.verified[key] = v
		r.verMu.Unlock()
	}
	return v, nil
}

// Run executes the CLI and classifies the outcome. A non-nil error means the run could not be
// carried out (bad request, sandbox failure); a CLI that ran and failed is reported in the Result.
func (r *Runner) Run(ctx context.Context, req Request) (result *Result, _ error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalidRequest)
	}
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	registered := registryRun(req)
	var (
		prof    profile.Profile
		adapter cli.Adapter
	)
	if registered != "" {
		prof, adapter, _ = reg.Lookup(registered)
		if prof.NoTools && (req.ResumeSessionID != "" || req.SessionDir != "" || len(req.SessionMounts) != 0 ||
			(!req.PromptViaStdin && !slices.ContainsFunc(prof.Args, hasPromptFile))) {
			return nil, fmt.Errorf("%w: %s is a no-tools profile: it needs its prompt on stdin and a private HOME without session state", ErrInvalidRequest, registered)
		}
	}
	if err := checkCredentialEnv(reg, req); err != nil {
		return nil, err
	}
	if req.Model != "" && !model.ValidID(req.Model) {
		return nil, fmt.Errorf("%w: model name %q is not acceptable", ErrInvalidRequest, req.Model)
	}
	if req.EffortListed && !model.ValidID(req.Effort) {
		return nil, fmt.Errorf("%w: effort is not acceptable", ErrInvalidRequest)
	}
	if req.Effort != "" && !req.EffortListed {
		if caps, ok := reg.Capabilities(req.Profile); !ok || !slices.Contains(caps.Efforts, req.Effort) {
			return nil, fmt.Errorf("%w: effort %q is not supported by profile %q", ErrInvalidRequest, req.Effort, req.Profile)
		}
	}
	if len(req.OutputSchema) > 0 {
		var obj map[string]any
		if json.Unmarshal(req.OutputSchema, &obj) != nil || obj == nil {
			return nil, fmt.Errorf("%w: OutputSchema must be a JSON object", ErrInvalidRequest)
		}
	}
	redactor := newValueRedactor(req.CredentialEnv, req.CredentialFiles)
	var sink *eventSink
	if req.OnDecodedEvent != nil && req.OnEvent != nil {
		return nil, fmt.Errorf("%w: OnEvent and OnDecodedEvent cannot both be set", ErrInvalidRequest)
	}
	onEvent := req.OnEvent
	if req.OnDecodedEvent != nil {
		onEvent = req.OnDecodedEvent
	}
	layout, err := r.layout(req)
	if err != nil {
		return nil, err
	}
	workDir := req.WorkDir
	if workDir == "" {
		workDir = layout.Workspace
	}
	if req.Workspace == "" {
		return nil, fmt.Errorf("%w: workspace is required", ErrInvalidRequest)
	}
	if workDir != layout.Workspace && !strings.HasPrefix(workDir, layout.Workspace+"/") {
		return nil, fmt.Errorf("%w: work directory %q is outside the workspace mount %q", ErrInvalidRequest, workDir, layout.Workspace)
	}
	if layout.State == "" {
		return nil, fmt.Errorf("%w: the runtime has no state directory", ErrInvalidRequest)
	}
	promptFile := layout.State + "/prompt.md"

	// The run's own files live outside the workspace, so a repository never sees them and a
	// pre-existing directory of the caller's is never touched. The parent is private; the state
	// directory itself is world-readable so a container user with another UID can read it.
	stateRoot, err := os.MkdirTemp(r.StateRoot, "aicli-state-")
	if err != nil {
		return nil, fmt.Errorf("run: create state dir: %w", err)
	}
	defer os.RemoveAll(stateRoot)
	hostState := filepath.Join(stateRoot, "state")
	if err := os.Mkdir(hostState, 0o755); err != nil {
		return nil, fmt.Errorf("run: create state dir: %w", err)
	}

	if err := writeContext(filepath.Join(hostState, "context"), req.ContextFiles); err != nil {
		return nil, err
	}
	input := []byte(req.Prompt)
	baseArgs := req.Args
	if req.PromptViaStdin {
		// A built-in invocation may need its own argv for stdin input (codex takes "-", agy's -p
		// consumes a value and only stream-json reads stdin). A setup or cleanup does not change that.
		if p, a, ok := reg.Lookup(req.Profile); ok && req.Command == p.Command && slices.Equal(req.Args, p.Args) {
			if sp, ok := a.(cli.StdinPrompter); ok {
				var err error
				if baseArgs, input, err = sp.StdinPrompt(req.Profile, p, req.Args, req.Prompt); err != nil {
					return nil, fmt.Errorf("run: encode stdin: %w", err)
				}
			}
		}
	}
	// Arguments that still name the prompt file mean that the CLI reads the file instead.
	viaStdin := req.PromptViaStdin && !slices.ContainsFunc(baseArgs, hasPromptFile)
	// A stdin run with nothing to script needs no shell and no prompt file: the CLI is started
	// directly and the prompt is handed over in memory.
	direct := viaStdin && req.Setup == "" && req.Cleanup == "" && len(req.CaptureFiles) == 0
	if !direct {
		if err := os.WriteFile(filepath.Join(hostState, "prompt.md"), input, 0o644); err != nil {
			return nil, fmt.Errorf("run: write prompt file: %w", err)
		}
	}

	args := make([]string, 0, len(baseArgs)+len(req.ExtraArgs)+2)
	for _, a := range baseArgs {
		a = strings.ReplaceAll(a, "{prompt_file}", promptFile)
		a = strings.ReplaceAll(a, "{state_dir}", layout.State)
		a = strings.ReplaceAll(a, "{workdir}", workDir)
		args = append(args, a)
	}
	schemaApplied := false
	if req.Model != "" || req.Effort != "" || len(req.OutputSchema) > 0 {
		mp, ma, known := reg.Lookup(req.Profile)
		if !known {
			return nil, fmt.Errorf("%w: Model, Effort and OutputSchema need a known profile, got %q", ErrInvalidRequest, req.Profile)
		}
		if req.Model != "" {
			ms, ok := ma.(cli.ModelSelector)
			if !ok {
				return nil, fmt.Errorf("%w: model: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			var err error
			if args, err = ms.WithModel(args, req.Model); err != nil {
				return nil, fmt.Errorf("%w: model: %v", ErrInvalidRequest, err)
			}
		}
		if req.Effort != "" {
			es, ok := ma.(cli.EffortSelector)
			if !ok {
				return nil, fmt.Errorf("%w: effort: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			var err error
			if args, err = es.WithEffort(args, req.Effort); err != nil {
				return nil, fmt.Errorf("%w: effort: %v", ErrInvalidRequest, err)
			}
		}
		if len(req.OutputSchema) > 0 && mp.OutputSchemaFlag != "" {
			sd, ok := ma.(cli.SchemaDeliverer)
			if !ok {
				return nil, fmt.Errorf("%w: output schema: %w", ErrInvalidRequest, cli.ErrUnsupported)
			}
			value, err := schemaValue(mp, req.OutputSchema, hostState, layout.State)
			if err != nil {
				return nil, err
			}
			if args, err = sd.WithOutputSchema(mp, args, value); err != nil {
				return nil, fmt.Errorf("%w: output schema: %v", ErrInvalidRequest, err)
			}
			schemaApplied = true
		}
	}
	sp, sa, known := reg.Lookup(req.Profile)
	if req.OnEvent != nil {
		st, ok := sa.(cli.Streamer)
		if !known || !ok {
			return nil, errNoStreaming(req.Profile)
		}
		var err error
		if args, err = st.StreamingArgs(sp, args); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
	}
	if req.ResumeSessionID != "" {
		var err error
		if args, err = reg.ResumeInvocation(req.Profile, req.ResumeSessionID, args); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
	}
	args = append(args, req.ExtraArgs...)
	if known {
		if dec, ok := cli.DecoderFor(sa, args); ok {
			sink = &eventSink{decoder: dec, onEvent: onEvent, expected: req.ResumeSessionID, redactor: redactor, onSession: req.OnSession}
		} else if req.OnEvent != nil {
			return nil, errNoStreaming(req.Profile)
		}
	}

	invocation := make([]string, 0, len(args)+1)
	invocation = append(invocation, shellQuote(req.Command))
	for _, a := range args {
		invocation = append(invocation, shellQuote(a))
	}
	if viaStdin && !direct {
		invocation = append(invocation, "<", shellQuote(promptFile))
	}
	quoted := strings.Join(invocation, " ")

	if sp, ok := adapter.(cli.StatePreparer); ok {
		if err := sp.PrepareState(registered, prof, cli.StateRequest{Model: req.Model}, hostState); err != nil {
			return nil, fmt.Errorf("run: prepare CLI state: %w", err)
		}
	}
	command := append([]string{req.Command}, args...)
	var stdin []byte
	if direct {
		stdin = input
		if stdin == nil {
			stdin = []byte{}
		}
	} else {
		var capture strings.Builder
		for _, rel := range req.CaptureFiles {
			abs := workDir + "/" + strings.TrimPrefix(rel, "/")
			fmt.Fprintf(&capture, " ; echo %s ; if [ -f %s ]; then base64 %s; fi ; echo %s",
				shellQuote(captureStart+rel), shellQuote(abs), shellQuote(abs), shellQuote(captureEnd))
		}
		setup := ""
		if req.Setup != "" {
			setup = req.Setup + " && "
		}
		cleanup := ""
		if req.Cleanup != "" {
			cleanup = req.Cleanup + "; "
		}
		script := fmt.Sprintf("cd %s && %s%s; status=$?%s; %sexit $status",
			shellQuote(workDir), setup, quoted, capture.String(), cleanup)
		command = []string{"bash", "-lc", script}
	}

	mounts, env, err := sessionLayout(req, layout, reg)
	if err != nil {
		return nil, err
	}
	if len(req.ContextFiles) > 0 {
		env["AICLI_CONTEXT_DIR"] = layout.State + "/context"
	}
	if registered == "" && req.CLIVersion != "" {
		return nil, fmt.Errorf("%w: a CLI version needs a registered profile", ErrInvalidRequest)
	}
	for _, want := range []string{prof.PinnedVersion, req.CLIVersion} {
		if registered != "" && want != "" {
			if err := r.verifyVersion(ctx, req, registered, want, adapter, layout); err != nil {
				return nil, err
			}
		}
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	creds := credentialTargets(layout.Home, req.CredentialFiles)

	sreq := sandbox.CommandRequest{
		TaskID: req.TaskID, LeaseID: req.LeaseID, Workspace: req.Workspace, Image: req.Image,
		Command: command, Stdin: stdin, StateDir: hostState, Env: env, NetworkMode: req.NetworkMode,
		Timeout: timeout, IdleTimeout: req.IdleTimeout, CredentialFiles: creds,
		SessionMounts: mounts, ReadOnlyMounts: req.ReadOnlyMounts, LogsHostDir: req.LogsHostDir, LogWriter: req.LogWriter,
		StdoutLog: req.StdoutLog, StderrLog: req.StderrLog,
		ToolVersions: req.ToolVersions, Profile: registered, WorkDir: workDir,
		CredentialEnv: req.CredentialEnv, CredentialProfile: req.Profile, MaxOutputBytes: req.MaxOutputBytes,
		MaxCaptureBytes: captureLimit(req.MaxCaptureBytes), StructuredStdout: sink != nil,
	}
	if req.LogFilePath != "" {
		log, err := openLogFile(req.LogFilePath, redactor, req.LogWriter)
		if err != nil {
			return nil, err
		}
		defer func() {
			if log.Close() != nil && result != nil {
				result.LogIncomplete = true
			}
		}()
		sreq.LogWriter = log
	}
	var lines *stream.LineWriter
	if sink != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		sink.onMismatch = cancel
		lines = stream.NewLineWriter(0, sink.line)
		sreq.Output = lines
	}
	aliases := stagedAliases(sp.CredentialAliases, req.CredentialFiles)
	if err := removeStagedLogins(req.SessionDir, aliases); err != nil {
		return nil, err
	}
	out, err := r.Runtime.Run(ctx, sreq)
	out, aerr := adoptLoginAliases(req.SessionDir, layout.Home, aliases, creds, out)
	err = errors.Join(err, aerr)
	// The runtime stages a login into the session mount and does not remove it; whatever the
	// run's outcome, the token must not stay in a directory the caller keeps between turns. Only a
	// file that may be the one copy of a login, or still in use, waits for the lease holder's Discard.
	if !r.heldForLease(req, out, err) {
		if cerr := removeStagedLogins(req.SessionDir, req.CredentialFiles); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	if sink != nil {
		lines.Flush()
		sink.flushText()
		if sink.mismatch {
			// The run was cut short on purpose, so whatever the runtime returned is moot.
			const msg = "run: the CLI started a different session than the one to resume"
			return &Result{
				SessionMismatch: true, SessionID: sink.sessionID, ErrorKind: ErrorKindSessionMismatch, Error: msg, SafeError: msg,
				UpdatedCredentialFiles: refreshedLogin(layout.Home, out),
			}, notStopped(err)
		}
	}
	if err != nil {
		// The CLI may have redeemed its token before it was stopped, so the new one must reach the
		// caller although the run failed.
		var res *Result
		if out != nil {
			res = &Result{
				ErrorKind: ErrorKindError, Error: "the run did not complete", SafeError: "the run did not complete",
				ExitCode: out.ExitCode, KillReason: stopReason(out, err), UpdatedCredentialFiles: refreshedLogin(layout.Home, out),
				Image: out.Image, NetworkMode: out.NetworkMode, ImageInfo: out.ImageInfo, ToolVersions: out.ToolVersions,
			}
		}
		return res, fmt.Errorf("run: sandbox run failed: %w", err)
	}
	var st *streamState
	if sink != nil {
		st = &streamState{completed: sink.completed, failed: sink.failed, skipped: sink.skipped + lines.Dropped(),
			final: sink.final.String(), denied: sink.denied, diagnostic: sink.failureDetail(), forbiddenTool: sp.NoTools && sink.toolSeen}
	}
	res := classify(reg, req, layout.Home, out, quoted, st)
	res.Output, res.Command, res.FinalMessage = redactor.redact(res.Output), redactor.redact(res.Command), redactor.redact(res.FinalMessage)
	if prof.PinnedVersion != "" && res.ToolVersions[prof.CLI] == "" {
		versions := make(map[string]string, len(res.ToolVersions)+1)
		maps.Copy(versions, res.ToolVersions)
		versions[prof.CLI] = prof.PinnedVersion
		res.ToolVersions = versions
	}
	res.SchemaApplied = schemaApplied
	res.Image, res.NetworkMode, res.ImageInfo = out.Image, out.NetworkMode, out.ImageInfo
	if sink != nil {
		res.SessionID, res.ReportedModel = sink.sessionID, sink.model
		res.UndecodableLines, res.OverlongLines = sink.skipped, lines.Dropped()
		res.SkippedLines = res.UndecodableLines + res.OverlongLines
		if req.ResumeSessionID != "" && sink.sessionID == "" {
			res.SessionMismatch = true
			if !res.Success {
				return res, nil
			}
			const msg = "the CLI did not report the session ID of a resumed run"
			res.Success, res.ErrorKind, res.Error, res.SafeError = false, ErrorKindSessionMismatch, msg, msg
		}
	}
	return res, nil
}

// refreshedLogin returns the login files the CLI rewrote, keyed relative to home; out may be nil.
func refreshedLogin(home string, out *sandbox.CommandResult) map[string]string {
	if out == nil {
		return nil
	}
	return relativeToHome(home, out.UpdatedCredentialFiles)
}

// stopReason says why a command was stopped that the runtime returned out and err for.
func stopReason(out *sandbox.CommandResult, err error) string {
	switch {
	case out.KillReason != "":
		return out.KillReason
	case errors.Is(err, context.DeadlineExceeded):
		return sandbox.KillReasonDeadline
	case errors.Is(err, context.Canceled):
		return sandbox.KillReasonCancelled
	}
	return ""
}

// notStopped returns err only when it says that the command may still be running.
func notStopped(err error) error {
	if errors.Is(err, sandbox.ErrNotStopped) {
		return fmt.Errorf("run: %w", err)
	}
	return nil
}

// streamState is what the event stream of a structured run reported.
type streamState struct {
	diagnostic        string
	forbiddenTool     bool
	completed, failed bool
	skipped           int
	final             string
	denied            int
}

// classify works out how a run ended. st is nil unless the run's stdout was an event stream;
// st.completed means the CLI's event stream reported a
// successful turn: with a clean exit as well, the output is the assistant's own text and tool
// output (a reply about HTTP 429 or "401 Unauthorized"), so the failure signatures are not
// searched for in it.
//
// With a stream, a repeated stdout line is normal, so the post-run loop check looks at stderr
// only, as the runtime's live watchdog does; and success additionally needs a completed turn
// and no undecodable line, so a truncated stream is never taken for a finished one.
func classify(reg *cli.Registry, req Request, home string, out *sandbox.CommandResult, quotedCommand string, st *streamState) *Result {
	structured := st != nil
	streamCompleted := st != nil && st.completed
	combined, files := extractCaptured(joinOutput(out.Stdout, out.Stderr))
	telemetry, telemetryOK := ParseTelemetry(combined)

	loopSource := combined
	if structured {
		loopSource = out.Stderr
	}
	// The runtime knows why it stopped the command; the output is only searched when it did not.
	reason := out.KillReason
	if !out.Killed {
		reason = ""
		if DetectLoop(loopSource) {
			reason = sandbox.KillReasonLoopDetected
		}
	}
	killed := out.Killed || reason != ""
	cleanSuccess := streamCompleted && !st.failed && st.skipped == 0 && out.ExitCode == 0 && !killed
	diagnostics := combined
	if structured {
		diagnostics = joinOutput(st.diagnostic, out.Stderr)
	}
	var confidence rules.AuthInvalidConfidence
	var quota bool
	var cooldown time.Duration
	if !cleanSuccess {
		confidence = reg.DetectAuthInvalid(req.Profile, diagnostics)
		// Auth failure is permanent while quota is transient, so it wins when both match: a
		// quota cooldown must not mask a credential that will never work.
		if confidence == rules.AuthInvalidNone {
			quota, cooldown = reg.DetectQuotaExceeded(req.Profile, diagnostics, out.ExitCode)
		}
	}
	scope := cli.QuotaScopeUnknown
	if quota {
		scope = reg.QuotaScope(req.Profile, diagnostics)
	}
	authInvalid := confidence != rules.AuthInvalidNone
	confirmed := confidence == rules.AuthInvalidConfirmed
	// Checked regardless of exit code: some CLIs print a question and exit 0.
	awaiting := !cleanSuccess && !killed && !authInvalid && rules.DetectAwaitingInput(lastNonEmptyLine(diagnostics))

	incomplete := structured && (!st.completed || st.failed || st.skipped > 0 || st.forbiddenTool)
	res := &Result{
		Success:  out.ExitCode == 0 && !killed && !out.OutputLimitExceeded && !awaiting && !authInvalid && !incomplete,
		ExitCode: out.ExitCode,
		Output:   RedactSecrets(combined),
		Command:  RedactSecrets(quotedCommand),

		KillReason: reason, LoopKilled: reason == sandbox.KillReasonLoopDetected, IdleTimeoutHit: reason == sandbox.KillReasonIdleTimeout,
		QuotaExceeded: quota, QuotaCooldown: cooldown, QuotaScope: scope,
		AuthInvalid: authInvalid, AuthInvalidConfirmed: confirmed,
		AwaitingInput: awaiting, Files: files,
		UpdatedCredentialFiles: relativeToHome(home, out.UpdatedCredentialFiles),
		OutputTruncated:        out.OutputTruncated, OutputLimitExceeded: out.OutputLimitExceeded,
		ToolVersions: out.ToolVersions,
	}
	if st != nil {
		res.TurnCompleted = st.completed
		res.FinalMessage = RedactSecrets(strings.TrimSpace(st.final))
		res.ToolsDenied = st.denied
	}
	if telemetryOK {
		res.Telemetry = &telemetry
	}
	// The error is a fixed sentence per kind: it never carries the CLI's own output, which can
	// hold a prompt, a token or a customer's data. The output is in Result.Output for callers
	// that handle it deliberately.
	switch {
	case out.OutputLimitExceeded:
		res.ErrorKind, res.Error = ErrorKindOutputLimit, "output exceeded the size limit; killed"
	case reason == sandbox.KillReasonIdleTimeout:
		res.ErrorKind, res.Error = ErrorKindIdleTimeout, "no stdout/stderr activity within the idle timeout; killed as stalled"
	case reason == sandbox.KillReasonOOM:
		res.ErrorKind, res.Error = ErrorKindOutOfMemory, "the sandbox ran out of memory; killed"
	case reason == sandbox.KillReasonLoopDetected:
		res.ErrorKind, res.Error = ErrorKindLoop, "repeated error output detected; killed as a stuck loop"
	case killed:
		res.ErrorKind, res.Error = ErrorKindError, "the runtime stopped the run"
	case structured && st.forbiddenTool:
		res.ErrorKind, res.Error = ErrorKindError, "the CLI used a tool in a no-tools run"
	case confirmed:
		res.ErrorKind, res.Error = ErrorKindAuth, "credential not authenticated (permanent, will not retry)"
	case authInvalid:
		res.ErrorKind, res.Error = ErrorKindAuth, "possible auth failure, unconfirmed signature (will retry)"
	case quota:
		res.ErrorKind, res.Error = ErrorKindQuota, "rate limit or quota exceeded (will cool down and retry)"
	case awaiting:
		res.ErrorKind, res.Error = ErrorKindAwaitingInput, "process appears to be waiting for input"
	case out.ExitCode != 0:
		res.ErrorKind, res.Error = ErrorKindExit, fmt.Sprintf("cli exited with status %d%s", out.ExitCode, exitReason(out.ExitCode))
	case incomplete && st.skipped > 0:
		res.ErrorKind, res.Error = ErrorKindIncompleteStream, fmt.Sprintf("the event stream had %d line(s) that could not be decoded", st.skipped)
	case incomplete && st.failed:
		res.ErrorKind, res.Error = ErrorKindTurnFailed, "the CLI reported a failed turn"
	case incomplete:
		res.ErrorKind, res.Error = ErrorKindIncompleteStream, "the event stream ended without a completed turn"
	}
	res.SafeError = res.Error
	return res
}

// schemaValue returns what the profile's schema flag takes: a path to schema.json in the state
// directory ("file"), or the compact JSON ("inline", the default).
func schemaValue(p profile.Profile, schema json.RawMessage, hostState, containerState string) (string, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, schema); err != nil {
		return "", fmt.Errorf("%w: OutputSchema: %v", ErrInvalidRequest, err)
	}
	if p.OutputSchemaMode != "file" {
		return compact.String(), nil
	}
	if err := os.WriteFile(filepath.Join(hostState, "schema.json"), compact.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("run: write output schema: %w", err)
	}
	return containerState + "/schema.json", nil
}

// captureLimit resolves Request.MaxCaptureBytes: zero is the default, negative is unbounded.
func captureLimit(v int64) int64 {
	switch {
	case v == 0:
		return DefaultMaxCaptureBytes
	case v < 0:
		return 0
	}
	return v
}

func exitReason(code int) string {
	switch code {
	case 126:
		return " (command cannot execute: permission denied)"
	case 127:
		return " (command not found)"
	case 130:
		return " (terminated by SIGINT)"
	case 137:
		return " (killed by SIGKILL; it may have run out of memory)"
	case 139:
		return " (segmentation fault)"
	case 143:
		return " (terminated by SIGTERM)"
	}
	return ""
}

// extractCaptured pulls capture blocks out of combined output, returning the output without
// them and the decoded files keyed by requested path.
func extractCaptured(combined string) (string, map[string]string) {
	files := make(map[string]string)
	for {
		start := strings.Index(combined, captureStart)
		if start < 0 {
			break
		}
		end := strings.Index(combined[start:], captureEnd)
		if end < 0 {
			break
		}
		end += start
		block := combined[start+len(captureStart) : end]
		rel, encoded := block, ""
		if nl := strings.IndexByte(block, '\n'); nl >= 0 {
			rel, encoded = block[:nl], block[nl+1:]
		}
		rel, encoded = strings.TrimSpace(rel), strings.TrimSpace(encoded)
		if rel != "" && encoded != "" {
			if decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(encoded, "\n", "")); err == nil {
				files[rel] = string(decoded)
			}
		}
		combined = combined[:start] + combined[end+len(captureEnd):]
	}
	if len(files) == 0 {
		return combined, nil
	}
	return combined, files
}

// credentialTargets maps HOME-relative credential paths to absolute sandbox paths, dropping
// anything that would resolve outside HOME.
func credentialTargets(home string, files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for rel, content := range files {
		clean := filepath.Clean("/" + rel)
		if clean == "/" {
			continue
		}
		out[home+clean] = content
	}
	return out
}

func relativeToHome(home string, files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for target, content := range files {
		if rel, ok := strings.CutPrefix(target, home+"/"); ok {
			out[rel] = content
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func writeContext(root string, files map[string]string) error {
	for rel, content := range files {
		target := filepath.Join(root, filepath.FromSlash(rel))
		// Refuse anything resolving outside root rather than trusting the caller's paths.
		if r, err := filepath.Rel(root, target); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: context file path %q escapes the context dir", ErrInvalidRequest, rel)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("run: create context dir for %s: %w", rel, err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return fmt.Errorf("run: write context file %s: %w", rel, err)
		}
	}
	return nil
}

func withDefaults(home string, env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+2)
	for k, v := range env {
		out[k] = v
	}
	out["CI"] = "1"
	if _, ok := out["HOME"]; !ok {
		out["HOME"] = home
	}
	return out
}

func joinOutput(stdout, stderr string) string {
	if strings.TrimSpace(stderr) == "" {
		return stdout
	}
	if stdout == "" {
		return stderr
	}
	return stdout + "\n" + stderr
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func hasPromptFile(arg string) bool { return strings.Contains(arg, "{prompt_file}") }

// heldForLease reports whether the runtime keeps the login files of a run that ended with out and err
// for Reclaim and Discard.
func (r *Runner) heldForLease(req Request, out *sandbox.CommandResult, err error) bool {
	if req.LeaseID == "" || !errors.Is(err, sandbox.ErrNotStopped) && (out == nil || len(out.UpdatedCredentialFiles) == 0) {
		return false
	}
	_, rerr := sandbox.ReclaimerOf(r.Runtime)
	return rerr == nil
}

// stagedAliases returns, by alias, the login files of a run that its CLI may also keep under another
// name. A name the caller staged itself is not an alias.
func stagedAliases(aliases, files map[string]string) map[string]string {
	out := map[string]string{}
	for canonical, alias := range aliases {
		_, staged := files[canonical]
		if _, own := files[alias]; staged && !own {
			out[alias] = canonical
		}
	}
	return out
}

// adoptLoginAliases moves a login the CLI wrote under an alias in the session directory to the name it
// was staged under, where Discard and removeStagedLogins look for it, and adds it to out's updated
// files. The aliases were removed before the run, so one that is there is the CLI's latest login.
// creds holds what was staged, by sandbox path; out may be nil.
func adoptLoginAliases(dir, home string, aliases, creds map[string]string, out *sandbox.CommandResult) (*sandbox.CommandResult, error) {
	if dir == "" || len(aliases) == 0 {
		return out, nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("run: open the session directory to read a refreshed login: %w", err)
	}
	defer root.Close()
	var errs []error
	for alias, canonical := range aliases {
		content, err := takeLogin(root, filepath.FromSlash(alias), filepath.FromSlash(canonical))
		if err != nil {
			errs = append(errs, fmt.Errorf("run: read back the login %s: %w", alias, err))
			continue
		}
		target := home + "/" + canonical
		if content == "" || content == creds[target] {
			continue
		}
		if out == nil {
			out = &sandbox.CommandResult{}
		}
		if out.UpdatedCredentialFiles == nil {
			out.UpdatedCredentialFiles = map[string]string{}
		}
		out.UpdatedCredentialFiles[target] = content
	}
	return out, errors.Join(errs...)
}

// takeLogin returns the content of the regular file from and renames it to the name to. A missing
// file gives ""; an empty one, or one that is not a regular file, is removed and gives "".
func takeLogin(root *os.Root, from, to string) (string, error) {
	info, err := root.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", root.Remove(from)
	}
	b, err := root.ReadFile(from)
	if err != nil {
		return "", err
	}
	return string(b), root.Rename(from, to)
}

// removeStagedLogins deletes the login files the runtime staged into the session directory
// (keys of files are relative to the sandbox HOME). os.Root keeps the removal inside dir even if
// the CLI rearranged the state. A missing directory or file is fine.
func removeStagedLogins(dir string, files map[string]string) error {
	if dir == "" || len(files) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("run: open the session directory to remove staged logins: %w", err)
	}
	defer root.Close()
	var errs []error
	for rel := range files {
		if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("run: remove staged login %s from the session directory: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}
