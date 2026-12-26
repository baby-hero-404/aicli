package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Defaults of OneShot.
const (
	// DefaultOneShotTimeout is the wall-clock budget of one call, set once across the whole
	// request.
	DefaultOneShotTimeout = 180 * time.Second
	// DefaultOneShotMaxOutput is the per-stream output limit; a CLI that writes more is killed.
	DefaultOneShotMaxOutput = 1 << 20
	// maxCredentialFileBytes bounds a login file read from OneShotRequest.CredentialDir.
	maxCredentialFileBytes = 1 << 20
)

// Error kinds OneShotResult uses besides the ones Result has.
const (
	ErrorKindTimeout ErrorKind = "timeout"
	ErrorKindError   ErrorKind = "error"
)

// OneShotRequest is one stateless call to a no-tools or image profile.
type OneShotRequest struct {
	// Profile must name a profile with NoTools set, or one with profile.RoleImage.
	Profile string
	// Prompt is written once to the CLI's stdin and never to disk.
	Prompt string
	// Model and OutputSchema come from trusted code. See Request.
	Model        string
	OutputSchema json.RawMessage
	// Effort is the reasoning effort; see Request.Effort.
	Effort string
	// InputImages are pictures that an image profile starts from, at most MaxInputImages PNG or JPEG files. The
	// prompt calls them image 1, image 2 and so on. aicli names the files; they are gone after the call.
	InputImages [][]byte
	// EffortListed and CLIVersion are as in Request.
	EffortListed bool
	CLIVersion   string
	// CredentialFiles holds the login, HOME-relative path -> content (typically from an account
	// lease). CredentialDir is an absolute directory holding the same files under the same
	// relative paths, read once and never modified. At most one of them.
	CredentialFiles map[string]string
	CredentialDir   string
	// LeaseID names the account lease the login comes from; see Request.LeaseID.
	LeaseID string
	// CredentialEnv holds API keys; names must be in the profile's CredentialEnv.
	CredentialEnv map[string]string
	// Env may only hold LANG and TZ.
	Env map[string]string
	// Timeout is the budget of the whole call (zero: DefaultOneShotTimeout); MaxOutputBytes the
	// per-stream limit (zero: DefaultOneShotMaxOutput).
	Timeout        time.Duration
	MaxOutputBytes int64
}

// OneShotResult is the outcome of a call that reached the CLI. It has no field for the CLI's raw
// output, its command line or its session, so nothing of that kind can leak through it.
type OneShotResult struct {
	Success bool
	// ErrorKind is "", "auth", "quota", "timeout" or "error". SafeError is a fixed sentence per
	// cause and never contains the prompt or any CLI output.
	ErrorKind ErrorKind
	SafeError string
	// FinalMessage is the CLI's closing text, redacted. SchemaApplied says whether OutputSchema
	// was passed to the CLI; aicli does not validate the message against it.
	FinalMessage string
	// Images are the pictures an image profile made, the newest last, as the CLI wrote them. Nothing has
	// looked at them: decode them as pictures before using them.
	Images        [][]byte
	SchemaApplied bool
	TurnCompleted bool
	ExitCode      int
	Duration      time.Duration
	// AuthInvalidConfirmed is true when the failure matched a vendor-specific "this login is
	// dead" signature, so the account can be quarantined; an unconfirmed ErrorKind "auth" cannot.
	AuthInvalidConfirmed bool
	// RetryAfter is set when the call hit a quota and the CLI said when it resets.
	RetryAfter time.Time
	// QuotaScope is what that quota covers, when the CLI said it.
	QuotaScope cli.QuotaScope
	// RateLimit holds the last rate-limit state emitted during the call, when the CLI reports one.
	RateLimit *stream.RateLimit
	// TooLarge refines ErrorKind "error": the CLI wrote more than MaxOutputBytes.
	TooLarge bool
	// ReportedModel is the model the CLI said it ran, if it did.
	ReportedModel string
	Telemetry     *Telemetry
	// ToolVersions are the tool releases the call ran with; UpdatedCredentialFiles the login
	// files the CLI rewrote (a refreshed token). Never log the latter.
	ToolVersions           map[string]string
	UpdatedCredentialFiles map[string]string
}

// oneShotEnvKeys are the only environment variables a caller may set.
var oneShotEnvKeys = map[string]bool{"LANG": true, "TZ": true}

