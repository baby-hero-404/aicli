package cli

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Errors returned by adapters and the registry; test them with errors.Is.
var (
	// ErrUnsupported means the CLI has no such capability (no streaming, no resume, ...).
	ErrUnsupported = errors.New("cli: not supported by this CLI")
	// ErrResumeUnsupported means the profile cannot resume a session (an unknown ref, a CLI
	// without a resume form, or a profile that must stay stateless).
	ErrResumeUnsupported = errors.New("cli: resume is not supported")
	// ErrInvalidArgs means the arguments or session ID given cannot be used.
	ErrInvalidArgs = errors.New("cli: invalid arguments")
)

// Format is what a CLI prints on stdout for a given argument list.
type Format int

const (
	// FormatText is free text (the default).
	FormatText Format = iota
	// FormatJSON is one JSON object printed at the end.
	FormatJSON
	// FormatJSONL is one JSON object per line while the CLI runs.
	FormatJSONL
)

// StateRequest carries what an adapter may need to prepare a run's private state directory.
type StateRequest struct {
	// Model is the model the run asked for, or "".
	Model string
}

// Adapter identifies one CLI. It is the only part every CLI must have; everything else is an
// optional capability below, which a consumer asks for with a type assertion:
//
//	m, ok := adapter.(cli.ModelSelector)
//
// A capability an adapter does not implement is unsupported; there are no stand-ins that pretend
// to succeed. Implementing one says how it is done, not that it was verified on the installed
// version. Implementations must be safe for concurrent use.
type Adapter interface {
	// Name is the key a Profile.CLI refers to ("codex", "claude", "agy").
	Name() string
	// OutputFormat reports what the CLI prints for args.
	OutputFormat(args []string) Format
	// ParseVersion extracts the version from `<cli> --version` output.
	ParseVersion(out []byte) (string, bool)
}

// ModelSelector selects a model per run.
type ModelSelector interface {
	// WithModel returns args that select model.
	WithModel(args []string, model string) ([]string, error)
}

// EffortSelector sets the reasoning effort per run.
type EffortSelector interface {
	// Efforts lists the accepted levels, lowest first. The result is the caller's own copy.
	Efforts() []string
	// WithEffort returns args that set effort, one of Efforts; the caller checks that.
	WithEffort(args []string, effort string) ([]string, error)
}

// PictureTaker hands the CLI pictures along with the prompt.
type PictureTaker interface {
	// WithPictures returns args that attach the files at paths, in this order.
	WithPictures(args []string, paths []string) ([]string, error)
}

// Streamer switches a run to the CLI's live event stream.
type Streamer interface {
	StreamingArgs(p profile.Profile, args []string) ([]string, error)
}

// OutputDecoder decodes the CLI's machine-readable output.
type OutputDecoder interface {
	// Decoder returns the decoder for output of format f, or false when there is none; the
	// run then keeps plain-text classification.
	Decoder(f Format) (stream.Decoder, bool)
}

// SchemaDeliverer passes a JSON Schema for the final answer to the CLI.
type SchemaDeliverer interface {
	WithOutputSchema(p profile.Profile, args []string, schema string) ([]string, error)
}

// Resumer continues an earlier session. Go through Registry.ResumeInvocation, which refuses
// profiles that must stay stateless.
type Resumer interface {
	// ResumeInvocation returns args that continue sessionID, or an error wrapping ErrInvalidArgs.
	ResumeInvocation(args []string, sessionID string) ([]string, error)
}

// StdinPrompter is for a CLI that needs its own argv or framing when the prompt is delivered on
// stdin. Without it the arguments stay as they are and stdin is the prompt text.
type StdinPrompter interface {
	// StdinPrompt returns the argv and the stdin bytes. ref is the profile ref the run was
	// registered under.
	StdinPrompt(ref string, p profile.Profile, args []string, prompt string) (argv []string, stdin []byte, err error)
}

// WarmStarter serves a turn on a process that is already running.
type WarmStarter interface {
	// EncodeTurn returns the one NDJSON line the process expects for prompt.
	EncodeTurn(prompt string) ([]byte, error)
	// ResultLine reports whether line ends the turn.
	ResultLine(line []byte) bool
}

// ReadySignaler is for a WarmStarter whose process prints a readiness line before its first turn.
type ReadySignaler interface {
	IsReadyLine(line []byte) bool
}

