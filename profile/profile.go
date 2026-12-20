// Package profile is the registry of built-in AI coding CLI profiles (claude, codex, agy):
// how to invoke each one headlessly and how to check its login state.
package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// Profile is a built-in description of how to invoke one AI coding CLI headlessly.
type Profile struct {
	// CLI names the cli.Adapter that owns this profile's vendor-specific behavior ("codex",
	// "claude", "agy"). Everything else here is declarative data.
	CLI                string   `json:"cli"`
	Command            string   `json:"command"`
	Args               []string `json:"args"`
	AuthCheckCommand   string   `json:"auth_check_command,omitempty"`
	TimeoutMinutes     int      `json:"timeout_minutes"`
	CredentialProvider string   `json:"credential_provider,omitempty"`
	// StateDirs are the directories, relative to HOME, where the CLI keeps its login and
	// session state. Mount one per-account host directory at each of them to keep accounts
	// apart and to persist a login across runs.
	StateDirs []string `json:"state_dirs"`
	// CredentialFiles are the files, relative to HOME and inside StateDirs, that hold the login
	// of the CLI when it is a plain file. A caller that reuses a login reads exactly these and
	// passes them as run.Request.CredentialFiles. Empty means the login is not a known plain file
	// (for example agy on a host that keeps it in the system keyring), so nothing can be reused
	// by copying.
	CredentialFiles []string `json:"credential_files,omitempty"`
	// StateEnv maps an environment variable to a directory relative to HOME. Setting it makes
	// the CLI keep all of its state inside StateDirs (for example claude otherwise also writes
	// ~/.claude.json at the root of HOME). Resolve it for a given HOME with Env.
	StateEnv map[string]string `json:"state_env,omitempty"`
	// StreamArgs are the flags that make the CLI print its progress as machine-readable
	// events while it runs (replacing the "--output-format <fmt>" pair in Args). Empty means
	// the profile cannot stream. Apply them with StreamingArgs.
	StreamArgs []string `json:"stream_args,omitempty"`
	// SessionArgs are the flags that make the CLI stay open, reading one turn at a time from
	// stdin as newline-delimited JSON and printing one result per turn, instead of taking a
	// single prompt and exiting (used in place of Args by run.Runner.StartSession). Empty means
	// the profile does not support a warm session; a caller gets cli.ErrUnsupported.
	SessionArgs []string `json:"session_args,omitempty"`
	// NoTools is true when Args disable every tool of the CLI and grant no permission bypass,
	// so a run can only produce text. Runtimes without isolation run only such profiles unless
	// the operator allows more.
	NoTools bool `json:"no_tools,omitempty"`
	// OutputSchemaFlag is the CLI flag that takes a JSON Schema for the final answer (for
	// example "--output-schema"); empty means the CLI cannot be given one. How the schema is
	// passed is the adapter's business.
	OutputSchemaFlag string `json:"output_schema_flag,omitempty"`
	// OutputSchemaMode says how OutputSchemaFlag takes the schema: "file" (a path to a file the
	// run's state directory holds) or "inline" (the compact JSON itself).
	OutputSchemaMode string `json:"output_schema_mode,omitempty"`
	// CredentialEnv lists the environment variables the CLI reads an API key or token from.
	// Only these names may be passed as run.Request.CredentialEnv; a variable outside the list
	// is rejected, so a caller cannot smuggle an arbitrary one in through the credential path.
	CredentialEnv []string `json:"credential_env,omitempty"`
	// LoginCommand is the CLI's interactive login command (argv, the CLI name first). aicli-auth
	// runs it in a private temporary HOME to create an account. Empty means the CLI has no login
	// aicli can drive. Unverified until Phase 0 records it against a pinned binary.
	LoginCommand []string `json:"login_command,omitempty"`
	// PinnedVersion is the exact CLI version (the first x.y.z token of `<command> --version`)
	// a no-tools profile was verified against. A run of such a profile checks the binary's
	// version first and fails on any other. Empty means no version is enforced.
	PinnedVersion string `json:"pinned_version,omitempty"`
}

// Env returns StateEnv resolved against home, e.g. {"CLAUDE_CONFIG_DIR": "/home/agent/.claude"}.
// Pass it to every process that runs this CLI, including login sessions, so state always lands
// in the same place.
func (p Profile) Env(home string) map[string]string {
	if len(p.StateEnv) == 0 {
		return nil
	}
	out := make(map[string]string, len(p.StateEnv))
	for k, rel := range p.StateEnv {
		out[k] = path.Join(home, rel)
	}
	return out
}

