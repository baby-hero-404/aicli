// Package claude is the cli.Adapter for Anthropic's claude CLI.
package claude

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/claude/claudemodels"
	"github.com/baby-hero-404/aicli/cli/claude/claudestream"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Adapter is the cli.Adapter for claude. The zero value is ready to use.
type Adapter struct{}

var (
	_ cli.Adapter         = Adapter{}
	_ cli.ModelSelector   = Adapter{}
	_ cli.EffortSelector  = Adapter{}
	_ cli.Streamer        = Adapter{}
	_ cli.OutputDecoder   = Adapter{}
	_ cli.Resumer         = Adapter{}
	_ cli.QuotaClassifier = Adapter{}
	_ cli.AuthClassifier  = Adapter{}
	_ cli.Installer       = Adapter{}
	_ cli.StdinPrompter   = Adapter{}
	_ cli.WarmStarter     = Adapter{}
	_ cli.SchemaDeliverer = Adapter{}
	_ cli.Evidencer       = Adapter{}
	_ cli.ModelLister     = Adapter{}
	_ cli.ModelPolicer    = Adapter{}
	_ cli.SecretDescriber = Adapter{}
)

// Name implements cli.Adapter.
func (Adapter) Name() string { return "claude" }

// ParseVersion implements cli.Adapter.
func (Adapter) ParseVersion(out []byte) (string, bool) { return cli.FirstVersion(out) }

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
		return &claudestream.Decoder{Summary: f == cli.FormatJSON}, true
	}
	return nil, false
}

// StreamingArgs implements cli.Streamer.
func (Adapter) StreamingArgs(p profile.Profile, args []string) ([]string, error) {
	if len(p.StreamArgs) == 0 {
		return nil, cli.ErrUnsupported
	}
	return cli.ReplaceFlagPair(args, "--output-format", p.StreamArgs), nil
}

// WithOutputSchema implements cli.SchemaDeliverer: the flag and its value, wherever the arguments allow;
// appended when absent.
func (Adapter) WithOutputSchema(p profile.Profile, args []string, schema string) ([]string, error) {
	if p.OutputSchemaFlag == "" {
		return nil, cli.ErrUnsupported
	}
	return cli.ReplaceFlagPair(args, p.OutputSchemaFlag, []string{p.OutputSchemaFlag, schema}), nil
}

// WithModel implements cli.ModelSelector: --model accepts an alias or a full model ID.
func (Adapter) WithModel(args []string, model string) ([]string, error) {
	return cli.ReplaceFlagPair(args, "--model", []string{"--model", model}), nil
}

// WithEffort implements cli.EffortSelector.
func (Adapter) WithEffort(args []string, effort string) ([]string, error) {
	return cli.ReplaceFlagPair(args, "--effort", []string{"--effort", effort}), nil
}

// Efforts implements cli.EffortSelector. The levels are the ones every effort-capable claude
// model accepts (docs/cli/claude.md).
func (Adapter) Efforts() []string { return []string{"low", "medium", "high"} }

// ResumeInvocation implements cli.Resumer.
func (Adapter) ResumeInvocation(args []string, sessionID string) ([]string, error) {
	return append(slices.Clone(args), "--resume", sessionID), nil
}

// StdinPrompt implements cli.StdinPrompter. claude -p reads its prompt from stdin, so on the built-in
// profiles the argument that points it at a prompt file is dropped (-p is the boolean print flag and
// stays).
func (Adapter) StdinPrompt(ref string, p profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	if ref != "claude_code" && ref != "claude_code_notools" {
		return slices.Clone(args), []byte(prompt), nil
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if !strings.Contains(arg, "{prompt_file}") {
			out = append(out, arg)
		}
	}
	// Even with --disable-slash-commands claude answers a prompt that starts with "/" itself, as one of
	// its commands (recorded on 2.1.348), and the message never reaches the model.
	if strings.HasPrefix(prompt, "/") {
		prompt = "\n" + prompt
	}
	return out, []byte(prompt), nil
}

