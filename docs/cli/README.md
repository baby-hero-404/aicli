---
name: aicli-cli-suite
description: Cross-provider skill suite index for running, configuring, extending, and isolating headless agent CLIs (Antigravity, Claude Code, Codex) on Linux and inside aicli.
category: suite-index
providers:
  - antigravity
  - claude
  - codex
---

# Headless Agent CLI Skill Suite

This directory is formatted as a **skill suite** covering the three built-in agent CLIs supported by `aicli`: **Antigravity (`agy`)**, **Claude Code (`claude`)**, and **OpenAI Codex (`codex`)**. Each guide uses YAML frontmatter (`name`, `description`, `provider`, `pinned_version`) and a consistent runbook structure so humans and agents can load only the file they need.

## Skill catalog

| Skill | File | Provider / Scope | Use when… |
| --- | --- | --- | --- |
| `cli-antigravity` | [antigravity.md](antigravity.md) | `agy` (`1.6.3` pinned) | Running `agy -p`, streaming NDJSON, configuring `.agents/skills` / `rules.json` / `hooks.json` / plugins / MCP, or debugging `antigravity` / `antigravity_notools`. |
| `cli-claude` | [claude.md](claude.md) | `claude` (`2.1.357` pinned) | Running `claude -p`, permissions vs lockdown, configuring `.claude/skills` / `CLAUDE.md` / rules / plugins / hooks / MCP, or debugging `claude_code` / `claude_code_notools`. |
| `cli-codex` | [codex.md](codex.md) | `codex` (`0.180.0` pinned) | Running `codex exec`, JSONL output & resume, configuring `.agents/skills` / `AGENTS.md` / `config.toml` / MCP, or debugging `openai_codex` / `openai_codex_notools`. |
| `cli-adapters` | [adapters.md](adapters.md) | `aicli` internal | Writing or updating a `cli.Adapter`, adding recorded evidence/fixtures, or checking what a new CLI must prove. |
| `cli-new-provider` | [new-provider.md](new-provider.md) | `aicli` internal | Research sheet (A–G) and checklist for onboarding a new agent CLI provider. |

## Headless CLI comparison

| Capability | [Antigravity](antigravity.md) (`agy`) | [Claude Code](claude.md) (`claude`) | [Codex](codex.md) (`codex`) |
| --- | --- | --- | --- |
| Direct headless command | `agy -p "Summarize README.md"` | `claude -p --permission-mode plan "Summarize README.md"` | `codex exec --sandbox read-only "Summarize README.md"` |
| Model flag | `--model` (before `-p`; list with `agy models`) | `--model` (alias or full ID) | `-m` / `--model` (after `exec`) |
| Effort flag & levels | `--effort` (before `-p`): `low`, `medium`, `high`, `xhigh`, `max` | `--effort`: `low`, `medium`, `high`, `xhigh`, `max` | `--effort` (since `0.180.0`) or `-c model_reasoning_effort="…"`, after `exec`: levels depend on the model (`low` to `max` are recorded) |
| Machine-readable output | `--output-format json` or `stream-json` | `--output-format json` or `stream-json` (needs `--verbose`) | `--json` (JSON Lines) |
| Schema flag | `--json-schema ./schema.json` | `--json-schema '<json>'` | `--output-schema ./schema.json` |
| Resume flag | `--conversation "$id"` | `--resume "$id"` | `exec resume "$id"` |
| Auth status check | `agy login --status` / `agy models` | `claude auth status` (check JSON `loggedIn`, not the exit code alone) | `codex login status` |
| Login file in `aicli` | `.gemini/antigravity-cli/antigravity-oauth-token` (or `antigravity-oauth-token-unified` since `1.6.1`) | `.claude/.credentials.json` | `.codex/auth.json` (rotatable OAuth) |
| Terminal success signal | `exit 0` + `status: "SUCCESS"` | `exit 0` + `type: "result"` with `is_error: false` | `exit 0` + `turn.completed` |

## Skills & customization ecosystem comparison

All three providers have converged on the open **Agent Skills** pattern (`SKILL.md` with YAML frontmatter and progressive disclosure), while keeping provider-specific paths for rules, hooks, plugins, and MCP.

| Feature | Antigravity (`agy`) | Claude Code (`claude`) | Codex (`codex`) |
| --- | --- | --- | --- |
| **Workspace skills** | `.agents/skills/<name>/SKILL.md` (optional `.agents/skills.json`) | `.claude/skills/<name>/SKILL.md` | `.agents/skills/<name>/SKILL.md` (walks `$CWD` up to `$REPO_ROOT`) |
| **Global user skills** | `~/.gemini/config/skills/<name>/SKILL.md` | `~/.claude/skills/<name>/SKILL.md` | `~/.agents/skills/` or `~/.codex/skills/` |
| **Progressive disclosure** | Frontmatter metadata loaded at startup; body read on match | Name + description loaded initially; body + references read on match | Name + description loaded initially; body + `scripts/`/`references/` read on match |
| **Project instructions** | `.agents/rules/`, `rules.json` (glob-scoped via `include_only`) | `CLAUDE.md` (root + lazy subdirectories), `.claude/rules/` | `AGENTS.md` (root + nested), `~/.codex/AGENTS.md` |
| **Hooks** | `hooks.json` (`.agents/hooks.json`, `~/.gemini/config/hooks.json`, plugin hooks) | Lifecycle hooks (shell commands or JS mods) in settings/plugins | Not a primary skill manifest; enforce checks via `AGENTS.md`/scripts/CI |
| **Plugins / bundles** | `plugin.json` bundling skills, MCP, agents, rules, hooks (`agy plugin validate --strict`) | `.claude-plugin/plugin.json` bundling skills, agents, hooks, MCP (`/plugin`) | `codex plugin` (add, list, remove, marketplaces); `aicli` switches plugins off |
| **MCP config paths** | `~/.gemini/config/mcp_config.json`, `<workspace>/.agents/mcp_config.json` (`agy mcp`) | `.mcp.json`, `.claude/` settings, `--mcp-config` | `$CODEX_HOME/config.toml` (`~/.codex/config.toml`), `.codex/config.toml` |