// promptFileInstruction is embedded (not the bare {prompt_file} path alone)
// as the literal prompt-text argument for claude/codex/agy: none of the
// three actually accept a raw file path as their headless prompt argument
// (per each tool's headless documentation, all three take literal instruction
// text — e.g. `claude -p "Analyze this project"`); a bare path there would
// be read as prompt text equal to the path string itself, not the file's
// contents. Wrapping it in a sentence works because all three are agentic
// coding CLIs with their own file-read tool, so they open the referenced
// file themselves. The caller's {prompt_file} substitution is expected to do a plain
// string replace, so this works for any future profile that instead wires
// a real --file/--prompt-file flag by using a bare {prompt_file} arg.
const promptFileInstruction = "Read and follow the complete task instructions in the file {prompt_file}, then carry them out."

// cliProfileTimeoutMinutes is the wall-clock cap on a single CLI step.
//
// This was 30 minutes, which silently overrode the engine's own 3h default
// *downward* and killed healthy long runs — a spec-first implement step on a
// real codebase routinely runs for hours. Five hours makes it a genuine
// backstop. Stall detection is not this knob's job and is deliberately
// untouched: sandbox.DefaultIdleTimeout (15m) kills a step with no
// stdout/stderr activity, so a working agent prints and a hung one does not.
// A CLI step is killed for silence, not for duration.
const cliProfileTimeoutMinutes = 300