// OneShot runs one stateless turn on a no-tools or image profile and returns only what is safe to
// keep: the final message, the pictures of an image profile and a classification. The CLI gets a fresh private workspace, its
// prompt on stdin, a fixed environment and no session. Anything decided before the CLI starts
// (an invalid request, a version mismatch, an infrastructure error) is returned as an error with
// no result; once it ran, the outcome is in the result, and only a cancelled ctx is also
// returned as an error.
func (r *Runner) OneShot(ctx context.Context, req OneShotRequest) (*OneShotResult, error) {
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	p, _, ok := reg.Lookup(req.Profile)
	if !ok || !stateless(p) {
		return nil, fmt.Errorf("%w: %q is not a no-tools or image profile", ErrInvalidRequest, req.Profile)
	}
	if req.Prompt == "" {
		return nil, fmt.Errorf("%w: prompt is required", ErrInvalidRequest)
	}
	for k := range req.Env {
		if !oneShotEnvKeys[k] {
			return nil, fmt.Errorf("%w: environment variable %q is not allowed (only LANG and TZ)", ErrInvalidRequest, k)
		}
	}
	if len(req.CredentialFiles) > 0 && req.CredentialDir != "" {
		return nil, fmt.Errorf("%w: CredentialFiles and CredentialDir are mutually exclusive", ErrInvalidRequest)
	}
	files := req.CredentialFiles
	if req.CredentialDir != "" {
		if files, err = readCredentialDir(req.CredentialDir, p.CredentialFiles); err != nil {
			return nil, err
		}
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultOneShotTimeout
	}
	maxOutput := req.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = DefaultOneShotMaxOutput
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, fmt.Errorf("run: task id: %w", err)
	}
	workspace, err := os.MkdirTemp("", "aicli-oneshot-")
	if err != nil {
		return nil, fmt.Errorf("run: oneshot workspace: %w", err)
	}
	defer os.RemoveAll(workspace)
	if err := os.Chmod(workspace, 0o700); err != nil {
		return nil, fmt.Errorf("run: oneshot workspace: %w", err)
	}

	env := map[string]string{"LANG": "C.UTF-8"}
	for k, v := range req.Env {
		env[k] = v
	}
	var toolEvents bool
	rr := Request{
		Profile: req.Profile, Command: p.Command, Args: p.Args, Prompt: req.Prompt, PromptViaStdin: true,
		Workspace: workspace, TaskID: "oneshot-" + hex.EncodeToString(idBytes[:]), Timeout: timeout,
		LeaseID: req.LeaseID, CredentialFiles: files, CredentialEnv: req.CredentialEnv, Env: env,
		Model: req.Model, Effort: req.Effort, EffortListed: req.EffortListed, CLIVersion: req.CLIVersion, OutputSchema: req.OutputSchema, InputImages: req.InputImages, MaxOutputBytes: maxOutput,
		OnEvent: func(e stream.Event) {
			if (e.Kind == stream.KindToolUse || e.Kind == stream.KindToolResult) && (e.Tool == nil || !slices.Contains(p.OnlyTools, e.Tool.Name)) {
				toolEvents = true
			}
		},
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	res, err := r.Run(ctx, rr)
	out := &OneShotResult{Duration: time.Since(start)}
	if err != nil {
		if res != nil {
			out.UpdatedCredentialFiles = res.UpdatedCredentialFiles
		}
		switch {
		case errors.Is(err, ErrInvalidRequest), errors.Is(err, ErrVersionMismatch):
			return nil, err
		case errors.Is(err, sandbox.ErrNotStopped):
			out.ErrorKind, out.SafeError = ErrorKindError, "the CLI could not be stopped"
			return out, err
		case errors.Is(err, context.Canceled):
			out.ErrorKind, out.SafeError = ErrorKindTimeout, "cancelled"
			return out, context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			out.ErrorKind, out.SafeError = ErrorKindTimeout, "timed out"
			return out, nil
		case res != nil:
			out.ErrorKind, out.SafeError = ErrorKindError, res.SafeError
			return out, err
		}
		return nil, err
	}
	out.ExitCode, out.FinalMessage, out.SchemaApplied, out.TurnCompleted = res.ExitCode, res.FinalMessage, res.SchemaApplied, res.TurnCompleted
	out.Telemetry, out.ToolVersions, out.UpdatedCredentialFiles = res.Telemetry, res.ToolVersions, res.UpdatedCredentialFiles
	out.QuotaScope, out.TooLarge, out.ReportedModel, out.RateLimit = res.QuotaScope, res.OutputLimitExceeded, res.ReportedModel, res.RateLimit
	switch {
	case toolEvents:
		out.ErrorKind, out.SafeError = ErrorKindError, toolNotAllowed
	case res.Success && p.Role == profile.RoleImage && len(res.Images) == 0:
		out.ErrorKind, out.SafeError = ErrorKindError, "the CLI made no picture"
	case res.Success && p.Role != profile.RoleImage && res.FinalMessage == "":
		out.ErrorKind, out.SafeError = ErrorKindError, "empty final message"
	case res.Success:
		out.Success, out.Images = true, res.Images
	default:
		out.ErrorKind, out.SafeError = oneShotKind(res.ErrorKind), res.SafeError
		out.AuthInvalidConfirmed = out.ErrorKind == ErrorKindAuth && res.AuthInvalidConfirmed
	}
	if out.ErrorKind == ErrorKindQuota && res.QuotaCooldown > 0 {
		out.RetryAfter = time.Now().Add(res.QuotaCooldown)
	}
	if !out.Success {
		out.FinalMessage = "" // a failed call's text is not an answer
	}
	return out, nil
}

// oneShotKind maps Run's detailed kinds onto OneShot's small vocabulary.
func oneShotKind(k ErrorKind) ErrorKind {
	switch k {
	case ErrorKindAuth, ErrorKindQuota:
		return k
	case ErrorKindIdleTimeout:
		return ErrorKindTimeout
	}
	return ErrorKindError
}

// readCredentialDir reads the profile's login files from dir (regular files only, never
// followed through a link).
func readCredentialDir(dir string, names []string) (map[string]string, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%w: CredentialDir must be an absolute path", ErrInvalidRequest)
	}
	out := map[string]string{}
	for _, rel := range names {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxCredentialFileBytes {
			return nil, fmt.Errorf("%w: CredentialDir entry %q is not a readable regular file", ErrInvalidRequest, rel)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%w: CredentialDir entry %q: %v", ErrInvalidRequest, rel, err)
		}
		out[rel] = string(b)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: CredentialDir holds none of the profile's login files", ErrInvalidRequest)
	}
	return out, nil
}
