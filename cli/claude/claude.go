// Package claude is the cli.Adapter for Anthropic's claude CLI.
package claude

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	claudedec "github.com/baby-hero-404/aicli/run/stream/claude"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Adapter implements cli.Adapter for claude. The zero value is ready to use.
type Adapter struct{ cli.Base }

var _ cli.Adapter = Adapter{}

// Name implements cli.Adapter.
func (Adapter) Name() string { return "claude" }

// OutputFormat implements cli.Adapter.
func (Adapter) OutputFormat(args []string) cli.Format {
	switch v, _ := cli.FlagValue(args, "--output-format"); v {
	case "stream-json":
		return cli.FormatJSONL
	case "json":
		return cli.FormatJSON
	}
	return cli.FormatText
}

// Decoder accepts both the single result object and the event stream.
func (Adapter) Decoder(f cli.Format) (stream.Decoder, bool) {
	if f == cli.FormatJSONL || f == cli.FormatJSON {
		return &claudedec.Decoder{Summary: f == cli.FormatJSON}, true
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

// WithOutputSchema implements cli.Adapter: the flag and its value, wherever the arguments allow;
// appended when absent.
func (Adapter) WithOutputSchema(p profile.Profile, args []string, schema string) ([]string, error) {
	if p.OutputSchemaFlag == "" {
		return nil, cli.ErrUnsupported
	}
	return cli.ReplaceFlagPair(args, p.OutputSchemaFlag, []string{p.OutputSchemaFlag, schema}), nil
}

// WithModel implements cli.Adapter: --model accepts an alias or a full model ID.
func (Adapter) WithModel(args []string, model string) ([]string, error) {
	return cli.ReplaceFlagPair(args, "--model", []string{"--model", model}), nil
}

// WithEffort implements cli.Adapter.
func (Adapter) WithEffort(args []string, effort string) ([]string, error) {
	return cli.ReplaceFlagPair(args, "--effort", []string{"--effort", effort}), nil
}

// Capabilities implements cli.Adapter. The levels are the ones every effort-capable claude
// model accepts (docs/cli/claude.md).
func (Adapter) Capabilities() cli.Capabilities {
	return cli.Capabilities{Model: true, Efforts: []string{"low", "medium", "high"}}
}

// ResumeInvocation implements cli.Adapter.
func (Adapter) ResumeInvocation(args []string, sessionID string) ([]string, error) {
	return append(slices.Clone(args), "--resume", sessionID), nil
}

// StdinPrompt implements cli.Adapter. On the no-tools profile the prompt reaches claude on
// stdin, so the argument that points it at a prompt file is dropped (-p is the boolean print
// flag and stays).
func (a Adapter) StdinPrompt(ref string, p profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	if ref != "claude_code_notools" {
		return a.Base.StdinPrompt(ref, p, args, prompt)
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if !strings.Contains(arg, "{prompt_file}") {
			out = append(out, arg)
		}
	}
	return out, []byte(prompt), nil
}

// EncodeTurn implements cli.Adapter. Pinned by the contract test in run/stream.
func (Adapter) EncodeTurn(prompt string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": prompt}},
		},
	})
}

// ResultLine implements cli.Adapter.
func (Adapter) ResultLine(line []byte) bool {
	var top struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &top) == nil && top.Type == "result"
}

var quotaPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)usage limit reached`),
	regexp.MustCompile(`(?i)session limit`),
	regexp.MustCompile(`(?i)rate limit`),
}

// DetectQuota implements cli.Adapter. Example reset: "Resets 12:10pm (UTC)".
func (Adapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	if !rules.MatchAny(quotaPatterns, combined) {
		return false, 0
	}
	return true, rules.ResetAtDuration(combined, time.Now())
}

var authPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)not logged in`),
	regexp.MustCompile(`(?i)please run\s*/login`),
	regexp.MustCompile(`(?i)invalid api key`),
	regexp.MustCompile(`(?i)failed to authenticate`),
	regexp.MustCompile(`(?i)(oauth )?(access )?token (has been |was )?revoked`),
	// "claude auth status" exits 0 regardless of login state and reports it via this JSON
	// field instead — verified against the real binary.
	regexp.MustCompile(`(?i)"loggedIn"\s*:\s*false`),
}

// DetectAuthInvalid implements cli.Adapter.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// Tool implements cli.Adapter.
func (Adapter) Tool() (toolchain.ToolSpec, bool) {
	return toolchain.ToolSpec{
		Name: "claude", Binary: "claude", NPMPackage: "@anthropic-ai/claude-code", Postinstall: "install.cjs",
		Env: map[string]string{"DISABLE_AUTOUPDATER": "1"},
	}, true
}