// profiles is the built-in registry of known CLI coding tools, keyed by
// the profile ref callers select (e.g. "claude_code").
var profiles = map[string]Profile{
	"claude_code": {
		CLI:     "claude",
		Command: "claude",
		// --output-format json is appended last (valid ordering per claude's headless
		// docs: `claude -p "..." --output-format json`) so a caller can extract
		// total_cost_usd/duration_ms/usage from the trailing JSON summary object claude
		// prints on exit.
		Args: []string{"--allowedTools", "Read,Edit,Write,Bash", "-p", promptFileInstruction, "--output-format", "json"},
		// "claude auth status" is read-only (no side effects) and always
		// exits 0 regardless of login state, reporting it instead via a
		// `"loggedIn": bool` JSON field (verified against the real binary) —
		// exit-code-only checking would let a logged-out credential pass
		// Preflight, so rules.DetectAuthInvalid checks this output
		// for the loggedIn:false signature instead of trusting exit 0.
		AuthCheckCommand:   "claude auth status",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:claude",
		// Verified against the binary: with CLAUDE_CONFIG_DIR set, claude keeps .claude.json
		// inside that directory instead of at the root of HOME.
		StateDirs:  []string{".claude"},
		StateEnv:   map[string]string{"CLAUDE_CONFIG_DIR": ".claude"},
		StreamArgs: claudeStreamArgs,
		// The file login of `claude auth login` (claude.ai account).
		CredentialFiles: []string{".claude/.credentials.json"},
		LoginCommand:    []string{"claude", "auth", "login"},
		// Unverified until Phase 0 gate 1 records them against a pinned binary.
		CredentialEnv: []string{"ANTHROPIC_API_KEY"},
	},
	"openai_codex": {
		CLI:     "codex",
		Command: "codex",
		// Plain text output by default; with Request.OnEvent the adapter adds `--json` and
		// decodes the JSONL events (run/stream/codex). Resume uses `codex exec resume <id>`.
		Args: []string{"exec", "--dangerously-bypass-approvals-and-sandbox", promptFileInstruction},
		// "codex login status" is read-only and prints "Logged in using
		// ChatGPT" on success (verified against the real binary).
		AuthCheckCommand:   "codex login status",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:codex",
		// Verified against the binary: codex keeps its state in ${CODEX_HOME:-$HOME/.codex}.
		StateDirs:  []string{".codex"},
		StreamArgs: codexStreamArgs,
		// Verified by listing file names on a real host (2026-12-09): the login is auth.json.
		// The rest of ~/.codex is instructions, rules, history and caches, not login.
		CredentialFiles: []string{".codex/auth.json"},
		CredentialEnv:   []string{"CODEX_API_KEY"},
		LoginCommand:    []string{"codex", "login"},
	},
	"openai_codex_notools": {
		CLI:           "codex",
		Command:       "codex",
		NoTools:       true,
		PinnedVersion: "0.177.3",
		// Run supplies a private, text-only model catalog. Read-only alone still
		// exposes tools, and built-in model metadata can enable patch or code mode.
		Args: []string{
			"exec", "--sandbox", "read-only", "--ephemeral", "--ignore-user-config", "--ignore-rules",
			"--skip-git-repo-check", "--strict-config", "--json", "-C", "{state_dir}",
			"-c", `model_catalog_json="catalog.json"`, "-c", `project_root_markers=["catalog.json"]`,
			"-c", `approval_policy="never"`, "-c", `web_search="disabled"`, "-c", "mcp_servers={}",
			"-c", "project_doc_max_bytes=0", "-c", "skills.bundled.enabled=false", "-c", "skills.include_instructions=false",
			"-c", "tools.update_plan.enabled=false", "-c", "tools.experimental_request_user_input.enabled=false",
			"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "exec_permission_approvals",
			"--disable", "goals", "--disable", "image_generation", "--disable", "view_image",
			"--disable", "multi_agent", "--disable", "multi_agent_v2", "--disable", "apps",
			"--disable", "plugins", "--disable", "hooks", "--disable", "code_mode", "--disable", "js_repl", "-",
		},
		AuthCheckCommand:   "codex login status",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:codex",
		StateDirs:          []string{".codex"},
		CredentialFiles:    []string{".codex/auth.json"},
		StreamArgs:         codexStreamArgs,
		// Unverified until Phase 0 gate 1 records them against the pinned binary.
		CredentialEnv:    []string{"CODEX_API_KEY"},
		LoginCommand:     []string{"codex", "login"},
		OutputSchemaFlag: "--output-schema", OutputSchemaMode: "file",
	},
	"antigravity": {
		CLI:     "agy",
		Command: "agy",
		// agy's flag parser is Go stdlib `flag` (its --help text is the
		// literal flag.PrintDefaults() format), where -p/--print/--prompt is
		// a value flag: whatever token immediately follows -p becomes its
		// value (the prompt), not the next positional. With
		// {"-p", "--dangerously-skip-permissions", instruction} the CLI
		// literally used "--dangerously-skip-permissions" as the prompt —
		// confirmed from a real run's captured output, which was agy
		// explaining that flag instead of analyzing the repo (the
		// requested output file was never written). -p's value must be the
		// very next arg, so boolean flags go first. The real binary is
		// `agy` (not `antigravity`) and `-p` must sit immediately before the prompt.
		// --output-format json appended last, same rationale/placement as
		// claude_code above.
		Args: []string{"--dangerously-skip-permissions", "-p", promptFileInstruction, "--output-format", "json"},
		// "agy models" needs a signed-in account: logged out it exits 1 with "Please sign in"
		// (verified against the real binary). "agy --version" always succeeds, so it would let a
		// logged-out credential through, after which a run blocks waiting for an auth code.
		AuthCheckCommand:   "agy models",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:antigravity",
		StateDirs:          []string{".gemini"},
		StreamArgs:         agyStreamArgs,
		// Recorded 2026-12-19 from a login inside a container (agy 1.6.1): the OAuth token is a file.
		CredentialFiles: []string{".gemini/antigravity-cli/antigravity-oauth-token"},
	},
	"claude_code_notools": {
		CLI:                "claude",
		Command:            "claude",
		NoTools:            true,
		Args:               []string{"--tools", "", "--safe-mode", "--strict-mcp-config", "-p", promptFileInstruction, "--output-format", "json"},
		AuthCheckCommand:   "claude auth status",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:claude",
		StateDirs:          []string{".claude"},
		StateEnv:           map[string]string{"CLAUDE_CONFIG_DIR": ".claude"},
		StreamArgs:         claudeStreamArgs,
		CredentialFiles:    []string{".claude/.credentials.json"},
		LoginCommand:       []string{"claude", "auth", "login"},
		PinnedVersion:      "2.1.348",
		// Lockdown proven with verify-notools on claude 2.1.348 (2026-12-20) and 2.1.353
		// (2026-12-19); run verify-notools again after each CLI upgrade.
		// Unverified until Phase 0 gate 1 records them against a pinned binary.
		CredentialEnv:    []string{"ANTHROPIC_API_KEY"},
		OutputSchemaFlag: "--json-schema", OutputSchemaMode: "inline",
		// Verified against the real binary (2026-10-31): claude prints nothing at all, not even
		// its own "system/init" line, until the first turn's bytes reach stdin — unlike agy.
		// run.Session.Ready() treats this profile's readiness as "the process is alive", not as
		// a line to wait for. Measured 5x: pre-spawning does not beat a one-shot run (see
		// faster-learning/docs/openspecs/ai-cli-warm-pool/tasks.md Phase 0), so no caller enables
		// warming for this profile today — SessionArgs exists so it can be reused if that
		// changes, not because it is currently recommended.
		SessionArgs: []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config", "--tools", ""},
	},
	"antigravity_notools": {
		CLI:     "agy",
		Command: "agy",
		// NoTools stays false until a pinned agy binary is shown, with canary files, to run no
		// tool and load no MCP server from the workspace (docs/openspecs/aicli-v0.4). NoTools
		// lets sandbox/host run a profile with no container, so it must not be claimed unproven.
		NoTools:            false,
		Args:               []string{"--disable-slash-commands", "--output-format", "json", "-p", promptFileInstruction},
		AuthCheckCommand:   "agy models",
		TimeoutMinutes:     cliProfileTimeoutMinutes,
		CredentialProvider: "cli:antigravity",
		StateDirs:          []string{".gemini"},
		StreamArgs:         agyStreamArgs,
		// Recorded 2026-12-19 from a login inside a container (agy 1.6.1): the OAuth token is a file.
		CredentialFiles: []string{".gemini/antigravity-cli/antigravity-oauth-token"},
		// Verified against the real binary (2026-10-31): agy prints {"event":"init",…} as soon
		// as it is ready, before any stdin data — run.Session.Ready() waits for that line. A
		// turn on an already-ready process measured ~2.7-3.2s vs ~11s cold spawn-to-ready, so
		// this is the profile the warm pool actually targets.
		SessionArgs: []string{"--sandbox", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json", "-p", ""},
	},
}

// claudeStreamArgs makes claude print NDJSON events (see run/stream/claude); stream-json under
// -p requires --verbose.
var claudeStreamArgs = []string{"--output-format", "stream-json", "--verbose"}

// codexStreamArgs marks the profile as streamable: codex's adapter inserts --json after exec.
var codexStreamArgs = []string{"--json"}

// agyStreamArgs makes agy print NDJSON events (see run/stream/agy) instead of one summary
// object. Replaces "--output-format json".
var agyStreamArgs = []string{"--output-format", "stream-json"}

// Lookup returns a copy of the built-in profile registered under key and true, or a zero value
// and false if key is unknown. The copy's slices are private to the caller, so they may be
// appended to without affecting the registry.
func Lookup(key string) (Profile, bool) {
	p, ok := profiles[key]
	if !ok {
		return Profile{}, false
	}
	return p.clone(), true
}

// List returns a copy of every built-in profile keyed by ref.
func List() map[string]Profile {
	out := make(map[string]Profile, len(profiles))
	for k, p := range profiles {
		out[k] = p.clone()
	}
	return out
}

func (p Profile) clone() Profile {
	p.Args = slices.Clone(p.Args)
	p.StreamArgs = slices.Clone(p.StreamArgs)
	p.CredentialEnv = slices.Clone(p.CredentialEnv)
	p.LoginCommand = slices.Clone(p.LoginCommand)
	p.SessionArgs = slices.Clone(p.SessionArgs)
	p.StateDirs = slices.Clone(p.StateDirs)
	p.CredentialFiles = slices.Clone(p.CredentialFiles)
	p.StateEnv = maps.Clone(p.StateEnv)
	return p
}

// maxCredentialBytes bounds one login file read by ReadCredentials.
const maxCredentialBytes = 1 << 20

// ReadCredentials reads the login files p lists (CredentialFiles) from dir, the way they sit
// under a CLI's HOME. Each must be a regular file that is not a symbolic link and at most 1 MiB;
// a missing one is an error that names the path, never any content. At least one file must exist
// for the result to be useful, so an empty p.CredentialFiles is an error too.
func (p Profile) ReadCredentials(dir string) (map[string][]byte, error) {
	if len(p.CredentialFiles) == 0 {
		return nil, errors.New("profile: the profile has no login files")
	}
	out := make(map[string][]byte, len(p.CredentialFiles))
	for _, rel := range p.CredentialFiles {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("profile: login file %s is missing", path)
		case err != nil:
			return nil, fmt.Errorf("profile: login file %s: %w", path, err)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("profile: login file %s is not a regular file", path)
		case info.Size() > maxCredentialBytes:
			return nil, fmt.Errorf("profile: login file %s is larger than %d bytes", path, maxCredentialBytes)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("profile: read login file %s: %w", path, err)
		}
		out[rel] = b
	}
	return out, nil
}