> **Cross-provider tip:** A portable skill directory structured as `<name>/SKILL.md` (with `name` and `description` YAML frontmatter plus optional `scripts/`, `references/`, `assets/`) works across Antigravity and Codex directly under `.agents/skills/`, and can be reused by Claude Code under `.claude/skills/`. Keep provider-specific frontmatter (such as Claude's `allowed-tools` or `disable-model-invocation`) documented or optional so shared skills stay portable.

## Running with aicli

The [base image](../../docker/base/Dockerfile) pins its CLI versions (`claude` `2.1.357`, `codex` `0.180.0`, `agy` `1.6.3`). A runtime wrapped by the [toolchain](../cli-toolchain.md) can override those versions with read-only mounts. Do not assume the latest upstream release matches the built-in profile: verify arguments, auth, output schema, and resume behavior on the exact pinned binary before switching versions.

### Two headless contracts

Keep agentic evaluation runs and text-only inference runs separate; a single invocation contract cannot safely serve both:

| Contract | Intended workload | Required rules |
| --- | --- | --- |
| **Sandboxed agentic / eval** ([`aicli-run`](../aicli-run.md), [conversation](../conversation.md)) | Coding tasks, repository reviews, multi-turn sessions with tools | Run inside a Docker container with narrowly scoped permissions. Keep `stdout` (JSON/JSONL events) separate from `stderr` (diagnostics). Bind `--session-dir` to a single `(profile, account)` pair; never resume a vendor session under a different account. |
| **Strict one-shot text** ([host runtime](../host-runtime.md#one-shot-text-input) or container `*_notools`) | Pure text or schema-guided JSON generation with zero tool or MCP access | Pipe the prompt once on `stdin` and close `stdin` on EOF (`PromptViaStdin: true`). Use a fresh empty workspace and private `HOME` per turn with no `--session-dir` or resume. Never merge `2>&1` into the `stdout` parser. Require an exact CLI version pin plus canary verification in a decoy workspace that tools, hooks, and MCP cannot load. |

| Entry point | v0.4 implementation |
| --- | --- |
| [`aicli-run`](../aicli-run.md) | Runs one turn in Docker with a file login, an allowed environment key, or an account lease. |
| [Conversation integration](../conversation.md) | Streams normalized events via `Request.OnEvent` for Antigravity, Codex, and Claude Code and manages multi-turn state. |
| [Host runtime](../host-runtime.md) | Runs without container isolation; refuses profiles unless marked `NoTools` (or `AllowTools: true`). Only use `_notools` profiles whose exact binary version has been proven tool-free. |

Without `PromptViaStdin: true`, the standard [profiles](../../profile/profile.go) write the prompt to `prompt.md` in the run's state directory (`/run/aicli` in a container, mounted read-only and outside the workspace, so `git status` stays clean) and instruct the agent to read that file (passing a bare filename as a positional prompt does **not** load the file). With `PromptViaStdin: true` and no setup, cleanup, or capture, the CLI is started directly and the prompt is handed over in memory: no shell and no prompt file. Conversations always do this, so the model sees the user's message and not an instruction to open a file.

### Model and reasoning effort

`run.Request.Model` and `run.Request.Effort` go through the adapter (`WithModel`, `WithEffort`); an effort the CLI does not list in `Capabilities().Efforts` is refused before anything starts, unless it comes from the model list of the CLI (`EffortListed`, set by `aicli.Client`). Clients pick from these through the conversation API (`GET /profiles`); they never pass raw flags.

## Credentials, output verification and hygiene

- **Never mount anything from the host user's `HOME` into a sandbox.** Stage only the specific login files or environment variables a CLI requires into an isolated per-run `HOME`.
- **Coordinate rotatable OAuth logins.** File-based OAuth tokens (such as `.codex/auth.json`) rotate on refresh: share one credential record across normal and `_notools` profiles of the same CLI rather than running concurrent refreshes against copied files.
- **Require terminal completion, not just `exit 0`.** For structured output, verify `exit 0` **and** a valid terminal success event (`turn.completed` for Codex, `type: "result"` with `is_error: false` for Claude, `status: "SUCCESS"` for Antigravity). Treat truncated streams or omitted resume session IDs as failures, and classify quota/auth errors from `stderr` or error events rather than grepping assistant prose.

## Configure (or block) MCP servers

For a tool-enabled container run with a local stdio MCP server, install the executable inside the sandbox image (for example `/usr/local/bin/my-mcp-server`) and configure only trusted definitions inside the sandbox environment. For a **text-only (`_notools`)** run, every automatic discovery path below must be disabled or isolated from untrusted workspaces:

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
