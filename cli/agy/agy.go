// Package agy is the cli.Adapter for Antigravity's agy CLI.
package agy

import (
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	agydec "github.com/baby-hero-404/aicli/run/stream/agy"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Adapter implements cli.Adapter for agy. The zero value is ready to use.
type Adapter struct{ cli.Base }

var _ cli.Adapter = Adapter{}

// Name implements cli.Adapter.
func (Adapter) Name() string { return "agy" }

// OutputFormat implements cli.Adapter: agy's --output-format is "json" or "stream-json".
func (Adapter) OutputFormat(args []string) cli.Format {
	switch v, _ := cli.FlagValue(args, "--output-format"); v {
	case "stream-json":
		return cli.FormatJSONL
	case "json":
		return cli.FormatJSON
	}
	return cli.FormatText
}

// Decoder implements cli.Adapter. Only stream-json has a decoder; the single-object json
// summary does not (see docs/cli/antigravity.md).
func (Adapter) Decoder(f cli.Format) (stream.Decoder, bool) {
	if f == cli.FormatJSONL {
		return &agydec.Decoder{}, true
	}
	return nil, false
}

// StreamingArgs implements cli.Adapter.
func (Adapter) StreamingArgs(p profile.Profile, args []string) ([]string, error) {
	if len(p.StreamArgs) == 0 {
		return nil, cli.ErrUnsupported
	}
	return cli.ReplaceFlagPair(args, "--output-format", p.StreamArgs), nil
}

// WithModel implements cli.Adapter: --model <slug from agy models>, placed before -p because -p
// takes the next token as the prompt.
func (Adapter) WithModel(args []string, model string) ([]string, error) {
	return cli.InsertBeforeFlag(args, "-p", []string{"--model", model}), nil
}

// WithEffort implements cli.Adapter: --effort, placed before -p.
func (Adapter) WithEffort(args []string, effort string) ([]string, error) {
	return cli.InsertBeforeFlag(args, "-p", []string{"--effort", effort}), nil
}

// Capabilities implements cli.Adapter (levels from docs/cli/antigravity.md; which ones a model
// honours is model-dependent).
func (Adapter) Capabilities() cli.Capabilities {
	return cli.Capabilities{Model: true, Efforts: []string{"low", "medium", "high", "xhigh", "max"}}
}

// ResumeInvocation implements cli.Adapter.
func (Adapter) ResumeInvocation(args []string, sessionID string) ([]string, error) {
	return append(slices.Clone(args), "--conversation", sessionID), nil
}

// StdinPrompt implements cli.Adapter. agy's -p consumes a value, so on its no-tools profile
// the prompt is sent as one stream-json turn instead (only stream-json reads stdin).
func (a Adapter) StdinPrompt(ref string, p profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	if ref != "antigravity_notools" {
		return a.Base.StdinPrompt(ref, p, args, prompt)
	}
	line, err := a.EncodeTurn(prompt)
	if err != nil {
		return nil, nil, err
	}
	return slices.Clone(p.SessionArgs), append(line, '\n'), nil
}

// EncodeTurn implements cli.Adapter. Pinned by the contract test in run/stream; re-check it
// after a CLI upgrade before trusting a change here.
func (Adapter) EncodeTurn(prompt string) ([]byte, error) {
	return json.Marshal(map[string]any{"event": "user", "message": map[string]any{"content": prompt}})
}

// ResultLine implements cli.Adapter.
func (Adapter) ResultLine(line []byte) bool { return event(line) == "result" }

// WaitsForReady implements cli.Adapter: agy prints {"event":"init",…} as soon as it can take a
// turn.
func (Adapter) WaitsForReady() bool { return true }

// IsReadyLine implements cli.Adapter.
func (Adapter) IsReadyLine(line []byte) bool { return event(line) == "init" }

func event(line []byte) string {
	var top struct {
		Event string `json:"event"`
	}
	if json.Unmarshal(line, &top) != nil {
		return ""
	}
	return top.Event
}

var quotaPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)quota (?:exceeded|reached)`),
	regexp.MustCompile(`(?i)rate limit`),
	regexp.MustCompile(`(?i)resource_exhausted`),
	regexp.MustCompile(`(?i)too many requests`),
	regexp.MustCompile(`\b429\b`),
}

// DetectQuota implements cli.Adapter. Example reset: "Resets in 17h40m33s".
func (Adapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	if !rules.MatchAny(quotaPatterns, combined) {
		return false, 0
	}
	return true, rules.ResetInDuration(combined)
}

var authPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)not logged in`),
	regexp.MustCompile(`(?i)not authenticated`),
	regexp.MustCompile(`(?i)authentication required`),
	regexp.MustCompile(`(?i)please (log|sign) in`),
	regexp.MustCompile(`(?i)failed to authenticate`),
	// Printed by `agy -p` when no account is signed in (verified against agy 1.4.2).
	regexp.MustCompile(`(?i)authentication (failed|interrupted)`),
	regexp.MustCompile(`(?i)(oauth )?(access )?token (has been |was )?revoked`),
}

// DetectAuthInvalid implements cli.Adapter.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// Tool implements cli.Adapter.
func (Adapter) Tool() (toolchain.ToolSpec, bool) {
	return toolchain.ToolSpec{
		Name: "agy", Binary: "agy", Manifest: true,
		Env: map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "1"},
	}, true
}
