package run

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// ErrInvalidRequest marks a permanent configuration problem (missing command, bad path).
// Retrying cannot help: the same request fails identically until it is fixed.
var ErrInvalidRequest = errors.New("run: invalid request")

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
	// InputImages are pictures that go to the CLI with the prompt, in this order; only a profile with
	// profile.RoleImage takes them. See OneShotRequest.InputImages.
	InputImages [][]byte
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

// call is one Run on its way through its phases: validate, prepareState, buildInvocation, execute and
// result, in this order. Each phase fills in what the later ones need.
type call struct {
	req      Request
	reg      *cli.Registry
	redactor *valueRedactor
	layout   sandbox.Layout
	workDir  string // in the runtime's own paths

	// registered is Request.Profile when the invocation is exactly that profile's own (see registryRun),
	// and empty otherwise. prof and adapter belong to it.
	registered string
	prof       profile.Profile
	adapter    cli.Adapter
	// named and namedAdapter belong to Request.Profile whatever the invocation is; known is false when
	// there is no such profile.
	named        profile.Profile
	namedAdapter cli.Adapter
	known        bool

	hostState string // the state directory on the host; set by prepareState

	// Set by buildInvocation.
	command       []string
	stdin         []byte
	quoted        string // for logs
	schemaApplied bool
	sink          *eventSink // nil when stdout is not decoded
}

// validate refuses what cannot run, before anything is written or started.
func (r *Runner) validate(req Request) (*call, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalidRequest)
	}
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	c := &call{req: req, reg: reg, registered: registryRun(req)}
	c.named, c.namedAdapter, c.known = reg.Lookup(req.Profile)
	if c.registered != "" {
		c.prof, c.adapter = c.named, c.namedAdapter
		if stateless(c.prof) && (req.ResumeSessionID != "" || req.SessionDir != "" || len(req.SessionMounts) != 0 ||
			(!req.PromptViaStdin && !slices.ContainsFunc(c.prof.Args, hasPromptFile))) {
			return nil, fmt.Errorf("%w: %s keeps no session: it needs its prompt on stdin and a private HOME without session state", ErrInvalidRequest, c.registered)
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
	if err := checkInputImages(c, req.InputImages); err != nil {
		return nil, err
	}
	c.redactor = newValueRedactor(req.CredentialEnv, req.CredentialFiles)
	if req.OnDecodedEvent != nil && req.OnEvent != nil {
		return nil, fmt.Errorf("%w: OnEvent and OnDecodedEvent cannot both be set", ErrInvalidRequest)
	}
	if c.registered == "" && req.CLIVersion != "" {
		return nil, fmt.Errorf("%w: a CLI version needs a registered profile", ErrInvalidRequest)
	}
	if c.layout, err = r.layout(req); err != nil {
		return nil, err
	}
	c.workDir = cmp.Or(req.WorkDir, c.layout.Workspace)
	if req.Workspace == "" {
		return nil, fmt.Errorf("%w: workspace is required", ErrInvalidRequest)
	}
	if c.workDir != c.layout.Workspace && !strings.HasPrefix(c.workDir, c.layout.Workspace+"/") {
		return nil, fmt.Errorf("%w: work directory %q is outside the workspace mount %q", ErrInvalidRequest, c.workDir, c.layout.Workspace)
	}
	if c.layout.State == "" {
		return nil, fmt.Errorf("%w: the runtime has no state directory", ErrInvalidRequest)
	}
	return c, nil
}

// Limits of Request.InputImages.
const (
	MaxInputImages     = 4
	MaxInputImageBytes = 20 << 20
)

// checkInputImages refuses pictures that the profile does not take or that are none.
func checkInputImages(c *call, images [][]byte) error {
	if len(images) == 0 {
		return nil
	}
	if _, ok := c.adapter.(cli.PictureTaker); !ok || c.prof.Role != profile.RoleImage {
		return fmt.Errorf("%w: profile %q takes no pictures", ErrInvalidRequest, c.req.Profile)
	}
	if len(images) > MaxInputImages {
		return fmt.Errorf("%w: %d pictures, at most %d", ErrInvalidRequest, len(images), MaxInputImages)
	}
	for i, b := range images {
		if len(b) > MaxInputImageBytes || imageExt(b) == "" {
			return fmt.Errorf("%w: picture %d is not a PNG or JPEG of at most %d bytes", ErrInvalidRequest, i+1, MaxInputImageBytes)
		}
	}
	return nil
}

// imageExt tells a PNG and a JPEG by how they begin, and returns "" for anything else.
func imageExt(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return ".png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return ".jpg"
	}
	return ""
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
