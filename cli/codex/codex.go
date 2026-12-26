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
	_ cli.StdinPrompter   = Adapter{}
	_ cli.SecretDescriber = Adapter{}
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

// StdinPrompt implements cli.StdinPrompter. `codex exec -` reads the prompt from stdin, so the agent
// profile's instruction to read a prompt file becomes "-", which stays last for ResumeInvocation. The
// no-tools profile already ends with "-".
func (Adapter) StdinPrompt(ref string, _ profile.Profile, args []string, prompt string) ([]string, []byte, error) {
	out := slices.Clone(args)
	if ref == "openai_codex" {
		for i, arg := range out {
			if strings.Contains(arg, "{prompt_file}") {
				out[i] = "-"
			}
		}
	}
	return out, []byte(prompt), nil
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

// WithPictures implements cli.PictureTaker: --image <path> right after exec, once for every picture. The flag takes every
// value up to the next flag and splits them at commas, so it never stands before the prompt.
func (Adapter) WithPictures(args []string, paths []string) ([]string, error) {
	if len(args) < 2 || args[0] != "exec" || !strings.HasPrefix(args[1], "-") || args[1] == "-" {
		return nil, fmt.Errorf("%w: codex pictures need arguments that start with exec and a flag", cli.ErrInvalidArgs)
	}
	out := []string{"exec"}
	for _, p := range paths {
		if strings.Contains(p, ",") {
			return nil, fmt.Errorf("%w: codex splits the picture path %q at its comma", cli.ErrInvalidArgs, p)
		}
		out = append(out, "--image", p)
	}
	return append(out, args[1:]...), nil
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

// textCatalog is Codex's private model catalog for the no-tools and image profiles. Codex's built-in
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

// What imageCatalog has in place of textCatalog's. Codex offers its picture tool only to a model that takes pictures.
const (
	textInput, imageInput               = `"input_modalities":["text"]`, `"input_modalities":["text","image"]`
	textInstructions, imageInstructions = "Answer the user using only the supplied text. No tools are available.",
		"Make the picture the user describes with the image generation tool. Call it once, then answer with one word."
)

// imageCatalog is the catalog of the image profile.
func imageCatalog() string {
	return strings.NewReplacer(textInput, imageInput, textInstructions, imageInstructions).Replace(textCatalog)
}

// PrepareState implements cli.StatePreparer: the no-tools and image profiles read catalog.json from their
// state directory.
func (Adapter) PrepareState(ref string, _ profile.Profile, req cli.StateRequest, hostStateDir string) error {
	catalog := ""
	switch ref {
	case "openai_codex_notools":
		catalog = textCatalog
	case "openai_codex_image":
		catalog = imageCatalog()
	default:
		return nil
	}
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	return cli.WriteStateFile(hostStateDir, "catalog.json", strings.ReplaceAll(catalog, modelPlaceholder, model))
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
	// The server refused the refresh token (recorded on codex 0.177.3): the line on stderr, or the
	// message of the failed turn. Anchored, because a plain-text run also scans the agent's reply.
	regexp.MustCompile(`(?m)^(ERROR: |\{"message":")Your access token could not be refreshed\. Please log out and sign in again`),
	regexp.MustCompile(`(?i)not logged in`),
	regexp.MustCompile(`(?i)please run\s*['"]?codex login`),
	regexp.MustCompile(`(?i)authentication required`),
	regexp.MustCompile(`(?i)failed to authenticate`),
	regexp.MustCompile(`(?i)(oauth )?(access )?token (has been |was )?revoked`),
}

// DetectAuthInvalid implements cli.AuthClassifier.
func (Adapter) DetectAuthInvalid(window string) bool { return rules.MatchAny(authPatterns, window) }

// recorded is the only version with a record (docs/openspecs/aicli-v0.4/evidence.md). It is not taken
// from the profiles' PinnedVersion: a new pin has no record until its runs are made.
const recorded = "0.180.0"

// probesRecorded reports whether version's model list and limits were read with a real file login. The
// list held models that the binary does not know by itself, so it comes from the account.
func probesRecorded(version string) bool { return version == recorded }

// ModelEvidence implements cli.ModelLister. The effort levels were seen in the requests of codex 0.180.0; how
// much each one changes was not measured. Its own levels (ultra, persistent) are left out.
func (Adapter) ModelEvidence(version string) cli.ModelEvidence {
	if !probesRecorded(version) {
		return cli.ModelEvidence{}
	}
	return cli.ModelEvidence{Safe: true, Efforts: cli.SameEfforts()}
}

// ModelProbe implements cli.ModelLister: `codex app-server`, asked for model/list. The no-tools
// profile's private catalog is not passed, or codex would list that.
func (Adapter) ModelProbe(version string, maxPages int) cli.ModelProbe {
	signals := codexmodels.Signals{Live: probesRecorded(version)}
	return cli.ModelProbe{Args: codexmodels.Args(), Dialogue: codexmodels.New(version, maxPages, signals)}
}

// QuotaVerified implements cli.QuotaReader.
func (Adapter) QuotaVerified(version string) bool { return probesRecorded(version) }

// QuotaProbe implements cli.QuotaReader: `codex app-server`, asked for account/rateLimits/read.
func (Adapter) QuotaProbe(version string) cli.QuotaProbe {
	return cli.QuotaProbe{Args: codexmodels.Args(), Dialogue: codexmodels.NewQuota(version)}
}

// Tool implements cli.Installer.
func (Adapter) Tool() toolchain.ToolSpec {
	return toolchain.ToolSpec{Name: "codex", Binary: "codex", NPMPackage: "@openai/codex"}
}

// Evidence implements cli.Evidencer: the runs of 2026-12-24, all with a file login.
func (Adapter) Evidence(profileRef, version string) cli.Evidence {
	switch {
	case version != recorded:
	case profileRef == "openai_codex_notools":
		return cli.Evidence{Text: true}
	case profileRef == "openai_codex":
		return cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}
	}
	return cli.Evidence{}
}

// Seen in logins of codex 0.180.0 (2026-12-24): signed tokens in three parts, and a refresh token that
// begins with rt_ or rt.; an API key begins with sk-.
var secretFormats = []*regexp.Regexp{
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`\brt[_.][A-Za-z0-9._-]{20,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),
}

// SecretFormats implements cli.SecretDescriber.
func (Adapter) SecretFormats() []*regexp.Regexp { return slices.Clone(secretFormats) }

// LoginSecrets implements cli.SecretDescriber.
func (Adapter) LoginSecrets(_ string, content []byte) ([]string, bool) {
	return cli.JSONSecrets(content, "auth_mode", "last_refresh", "account_id", "login_owner_id", "oauth_provenance")
}