// StatePreparer writes the files a CLI needs into the run's private state directory.
type StatePreparer interface {
	PrepareState(ref string, p profile.Profile, req StateRequest, hostStateDir string) error
}

// QuotaClassifier recognizes the CLI's own rate and usage limit messages.
type QuotaClassifier interface {
	// DetectQuota reports a limit in combined output and, when the CLI states one, how long
	// until it resets.
	DetectQuota(combined string, exitCode int) (exceeded bool, resetAfter time.Duration)
}

// AuthClassifier recognizes the CLI's own login failures.
type AuthClassifier interface {
	// DetectAuthInvalid reports whether window (the tail of the output) matches a signature
	// verified against the real binary, meaning the login is dead.
	DetectAuthInvalid(window string) bool
}

// Installer describes how toolchain installs the CLI. A description installs nothing.
type Installer interface {
	Tool() toolchain.ToolSpec
}

// Capabilities is what a caller may choose per run of a CLI. Model names are host
// configuration (they change faster than the CLI); effort levels are what the CLI accepts.
type Capabilities struct {
	// Model is true when the CLI is a ModelSelector.
	Model bool
	// Efforts lists the accepted reasoning-effort levels, lowest first; nil means the CLI has no
	// effort setting.
	Efforts []string
}

// CapabilitiesOf reports what a's CLI lets a caller choose per run.
func CapabilitiesOf(a Adapter) Capabilities {
	var c Capabilities
	_, c.Model = a.(ModelSelector)
	if e, ok := a.(EffortSelector); ok {
		c.Efforts = e.Efforts()
	}
	return c
}

// DecoderFor returns the decoder for what a's CLI prints for args, or false when it has none.
func DecoderFor(a Adapter, args []string) (stream.Decoder, bool) {
	d, ok := a.(OutputDecoder)
	if !ok {
		return nil, false
	}
	return d.Decoder(a.OutputFormat(args))
}

var versionToken = regexp.MustCompile(`\d+\.\d+\.\d+`)

// FirstVersion returns the first x.y.z token in out.
func FirstVersion(out []byte) (string, bool) {
	m := versionToken.Find(out)
	if m == nil {
		return "", false
	}
	return string(m), true
}

// ReplaceFlagPair returns args with the first "<flag> <value>" pair replaced by with, wherever
// it sits; when args has no such flag, with is appended. args is not modified. Flag placement is
// left as the caller had it on purpose: agy's -p takes the very next token as the prompt, so
// nothing may be inserted between -p and its value, and replacing in place guarantees that.
func ReplaceFlagPair(args []string, flag string, with []string) []string {
	out := make([]string, 0, len(args)+len(with))
	replaced := false
	for i := 0; i < len(args); i++ {
		if args[i] == flag && !replaced {
			out = append(out, with...)
			replaced = true
			if i+1 < len(args) {
				i++ // skip the old value (a dangling flag has none)
			}
			continue
		}
		out = append(out, args[i])
	}
	if !replaced {
		out = append(out, with...)
	}
	return out
}

// InsertBeforeFlag returns args with pair placed: an existing pair[0] flag has its value replaced
// in place; otherwise pair goes right before the first occurrence of before, or at the end when
// before is absent. args is not modified. CLIs whose prompt flag takes the next token (agy -p)
// need this: nothing may land between the flag and its value.
func InsertBeforeFlag(args []string, before string, pair []string) []string {
	if len(pair) > 0 && slices.Contains(args, pair[0]) {
		return ReplaceFlagPair(args, pair[0], pair)
	}
	i := slices.Index(args, before)
	if i < 0 {
		return append(slices.Clone(args), pair...)
	}
	out := make([]string, 0, len(args)+len(pair))
	out = append(out, args[:i]...)
	out = append(out, pair...)
	return append(out, args[i:]...)
}

// FlagValue returns the value after the first occurrence of flag in args.
func FlagValue(args []string, flag string) (string, bool) {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1], true
		}
	}
	return "", false
}

// WriteStateFile writes content to name inside dir with mode 0600.
func WriteStateFile(dir, name, content string) error {
	if err := os.WriteFile(dir+string(os.PathSeparator)+name, []byte(content), 0o600); err != nil {
		return fmt.Errorf("cli: write %s: %w", name, err)
	}
	return nil
}
