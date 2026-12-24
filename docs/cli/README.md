# Headless agent CLIs on Linux

Use these guides to run the vendor CLIs directly from a shell or CI runner. If
you run them through aicli, check the [profile and version notes](#running-with-aicli)
before copying flags into a deployment.

| CLI | Direct headless command | Model selection | Machine-readable output |
| --- | --- | --- | --- |
| [Antigravity](antigravity.md) | `agy -p "Summarize README.md"` | `--model` (list with `agy models`), `--effort` | `--output-format json` or `stream-json` |
| [Codex](codex.md) | `codex exec --sandbox read-only "Summarize README.md"` | `--model` (`-m`), `-c model_reasoning_effort=…` | `--json` (JSON Lines) |
| [Claude Code](claude.md) | `claude -p --permission-mode plan "Summarize README.md"` | `--model`, `--effort` | `--output-format json` or `stream-json` |

## Running with aicli

The [base image](../../docker/base/Dockerfile) pins its CLI versions (`claude`
`2.1.348`, `codex` `0.177.3`, `agy` `1.6.1`). A runtime wrapped by the
[toolchain](../cli-toolchain.md) can override those versions with read-only
mounts. The current vendor release is not necessarily compatible with the
built-in profile: check its arguments, authentication, output schema and resume
behavior on the exact pinned binary before switching versions.

### Two headless contracts

Keep agentic evaluation runs and text-only inference runs separate; a single
invocation contract cannot safely serve both:

| Contract | Intended workload | Required rules |
| --- | --- | --- |
| **Sandboxed agentic / eval** ([`aicli-run`](../aicli-run.md), [conversation](../conversation.md)) | Coding tasks, repository reviews, multi-turn sessions with tools | Run inside a Docker container with narrowly scoped permissions. Keep `stdout` (JSON/JSONL events) separate from `stderr` (diagnostics). Bind `--session-dir` to a single `(profile, account)` pair; never resume a vendor session under a different account. |
| **Strict one-shot text** ([host runtime](../host-runtime.md#one-shot-text-input) or container `*_notools`) | Pure text or schema-guided JSON generation with zero tool or MCP access | Pipe the prompt once on `stdin` and close `stdin` on EOF (`PromptViaStdin: true`). Use a fresh empty workspace and private `HOME` per turn with no `--session-dir` or resume. Never merge `2>&1` into the `stdout` parser. Require an exact CLI version pin plus canary verification in a decoy workspace that tools, hooks and MCP cannot load. |

| Entry point | v0.4 implementation |
| --- | --- |
| [`aicli-run`](../aicli-run.md) | Runs one turn in Docker with a file login, an allowed environment key, or an account lease. |
| [Conversation integration](../conversation.md) | Streams normalized events via `Request.OnEvent` for Antigravity, Codex and Claude Code and manages multi-turn state. |
| [Host runtime](../host-runtime.md) | Runs without container isolation; refuses profiles unless marked `NoTools` (or `AllowTools: true`). Only use `_notools` profiles whose exact binary version has been proven tool-free. |

Without `PromptViaStdin: true`, the standard [profiles](../../profile/profile.go)
write the prompt to `prompt.md` in the run's state directory (`/run/aicli` in a
container, mounted read-only and outside the workspace, so `git status` stays
clean) and instruct the agent to read that file (passing a bare filename as a
positional prompt does **not** load the file). With `PromptViaStdin: true` and
no setup, cleanup or capture, the CLI is started directly and the prompt is
handed over in memory: no shell and no prompt file. Conversations always do this,
so the model sees the user's message and not an instruction to open a file.

### Model and reasoning effort

`run.Request.Model` and `run.Request.Effort` go through the adapter (`WithModel`, `WithEffort`); an
effort the CLI does not list in `Capabilities().Efforts` is refused before anything starts.

| CLI | Model flag | Effort | Levels |
| --- | --- | --- | --- |
| Claude Code | `--model` | `--effort` | low, medium, high |
| Codex | `-m` (after `exec`) | `-c model_reasoning_effort="…"` | low, medium, high |
| Antigravity (`agy`) | `--model` (before `-p`) | `--effort` (before `-p`) | low, medium, high, xhigh, max |

Clients pick from these through the conversation API (`GET /profiles`); they never pass raw flags.

### Credentials, output verification and hygiene

- **Never mount anything from the host user's `HOME` into a sandbox.** Stage
  only the specific login files or environment variables a CLI requires into an
  isolated per-run `HOME`.
- **Coordinate rotatable OAuth logins.** File-based OAuth tokens (such as
  `.codex/auth.json`) rotate on refresh: share one credential record across
  normal and `_notools` profiles of the same CLI rather than running concurrent
  refreshes against copied files.
- **Require terminal completion, not just `exit 0`.** For structured output,
  verify `exit 0` **and** a valid terminal success event (`turn.completed` for
  Codex, `type: "result"` with `is_error: false` for Claude, `status: "SUCCESS"`
  for Antigravity). Treat truncated streams or omitted resume session IDs as
  failures, and classify quota/auth errors from `stderr` or error events rather
  than grepping assistant prose.

## Configure (or block) MCP servers

For a tool-enabled container run with a local stdio MCP server, install the
executable inside the sandbox image (for example `/usr/local/bin/my-mcp-server`)
and configure only trusted definitions inside the sandbox environment. For a
**text-only (`_notools`)** run, every automatic discovery path below must be
disabled or isolated from untrusted workspaces:

| CLI | MCP / project config paths discovered by default | How to block discovery in text-only runs |
| --- | --- | --- |
| Antigravity | `~/.gemini/config/mcp_config.json`, `<workspace>/.agents/mcp_config.json` (`agy mcp` edits the global file). | Run in an empty disposable `HOME` and empty workspace; note that `--disable-slash-commands` and `--sandbox` alone are **not** proven to block all tools or MCP. |
| Codex | `$CODEX_HOME/config.toml` (`~/.codex/config.toml`) or `.codex/config.toml` in a trusted project. | Pass `--ignore-user-config --ignore-rules --strict-config -c mcp_servers={}` with `-C` pointing to an isolated clean directory and a tool-free `model_catalog_json`. |
| Claude Code | Project `.mcp.json`, `.claude/` settings/hooks/skills, `CLAUDE.md`, or `--mcp-config`. | Pass `--tools "" --strict-mcp-config` (plus `--bare` for API-key runs, or isolated setting sources for subscription runs) in an empty workspace and verify with canary probes. |

For Antigravity and Claude Code, a stdio entry in the JSON configuration is:

```json
{
  "mcpServers": {
    "context": {
      "command": "/usr/local/bin/my-mcp-server",
      "args": []
    }
  }
}
```

For Codex, the equivalent TOML entry is:

```toml
[mcp_servers.context]
command = "/usr/local/bin/my-mcp-server"
args = []
```
