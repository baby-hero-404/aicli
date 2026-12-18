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

// Adapter holds every behavior that differs between CLIs. Embed Base for safe defaults and
// override what differs. Implementations must be safe for concurrent use.
type Adapter interface {
	// Name is the key a Profile.CLI refers to ("codex", "claude", "agy").
	Name() string
	// OutputFormat reports what the CLI prints for args.
	OutputFormat(args []string) Format
	// Decoder returns the decoder for output of format f, or false when there is none; the
	// run then keeps plain-text classification.
	Decoder(f Format) (stream.Decoder, bool)
	// StreamingArgs returns args switched to the CLI's event stream, or ErrUnsupported.
	StreamingArgs(p profile.Profile, args []string) ([]string, error)
	// WithModel returns args that select model, or ErrUnsupported.
	WithModel(args []string, model string) ([]string, error)
	// WithOutputSchema returns args that pass a JSON Schema, or ErrUnsupported.
	WithOutputSchema(p profile.Profile, args []string, schema string) ([]string, error)
	// ResumeInvocation returns args that continue sessionID, or an error wrapping
	// ErrResumeUnsupported / ErrInvalidArgs.
	ResumeInvocation(args []string, sessionID string) ([]string, error)
	// StdinPrompt returns the argv and the stdin bytes for a run whose prompt is delivered on
	// stdin. ref is the profile ref the run was registered under. The default keeps args and
	// sends the prompt text.
	StdinPrompt(ref string, p profile.Profile, args []string, prompt string) (argv []string, stdin []byte, err error)
	// EncodeTurn returns the one NDJSON line a warm session expects for prompt, or ErrUnsupported.
	EncodeTurn(prompt string) ([]byte, error)
	// ResultLine reports whether line ends a warm-session turn.
	ResultLine(line []byte) bool
	// WaitsForReady reports whether a warm session prints a readiness line before its first
	// turn; IsReadyLine recognizes it.
	WaitsForReady() bool
	IsReadyLine(line []byte) bool
	// PrepareState writes the files the CLI needs into the run's state directory.
	PrepareState(ref string, p profile.Profile, req StateRequest, hostStateDir string) error
	// ParseVersion extracts the version from `<cli> --version` output.
	ParseVersion(out []byte) (string, bool)
	// DetectQuota reports a rate or usage limit in combined output and, when the CLI states
	// one, how long until it resets.
	DetectQuota(combined string, exitCode int) (exceeded bool, resetAfter time.Duration)
	// DetectAuthInvalid reports whether window (the tail of the output) matches a signature
	// verified against the real binary, meaning the login is dead.
	DetectAuthInvalid(window string) bool
	// Tool describes how toolchain installs the CLI; false means it cannot be installed that way.
	Tool() (toolchain.ToolSpec, bool)
}

// Base implements Adapter with safe defaults; embed it and override what differs. Name has no
// default.
type Base struct{}

func (Base) OutputFormat([]string) Format                  { return FormatText }
func (Base) Decoder(Format) (stream.Decoder, bool)         { return nil, false }
func (Base) WaitsForReady() bool                           { return false }
func (Base) IsReadyLine([]byte) bool                       { return false }
func (Base) ResultLine([]byte) bool                        { return false }
func (Base) EncodeTurn(string) ([]byte, error)             { return nil, ErrUnsupported }
func (Base) DetectAuthInvalid(string) bool                 { return false }
func (Base) Tool() (toolchain.ToolSpec, bool)              { return toolchain.ToolSpec{}, false }
func (Base) ParseVersion(out []byte) (string, bool)        { return FirstVersion(out) }
func (Base) DetectQuota(string, int) (bool, time.Duration) { return false, 0 }

func (Base) StreamingArgs(profile.Profile, []string) ([]string, error) {
	return nil, ErrUnsupported
}

func (Base) WithModel([]string, string) ([]string, error) { return nil, ErrUnsupported }

func (Base) WithOutputSchema(profile.Profile, []string, string) ([]string, error) {
	return nil, ErrUnsupported
}

func (Base) ResumeInvocation([]string, string) ([]string, error) {
	return nil, ErrResumeUnsupported
}

func (Base) StdinPrompt(_ string, _ profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	return slices.Clone(args), []byte(prompt), nil
}

func (Base) PrepareState(string, profile.Profile, StateRequest, string) error { return nil }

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