// EncodeTurn implements cli.WarmStarter. Pinned by the contract test in run/stream.
func (Adapter) EncodeTurn(prompt string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": prompt}},
		},
	})
}

// ResultLine implements cli.WarmStarter.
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

// DetectQuota implements cli.QuotaClassifier. Example reset: "Resets 12:10pm (UTC)".
func (Adapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	if !rules.MatchAny(quotaPatterns, combined) {
		return false, 0
	}
	return true, rules.ResetAtDuration(combined, time.Now())
}

// ModelPolicy implements cli.ModelPolicer. The Fable models need usage credits that a login may not
// have, so nothing but a call that names one runs it.
func (Adapter) ModelPolicy(id string) cli.ModelPolicy {
	return cli.ModelPolicy{OnlyNamed: strings.HasPrefix(id, "claude-fable-")}
}

var authPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)not logged in`),
	regexp.MustCompile(`(?i)please run\s*/login`),
	regexp.MustCompile(`(?i)invalid api key`),
	regexp.MustCompile(`(?i)failed to authenticate`),
	regexp.MustCompile(`(?i)(oauth )?(access )?token (has been |was )?revoked`),
	// "claude auth status" reports the login in this JSON field (recorded on 2.1.348 and 2.1.357).
	regexp.MustCompile(`(?i)"loggedIn"\s*:\s*false`),
}

// DetectAuthInvalid implements cli.AuthClassifier.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// ModelEvidence implements cli.ModelLister. No version's list is recorded as an account's own: claude 2.1.348
// prints the same kind of list with no login at all. The effort levels were seen in the requests of 2.1.357,
// for the models of the host's list; how much each one changes was not measured.
func (Adapter) ModelEvidence(version string) cli.ModelEvidence {
	if version != recorded {
		return cli.ModelEvidence{}
	}
	return cli.ModelEvidence{Efforts: cli.SameEfforts()}
}

// ModelProbe implements cli.ModelLister: the initialize control request, without a user turn.
func (Adapter) ModelProbe(version string, _ int) cli.ModelProbe {
	return cli.ModelProbe{Args: claudemodels.Args(), Dialogue: claudemodels.New(version, claudemodels.Signals{})}
}

// Tool implements cli.Installer.
func (Adapter) Tool() toolchain.ToolSpec {
	return toolchain.ToolSpec{
		Name: "claude", Binary: "claude", NPMPackage: "@anthropic-ai/claude-code", Postinstall: "install.cjs",
		Env: map[string]string{"DISABLE_AUTOUPDATER": "1"},
	}
}

// recorded is the only version with a record (docs/openspecs/aicli-v0.4/evidence.md). It is not taken
// from the profiles' PinnedVersion: a new pin has no record until its runs are made.
const recorded = "2.1.357"

// Evidence implements cli.Evidencer: the runs of 2026-12-24, all with a file login.
func (Adapter) Evidence(profileRef, version string) cli.Evidence {
	switch {
	case version != recorded:
	case profileRef == "claude_code_notools":
		return cli.Evidence{Text: true}
	case profileRef == "claude_code":
		return cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}
	}
	return cli.Evidence{}
}

// Seen in logins of claude 2.1.357 (2026-12-24): sk-ant-oat01-… and sk-ant-ort01-…; an API key begins with
// sk-ant-api03-.
var secretFormats = []*regexp.Regexp{regexp.MustCompile(`\bsk-ant-[a-z]+[0-9]{2}-[A-Za-z0-9_-]{20,}`)}

// SecretFormats implements cli.SecretDescriber.
func (Adapter) SecretFormats() []*regexp.Regexp { return slices.Clone(secretFormats) }

// LoginSecrets implements cli.SecretDescriber.
func (Adapter) LoginSecrets(_ string, content []byte) ([]string, bool) {
	return cli.JSONSecrets(content, "scopes", "subscriptionType", "subscriptionTypeSource", "rateLimitTier", "accountUuid", "organizationUuid")
}
