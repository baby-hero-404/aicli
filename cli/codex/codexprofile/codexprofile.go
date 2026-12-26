// Package codexprofile holds the built-in profiles of OpenAI's codex CLI. It is plain data with no
// dependency on the adapter, so that sandbox can check a run against it.
package codexprofile

import (
	"slices"

	"github.com/baby-hero-404/aicli/profile"
)

// All returns the profiles by ref. The result is built anew on every call, so a caller may keep
// and change it.
func All() map[string]profile.Profile {
	return map[string]profile.Profile{
		"openai_codex": {
			CLI:         "codex",
			DisplayName: "Codex",
			Role:        profile.RoleAgent,
			Command:     "codex",
			// Plain text output by default; with Request.OnEvent the adapter adds `--json` and
			// decodes the JSONL events (cli/codex). Resume uses `codex exec resume <id>`.
			// Off: the apps connected to a ChatGPT account, which act outside the sandbox, and the plugins
			// that codex downloads by itself.
			Args: []string{"exec", "--dangerously-bypass-approvals-and-sandbox", "--disable", "apps", "--disable", "plugins", profile.PromptFileInstruction},
			// "codex login status" is read-only and prints "Logged in using
			// ChatGPT" on success (verified against the real binary).
			AuthCheckCommand:   "codex login status",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:codex",
			// Verified against the binary: codex keeps its state in ${CODEX_HOME:-$HOME/.codex}.
			StateDirs:  []string{".codex"},
			StreamArgs: streamArgs(),
			// Verified by listing file names on a real host (2026-12-09): the login is auth.json.
			// The rest of ~/.codex is instructions, rules, history and caches, not login.
			CredentialFiles: []string{".codex/auth.json"},
			CredentialEnv:   []string{"CODEX_API_KEY"},
			LoginCommand:    []string{"codex", "login"},
			// Plain `codex login` waits for the browser on a local port of its own machine.
			RemoteLoginCommand: []string{"codex", "login", "--device-auth"},
			SignInHosts:        []string{"auth.openai.com"},
			// Delivered in jobs on codex 0.180.0 (see Evidence in cli/codex).
			OutputSchemaFlag: "--output-schema", OutputSchemaMode: "file",
		},
		"openai_codex_notools": {
			CLI:           "codex",
			DisplayName:   "Codex",
			Role:          profile.RoleText,
			Command:       "codex",
			NoTools:       true,
			PinnedVersion: "0.180.0",
			// Run supplies a private, text-only model catalog. Read-only alone still
			// exposes tools, and built-in model metadata can enable patch or code mode.
			Args:               lockedArgs(),
			AuthCheckCommand:   "codex login status",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:codex",
			StateDirs:          []string{".codex"},
			CredentialFiles:    []string{".codex/auth.json"},
			StreamArgs:         streamArgs(),
			// Unverified until Phase 0 gate 1 records them against the pinned binary.
			CredentialEnv:      []string{"CODEX_API_KEY"},
			LoginCommand:       []string{"codex", "login"},
			RemoteLoginCommand: []string{"codex", "login", "--device-auth"},
			SignInHosts:        []string{"auth.openai.com"},
			OutputSchemaFlag:   "--output-schema", OutputSchemaMode: "file",
		},
		// The no-tools profile with one tool left: the one that makes pictures.
		"openai_codex_image": {
			CLI:           "codex",
			DisplayName:   "Codex",
			Role:          profile.RoleImage,
			Command:       "codex",
			OnlyTools:     []string{imageTool},
			ImageDir:      ".codex/generated_images",
			PinnedVersion: "0.180.0",
			// The tool also takes paths of pictures to start from, which codex reads itself: a prompt from
			// outside can name any picture that the user of the process may read. Pictures that the caller
			// means to send go in with run.OneShotRequest.InputImages.
			Args:               lockedArgs(imageTool),
			AuthCheckCommand:   "codex login status",
			TimeoutMinutes:     profile.DefaultTimeoutMinutes,
			CredentialProvider: "cli:codex",
			StateDirs:          []string{".codex"},
			CredentialFiles:    []string{".codex/auth.json"},
			StreamArgs:         streamArgs(),
			CredentialEnv:      []string{"CODEX_API_KEY"},
			LoginCommand:       []string{"codex", "login"},
			RemoteLoginCommand: []string{"codex", "login", "--device-auth"},
			SignInHosts:        []string{"auth.openai.com"},
		},
	}
}

// imageTool is the feature flag and, in the stream, the name of the tool that makes pictures.
const imageTool = "image_generation"

// lockedArgs starts codex with every tool switched off but those named in keep.
func lockedArgs(keep ...string) []string {
	args := []string{
		"exec", "--sandbox", "read-only", "--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "--strict-config", "--json", "-C", "{state_dir}",
		"-c", `model_catalog_json="catalog.json"`, "-c", `project_root_markers=["catalog.json"]`,
		"-c", `approval_policy="never"`, "-c", `web_search="disabled"`, "-c", "mcp_servers={}",
		"-c", "project_doc_max_bytes=0", "-c", "skills.bundled.enabled=false", "-c", "skills.include_instructions=false",
		"-c", "tools.update_plan.enabled=false", "-c", "tools.experimental_request_user_input.enabled=false",
	}
	for _, feature := range []string{
		"shell_tool", "unified_exec", "exec_permission_approvals", "goals", imageTool, "view_image",
		"multi_agent", "multi_agent_v2", "apps", "plugins", "hooks", "code_mode",
	} {
		if !slices.Contains(keep, feature) {
			args = append(args, "--disable", feature)
		}
	}
	return append(args, "-")
}

// streamArgs marks the profile as streamable: codex's adapter inserts --json after exec.
func streamArgs() []string { return []string{"--json"} }
