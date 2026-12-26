// Package profile describes how to invoke an AI coding CLI headlessly and how to check its login
// state. It holds the shared type only: each CLI's own profiles live beside its adapter
// (cli/<name>/<name>profile), and cli/profileset is the closed set of them.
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

// Role says what a profile is for.
type Role string

// The roles of a profile.
const (
	// RoleAgent is for jobs with tools in a sandbox, and for conversations.
	RoleAgent Role = "agent"
	// RoleText is for prompts that are answered with text only. Such a profile keeps no session. Whether it
	// really runs no tool is what NoTools says: one without that proof is not used for prompts.
	RoleText Role = "text"
	// RoleImage is for prompts that are answered with pictures. Such a profile keeps no session, and the CLI
	// has no tools but OnlyTools. It answers no text prompt and does no job.
	RoleImage Role = "image"
)

// Profile is a built-in description of how to invoke one AI coding CLI headlessly.
type Profile struct {
	// CLI names the cli.Adapter that owns this profile's vendor-specific behavior ("codex",
	// "claude", "agy"). Everything else here is declarative data.
	CLI string `json:"cli"`
	// DisplayName is what a page calls the CLI, for example "Some CLI". Empty means it has no name but
	// CredentialProvider.
	DisplayName string `json:"display_name,omitempty"`
	// Role is what the profile is for. Every registered profile has one.
	Role             Role     `json:"role"`
	Command          string   `json:"command"`
	Args             []string `json:"args"`
	AuthCheckCommand string   `json:"auth_check_command,omitempty"`
	// AuthCheckDetectsSpentLogin is true when it was shown, against the real CLI, that
	// AuthCheckCommand fails on login files whose refresh token was already redeemed. Only such a
	// check can clear a login a crashed run left behind; most status commands just read the file.
	AuthCheckDetectsSpentLogin bool   `json:"auth_check_detects_spent_login,omitempty"`
	TimeoutMinutes             int    `json:"timeout_minutes"`
	CredentialProvider         string `json:"credential_provider,omitempty"`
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
	// CredentialAliases maps an entry of CredentialFiles to a newer HOME-relative name the CLI
	// writes the same login under. A caller reading a login takes the alias when it exists and
	// still passes it on under the CredentialFiles name, which the CLI also reads.
	CredentialAliases map[string]string `json:"credential_aliases,omitempty"`
	// CredentialMarkers maps an entry of CredentialFiles to a file the CLI leaves in its state to say
	// that the login is now under its alias. It is removed from a session directory before a run that
	// stages the login under the CredentialFiles name, which the CLI would otherwise not read.
	CredentialMarkers map[string]string `json:"credential_markers,omitempty"`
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
	// NoTools is the proof for a RoleText profile: it is true when Args disable every tool of the CLI
	// and grant no permission bypass, so a run can only produce text. Runtimes without isolation run
	// only such profiles unless the operator allows more.
	NoTools bool `json:"no_tools,omitempty"`
	// OnlyTools are the tools a RoleImage profile leaves the CLI, by the names its stream reports. A run
	// that uses another one fails.
	OnlyTools []string `json:"only_tools,omitempty"`
	// ImageDir is the directory, relative to HOME and inside StateDirs, where the CLI of a RoleImage
	// profile saves the pictures it makes.
	ImageDir string `json:"image_dir,omitempty"`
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
	// RemoteLoginCommand replaces LoginCommand where the user's browser is not on the machine the
	// command runs on, such as a sandbox terminal: a login that waits for the browser to call back
	// to a local port cannot finish there. Empty means LoginCommand works there too.
	RemoteLoginCommand []string `json:"remote_login_command,omitempty"`
	// SignInHosts are the hosts of the https pages that the login command sends the user to. The
	// command's output comes from a container, so a page may offer a link only to exactly these hosts.
	SignInHosts []string `json:"sign_in_hosts,omitempty"`
	// PinnedVersion is the exact CLI version (the first x.y.z token of `<command> --version`)
	// a RoleText or RoleImage profile was verified against. A run of such a profile checks the binary's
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

// PromptFileInstruction is embedded (not the bare {prompt_file} path alone)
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
const PromptFileInstruction = "Read and follow the complete task instructions in the file {prompt_file}, then carry them out."

// DefaultTimeoutMinutes is the wall-clock cap on a single CLI step.
//
// This was 30 minutes, which silently overrode the engine's own 3h default
// *downward* and killed healthy long runs — a spec-first implement step on a
// real codebase routinely runs for hours. Five hours makes it a genuine
// backstop. Stall detection is not this knob's job and is deliberately
// untouched: sandbox.DefaultIdleTimeout (15m) kills a step with no
// stdout/stderr activity, so a working agent prints and a hung one does not.
// A CLI step is killed for silence, not for duration.
const DefaultTimeoutMinutes = 300

// Clone returns a copy whose slices and maps are private to the caller.
func (p Profile) Clone() Profile {
	p.Args = slices.Clone(p.Args)
	p.StreamArgs = slices.Clone(p.StreamArgs)
	p.OnlyTools = slices.Clone(p.OnlyTools)
	p.CredentialEnv = slices.Clone(p.CredentialEnv)
	p.LoginCommand = slices.Clone(p.LoginCommand)
	p.RemoteLoginCommand = slices.Clone(p.RemoteLoginCommand)
	p.SignInHosts = slices.Clone(p.SignInHosts)
	p.SessionArgs = slices.Clone(p.SessionArgs)
	p.StateDirs = slices.Clone(p.StateDirs)
	p.CredentialFiles = slices.Clone(p.CredentialFiles)
	p.CredentialAliases = maps.Clone(p.CredentialAliases)
	p.CredentialMarkers = maps.Clone(p.CredentialMarkers)
	p.StateEnv = maps.Clone(p.StateEnv)
	return p
}

// maxCredentialBytes bounds one login file read by ReadCredentials.
const maxCredentialBytes = 1 << 20

// CredentialPath returns where to read the login file rel, an entry of CredentialFiles, under
// dir: its alias when that exists, otherwise rel itself.
func (p Profile) CredentialPath(dir, rel string) string {
	if alias := p.CredentialAliases[rel]; alias != "" {
		path := filepath.Join(dir, filepath.FromSlash(alias))
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}
	return filepath.Join(dir, filepath.FromSlash(rel))
}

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
		path := p.CredentialPath(dir, rel)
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
