// Package codex is the cli.Adapter for OpenAI's codex CLI.
package codex

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/codex/codexmodels"
	"github.com/baby-hero-404/aicli/cli/codex/codexstream"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/toolchain"
)

// Adapter is the cli.Adapter for codex. The zero value is ready to use.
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
	_ cli.SchemaDeliverer = Adapter{}
	_ cli.StatePreparer   = Adapter{}
	_ cli.Evidencer       = Adapter{}
	_ cli.ModelLister     = Adapter{}
	_ cli.QuotaReader     = Adapter{}
)

// Name implements cli.Adapter.
func (Adapter) Name() string { return "codex" }

// ParseVersion implements cli.Adapter.
func (Adapter) ParseVersion(out []byte) (string, bool) { return cli.FirstVersion(out) }

// OutputFormat implements cli.Adapter: `codex exec --json` prints JSONL.
func (Adapter) OutputFormat(args []string) cli.Format {
	if slices.Contains(args, "--json") {
		return cli.FormatJSONL
	}
	return cli.FormatText
}

// Decoder implements cli.OutputDecoder: `exec --json` prints JSONL.
func (Adapter) Decoder(f cli.Format) (stream.Decoder, bool) {
	if f == cli.FormatJSONL {
		return &codexstream.Decoder{}, true
	}
	return nil, false
}

// StreamingArgs implements cli.Streamer: --json right after exec, unless it is already there.
func (Adapter) StreamingArgs(p profile.Profile, args []string) ([]string, error) {
	if len(p.StreamArgs) == 0 {
		return nil, cli.ErrUnsupported
	}
	if slices.Contains(args, "--json") {
		return slices.Clone(args), nil
	}
	if len(args) == 0 || args[0] != "exec" {
		return nil, fmt.Errorf("%w: codex streaming needs arguments that start with exec", cli.ErrInvalidArgs)
	}
	return append([]string{"exec", "--json"}, args[1:]...), nil
}

// ResumeInvocation implements cli.Resumer. Codex resumes with a subcommand placed before the
// prompt: `codex exec resume [flags...] <id> <prompt>`. The last token of args is the prompt.
func (Adapter) ResumeInvocation(args []string, sessionID string) ([]string, error) {
	if len(args) < 2 || args[0] != "exec" {
		return nil, fmt.Errorf("%w: codex resume needs arguments that start with exec and end with a prompt", cli.ErrInvalidArgs)
	}
	if slices.Contains(args, "resume") {
		return nil, fmt.Errorf("%w: arguments already contain resume", cli.ErrInvalidArgs)
	}
	last := len(args) - 1
	out := make([]string, 0, len(args)+2)
	out = append(out, "exec", "resume")
	out = append(out, args[1:last]...)
	return append(out, sessionID, args[last]), nil
}

// WithModel implements cli.ModelSelector: -m <model> right after exec.
func (Adapter) WithModel(args []string, model string) ([]string, error) {
	if len(args) == 0 || args[0] != "exec" || model == "" {
		return nil, fmt.Errorf("%w: codex model needs arguments that start with exec", cli.ErrInvalidArgs)
	}
	out := append([]string{"exec", "-m", model}, args[1:]...)
	return out, nil
}

// WithEffort implements cli.EffortSelector: a config override right after exec,
// -c model_reasoning_effort="<effort>" (the value is TOML).
func (Adapter) WithEffort(args []string, effort string) ([]string, error) {
	if len(args) == 0 || args[0] != "exec" || effort == "" {
		return nil, fmt.Errorf("%w: codex effort needs arguments that start with exec", cli.ErrInvalidArgs)
	}
	return append([]string{"exec", "-c", `model_reasoning_effort="` + effort + `"`}, args[1:]...), nil
}

// Efforts implements cli.EffortSelector: levels every reasoning codex model accepts
// (docs/cli/codex.md).
func (Adapter) Efforts() []string { return []string{"low", "medium", "high"} }

// WithOutputSchema implements cli.SchemaDeliverer: <flag> <value> right after exec.
func (Adapter) WithOutputSchema(p profile.Profile, args []string, schema string) ([]string, error) {
	if p.OutputSchemaFlag == "" {
		return nil, cli.ErrUnsupported
	}
	if len(args) == 0 {
		return []string{p.OutputSchemaFlag, schema}, nil
	}
	if args[0] != "exec" {
		return nil, fmt.Errorf("%w: codex schema needs arguments that start with exec", cli.ErrInvalidArgs)
	}
	return append([]string{"exec", p.OutputSchemaFlag, schema}, args[1:]...), nil
}

