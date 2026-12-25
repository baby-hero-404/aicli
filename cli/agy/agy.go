// Package agy is the cli.Adapter for Antigravity's agy CLI.
package agy

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/agy/agymodels"
	"github.com/baby-hero-404/aicli/cli/agy/agystream"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Adapter is the cli.Adapter for agy. The zero value is ready to use.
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
	_ cli.ReadySignaler   = Adapter{}
	_ cli.Evidencer       = Adapter{}
	_ cli.ModelLister     = Adapter{}
	_ cli.QuotaReader     = Adapter{}
	_ cli.QuotaScoper     = Adapter{}
	_ cli.ModelPolicer    = Adapter{}
	_ cli.SecretDescriber = Adapter{}
)

// Name implements cli.Adapter.
func (Adapter) Name() string { return "agy" }

// ParseVersion implements cli.Adapter.
func (Adapter) ParseVersion(out []byte) (string, bool) { return cli.FirstVersion(out) }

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

// Decoder implements cli.OutputDecoder. Only stream-json has a decoder; the single-object json
// summary does not (see docs/cli/antigravity.md).
func (Adapter) Decoder(f cli.Format) (stream.Decoder, bool) {
	if f == cli.FormatJSONL {
		return &agystream.Decoder{}, true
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

// WithModel implements cli.ModelSelector: --model <slug from agy models>, placed before -p because -p
// takes the next token as the prompt.
func (Adapter) WithModel(args []string, model string) ([]string, error) {
	return cli.InsertBeforeFlag(args, "-p", []string{"--model", model}), nil
}

// WithEffort implements cli.EffortSelector: --effort, placed before -p.
func (Adapter) WithEffort(args []string, effort string) ([]string, error) {
	return cli.InsertBeforeFlag(args, "-p", []string{"--effort", effort}), nil
}

// Efforts implements cli.EffortSelector (levels from docs/cli/antigravity.md; which ones a model
// honours is model-dependent).
func (Adapter) Efforts() []string { return []string{"low", "medium", "high", "xhigh", "max"} }

// ResumeInvocation implements cli.Resumer.
func (Adapter) ResumeInvocation(args []string, sessionID string) ([]string, error) {
	return append(slices.Clone(args), "--conversation", sessionID), nil
}

// StdinPrompt implements cli.StdinPrompter. agy's -p consumes a value, so on the built-in profiles the
// prompt is sent as one stream-json turn instead (only stream-json reads stdin).
func (a Adapter) StdinPrompt(ref string, p profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	argv := slices.Clone(p.SessionArgs)
	switch ref {
	case "antigravity":
		// Without --disable-slash-commands agy could take a message for one of its commands.
		argv = []string{"--dangerously-skip-permissions", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json", "-p", ""}
	case "antigravity_notools":
	default:
		return slices.Clone(args), []byte(prompt), nil
	}
	line, err := a.EncodeTurn(prompt)
	if err != nil {
		return nil, nil, err
	}
	return argv, append(line, '\n'), nil
}

// EncodeTurn implements cli.WarmStarter. Pinned by the contract test in run/stream; re-check it
// after a CLI upgrade before trusting a change here.
func (Adapter) EncodeTurn(prompt string) ([]byte, error) {
	return json.Marshal(map[string]any{"event": "user", "message": map[string]any{"content": prompt}})
}

// ResultLine implements cli.WarmStarter.
func (Adapter) ResultLine(line []byte) bool { return event(line) == "result" }

// IsReadyLine implements cli.ReadySignaler: agy prints {"event":"init",…} as soon as it can
// take a turn.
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

// DetectQuota implements cli.QuotaClassifier. Example reset: "Resets in 17h40m33s".
func (Adapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	if !rules.MatchAny(quotaPatterns, combined) {
		return false, 0
	}
	return true, rules.ResetInDuration(combined)
}

// groupQuota is how agy says that a limit which models share is used up (both recorded on 1.6.3):
// "Third-party quota reached. Please switch to Gemini models ..." for a Claude model and "Individual quota
// reached. Please upgrade ..." for a Gemini model. Another wording covers the model that ran and no other.
var groupQuota = regexp.MustCompile(`(?i)(third-party|individual) quota reached`)

// QuotaScope implements cli.QuotaScoper.
func (Adapter) QuotaScope(combined string) cli.QuotaScope {
	if groupQuota.MatchString(combined) {
		return cli.QuotaScopeGroup
	}
	return cli.QuotaScopeUnknown
}

// ModelPolicy implements cli.ModelPolicer. "/usage" reports one limit for "Claude and GPT models" and one
// for "Gemini Models", the Orchestrators included (seen on 1.6.3).
func (Adapter) ModelPolicy(id string) cli.ModelPolicy {
	switch {
	case strings.HasPrefix(id, "claude-"), strings.HasPrefix(id, "gpt-"):
		return cli.ModelPolicy{QuotaGroup: "third-party"}
	case strings.HasPrefix(id, "gemini-"):
		return cli.ModelPolicy{QuotaGroup: "gemini"}
	}
	return cli.ModelPolicy{}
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
	// The server refused the stored refresh token (recorded on agy 1.6.1). A plain-text run also
	// scans the agent's reply, which may quote this error, so it must be a line agy printed itself
	// or the error field of its JSON summary: inside a reply the quotes around "error" are escaped.
	regexp.MustCompile(`(?m)^[Ee]rror: Eligibility check failed: .*oauth2: "invalid_grant"`),
	regexp.MustCompile(`"error":\s*"Eligibility check failed: .*oauth2: \\"invalid_grant\\"`),
}

// DetectAuthInvalid implements cli.AuthClassifier.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// recorded is the only version with a record (docs/openspecs/aicli-v0.4/evidence.md). It is not taken
// from the profiles' PinnedVersion: a new pin has no record until its runs are made.
const recorded = "1.6.3"

// probesRecorded reports whether version's answers about a login were recorded with a real file login.
func probesRecorded(version string) bool { return version == recorded }

// ModelEvidence implements cli.ModelLister. The effort is part of agy's model names, so no level is
// recorded.
func (Adapter) ModelEvidence(version string) cli.ModelEvidence {
	return cli.ModelEvidence{Safe: probesRecorded(version)}
}

// ModelProbe implements cli.ModelLister: `agy models`. The list is the account's own: signed out, or
// without its backend, agy fails instead of printing one.
func (Adapter) ModelProbe(version string, _ int) cli.ModelProbe {
	signals := agymodels.Signals{Live: probesRecorded(version)}
	return cli.ModelProbe{Args: agymodels.Args(), Dialogue: agymodels.New(signals)}
}

// QuotaVerified implements cli.QuotaReader.
func (Adapter) QuotaVerified(version string) bool { return probesRecorded(version) }

// QuotaProbe implements cli.QuotaReader: `agy usage --json`.
func (Adapter) QuotaProbe(string) cli.QuotaProbe {
	return cli.QuotaProbe{Args: agymodels.QuotaArgs(), Dialogue: agymodels.NewQuota()}
}

// Tool implements cli.Installer.
func (Adapter) Tool() toolchain.ToolSpec {
	return toolchain.ToolSpec{
		Name: "agy", Binary: "agy",
		// What its official installer reads (antigravity.google/cli/install.sh).
		Manifest: toolchain.Manifest{
			URL:            "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_{arch}.json",
			DownloadPrefix: "https://storage.googleapis.com/antigravity-public/",
			File:           "antigravity",
		},
		Env: map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "1"},
	}
}

// Evidence implements cli.Evidencer: the runs of 2026-12-24, with a file login. The text profile used
// tools in its canary check, so it has no record.
func (Adapter) Evidence(profileRef, version string) cli.Evidence {
	if profileRef == "antigravity" && version == recorded {
		return cli.Evidence{Agent: true, Stream: true, Resume: true, ResumeModel: true}
	}
	return cli.Evidence{}
}

// Seen in logins of agy 1.6.3 (2026-12-24): Google's access and refresh tokens.
var secretFormats = []*regexp.Regexp{
	regexp.MustCompile(`\bya29\.[A-Za-z0-9._-]{20,}`),
	regexp.MustCompile(`\b1//[A-Za-z0-9_-]{20,}`),
}

// SecretFormats implements cli.SecretDescriber.
func (Adapter) SecretFormats() []*regexp.Regexp { return slices.Clone(secretFormats) }

// LoginSecrets implements cli.SecretDescriber.
func (Adapter) LoginSecrets(_ string, content []byte) ([]string, bool) {
	return cli.JSONSecrets(content, "auth_method", "id_token_email", "tier_display_name", "token_type", "expiry")
}