// textCatalog is Codex's private model catalog for the no-tools profile. Codex's built-in
// catalog can register tools independently of the CLI feature switches, so supply a single
// model with no patch type, code mode or shell, and keep the project root inside the state
// directory so a prompt cannot expand skills from the surrounding workspace. Recheck tool
// exposure on upgrades.
const modelPlaceholder = "{{model}}"

// defaultModel is the one model of the private catalog when the run does not ask for another.
const defaultModel = "gpt-6.2-astra"

const textCatalog = `{"models":[{
	"slug":"` + modelPlaceholder + `","display_name":"GPT-6.2 Astra","input_modalities":["text"],
	"visibility":"list","supported_in_api":true,"priority":1,"shell_type":"disabled",
	"truncation_policy":{"mode":"tokens","limit":10000},"supported_reasoning_levels":[],
	"supports_parallel_tool_calls":false,"experimental_supported_tools":[],
	"support_verbosity":false,"supports_reasoning_summaries":false,
	"base_instructions":"Answer the user using only the supplied text. No tools are available."
}]}`

// PrepareState implements cli.StatePreparer: the no-tools profile reads catalog.json from its state
// directory.
func (Adapter) PrepareState(ref string, _ profile.Profile, req cli.StateRequest, hostStateDir string) error {
	if ref != "openai_codex_notools" {
		return nil
	}
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	return cli.WriteStateFile(hostStateDir, "catalog.json", strings.ReplaceAll(textCatalog, modelPlaceholder, model))
}

var quotaPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)rate limit`),
	regexp.MustCompile(`(?i)quota exceeded`),
	regexp.MustCompile(`(?i)too many requests`),
	regexp.MustCompile(`\b429\b`),
}

// DetectQuota implements cli.QuotaClassifier. Codex states no reset time.
func (Adapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	return rules.MatchAny(quotaPatterns, combined), 0
}

var authPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)not logged in`),
	regexp.MustCompile(`(?i)please run\s*['"]?codex login`),
	regexp.MustCompile(`(?i)authentication required`),
	regexp.MustCompile(`(?i)failed to authenticate`),
	regexp.MustCompile(`(?i)(oauth )?(access )?token (has been |was )?revoked`),
}

// DetectAuthInvalid implements cli.AuthClassifier.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// ModelEvidence implements cli.ModelLister. No version is recorded yet: the app server gives no sign
// of whether a list is the account's own or the one built into the binary.
func (Adapter) ModelEvidence(string) cli.ModelEvidence { return cli.ModelEvidence{} }

// ModelProbe implements cli.ModelLister: `codex app-server`, asked for model/list. The no-tools
// profile's private catalog is not passed, or codex would list that.
func (Adapter) ModelProbe(version string, maxPages int) cli.ModelProbe {
	return cli.ModelProbe{Args: codexmodels.Args(), Dialogue: codexmodels.New(version, maxPages, codexmodels.Signals{})}
}

// QuotaVerified implements cli.QuotaReader. No version is recorded yet: the reading was only seen
// signed out, where codex refuses it.
func (Adapter) QuotaVerified(string) bool { return false }

// QuotaProbe implements cli.QuotaReader: `codex app-server`, asked for account/rateLimits/read.
func (Adapter) QuotaProbe(version string) cli.QuotaProbe {
	return cli.QuotaProbe{Args: codexmodels.Args(), Dialogue: codexmodels.NewQuota(version)}
}

// Tool implements cli.Installer.
func (Adapter) Tool() toolchain.ToolSpec {
	return toolchain.ToolSpec{Name: "codex", Binary: "codex", NPMPackage: "@openai/codex"}
}

// Evidence implements cli.Evidencer: the runs of 2026-12-19 (docs/agents.md), with a file login. The
// text profile is pinned to 0.177.3, on which its canary check has not been run.
func (Adapter) Evidence(profileRef, version string) cli.Evidence {
	switch {
	case profileRef == "openai_codex_notools" && version == "0.179.0":
		return cli.Evidence{Text: true}
	case profileRef == "openai_codex" && version == "0.179.0":
		return cli.Evidence{Agent: true, Stream: true, Schema: true}
	}
	return cli.Evidence{}
}
