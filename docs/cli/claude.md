---
name: cli-claude
description: Run, stream, resume, customize (skills, CLAUDE.md, rules, plugins, hooks, MCP), and lock down Claude Code CLI (claude) on Linux and inside aicli.
provider: claude
binary: claude
pinned_version: "2.1.357"
category: provider-skill
tags:
  - claude
  - claude-code
  - headless
  - skills
  - plugins
  - hooks
  - mcp
---

# Claude Code CLI (`claude`) Skill Guide

Use this guide when running `claude -p` non-interactively on Linux, authoring Claude Code skills/rules/plugins/hooks, locking down tools/MCP, or integrating Claude Code with `aicli`.

## When to use

- One-shot or streaming headless invocations (`claude -p --output-format json|stream-json`).
- Authoring or auditing skills (`.claude/skills/`), project memory (`CLAUDE.md`), rules (`.claude/rules/`), plugins (`.claude-plugin/plugin.json`), hooks, and `.mcp.json`.
- Separating permission modes from true tool/MCP lockdown for `_notools` or unattended container runs.

## Quick reference card

| Task | Command / Path |
| --- | --- |
| Install | `curl -fsSL https://claude.ai/install.sh \| bash` |
| Auth status | `claude auth status` (read JSON `loggedIn`; exits `1` when signed out) |
| State relocation | `CLAUDE_CONFIG_DIR="$HOME/.claude"` |
| One-shot JSON | `claude -p --permission-mode plan --output-format json < prompt.md > result.json` |
| Streaming NDJSON | `claude -p "…" --output-format stream-json --verbose --include-partial-messages` |
| Resume session | `claude -p --resume "$session_id" --permission-mode plan "…"` |
| Stateless one-shot | Add `--no-session-persistence` |
| Strict tool disable | `--tools "" --strict-mcp-config` (plus `--bare` for API-key runs) |
| Plugins manager | `/plugin` (interactive) |
| Login file in `aicli` | `.claude/.credentials.json` (subscription login) |

## Install and authenticate

Anthropic recommends the native installer for Linux (the `aicli` base image pins `@anthropic-ai/claude-code@2.1.357`):

```bash
curl -fsSL https://claude.ai/install.sh | bash
claude --version
claude auth login
claude auth status
```

- **Read `loggedIn` in the output of `claude auth status`, not the exit code alone:** the command is read-only and prints `"loggedIn": false` when signed out. It also exits `1` then (checked on `2.1.348` and `2.1.357` without a login file); what it exits with for an expired or revoked login is not recorded.
- **State relocation:** setting `CLAUDE_CONFIG_DIR` (for example to `$HOME/.claude`) keeps `.claude.json` and session files inside that directory instead of scattering state across `$HOME`.

## Complete CLI syntax reference

General form:

```bash
claude [flags] [prompt]
claude auth <login|status|logout>
```

> **Flag difference vs `agy`:** `-p` / `--print` in `claude` is a **boolean** flag (it does not require the prompt to be the very next token). `--output-format stream-json` paired with `-p` **requires** `--verbose`.

### Subcommands & interactive commands (verified against `claude 2.1.357 --help`)

| Command | Purpose |
| --- | --- |
| `claude auth login [--claudeai \| --console] [--email <email>] [--sso]` | Sign in with Claude subscription (default) or Anthropic Console API billing. |
| `claude auth status [--json \| --text]` | Read-only auth check (`--json` default). Inspect JSON `"loggedIn": true\|false`; exits `1` when signed out. |
| `claude auth logout` | Clear cached credentials. |
| `claude setup-token` | Set up a long-lived authentication token (requires Claude subscription). |
| `claude mcp` / `claude plugin\|plugins` | Configure MCP servers / manage plugins (`/plugin` interactively). |
| `claude agents`, `attach`, `logs`, `stop\|kill`, `rm`, `respawn` | Manage background sessions started with `--bg`/`--background`. |
| `claude accept-program [path]` | Let Claude Code run a moved or newly installed program such as `git`. |
| `claude doctor`, `import`, `install`, `purge`, `auto-mode`, `gateway`, `ultrareview`, `update\|upgrade` | Health check, import config, native build install, delete project data, auto-mode config, enterprise gateway, cloud multi-agent review, update. |

### Headless, model & session flags

| Flag | Values / Default | Purpose |
| --- | --- | --- |
| `-p`, `--print` | boolean | Run non-interactively and exit (reads `stdin` if no positional prompt). |
| `-c`, `--continue` | boolean | Continue the most recent conversation in the current working directory (avoid when runs overlap). |
| `-r`, `--resume` | `<session_id>` or name | Resume a specific session by ID/name. |
| `--no-session-persistence` | boolean | Disable saving session transcripts to disk (use for stateless one-shot runs). |
| `--model` | alias (`fable`, `opus`, `sonnet`, `haiku`) or full model ID | Select model. |
| `--effort` | `low`, `medium`, `high`, `xhigh`, `max` | Set reasoning effort. `aicli` offers all five where the model list has them, and `low`, `medium`, `high` for a fixed profile (`Adapter.Efforts()`). |
| `--fallback-model` | `<models>` (comma-separated) | Fallback model(s) tried in order when the main model is busy/unavailable (primary retried each turn). |
| `--max-budget-usd` | `<amount>` | Maximum USD budget for API calls (`--print` only). |
| `--fork-session` | boolean | Create a new session ID instead of reusing the original when resuming. |
| `--bg`, `--background` | boolean | Start session in background (`claude attach`, `logs`, `stop`, `rm`, `agents`). |
| `--agents` | `<json-or-file>` | Define custom agents inline (or file path with `--print`). |
| `--exclude-dynamic-system-prompt-sections` | boolean | Move per-machine sections (cwd, env, git status) into first user message for prompt-cache reuse. |
| `--include-hook-events` | boolean | Include hook lifecycle events in `stream-json` output. |
| `--forward-subagent-text` | boolean | Forward subagent text/thinking blocks with `parent_tool_use_id` (`stream-json` + `--print`). |
| `--max-turns` | `<n>` | Cap agentic reasoning/tool-call turns. Accepted by `2.1.357`, but not listed in its `--help`. |
| `--system-prompt` | `<text>` | Replace the default system prompt (there is no `-s`). |
| `--append-system-prompt` | `<text>` | Append instructions to the default system prompt. |
| `--append-system-prompt-file` | `<path>` | Append instructions from a file. Accepted by `2.1.357`; its `--help` names it only under `--bare`. |

### Output, permissions, tools & lockdown flags

| Flag | Values / Default | Purpose |
| --- | --- | --- |
| `--input-format` | `text`, `stream-json` | Select input framing (used with warm sessions). |
| `--output-format` | `text`, `json`, `stream-json` | Select `stdout` shape (`stream-json` requires `--verbose` with `-p`). |
| `--json-schema` | inline JSON schema string | Request schema-shaped `structured_output` (`OutputSchemaMode: "inline"` in `aicli`). |
| `--include-partial-messages` | boolean | Emit incremental partial message updates in stream output. |
| `--verbose` | boolean | Emit detailed step/tool logs (required for `-p --output-format stream-json`). |
| `--permission-mode` | `acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan` | Control approval prompts (not tool visibility/isolation). |
| `--permission-prompts` | `host` (default), `none` | With `--print`: `none` auto-denies anything that would prompt. |
| `--restricted` | boolean | Removes built-in code/command tools (`Bash`, `PowerShell`, etc.) and `WebFetch` unless `--tools` names them; ignores user/project/local settings (add `--strict-mcp-config` to skip MCP). |
| `--tools` | comma list or `""` | Set the exact subset of built-in tools (`""` disables built-in tools). |
| `--allowedTools`, `--allowed-tools` | `ToolName(specifier)` list | Pre-approve matching tools without prompting. |
| `--disallowedTools`, `--disallowed-tools` | `ToolName(specifier)` list | Explicitly block matching tools. |
| `--plugin-dir` / `--plugin-url` | `<path>` / `<url>` (repeatable) | Load a plugin directory or `.zip` for this session only. |
| `--replay-user-messages` | boolean | Re-emit `stdin` user messages on `stdout` as ack (`stream-json` in/out). |
| `--prompt-suggestions` | `[value]` | Emit predicted next prompt after each turn in print/SDK mode. |
| `--safe-mode` | boolean | Start without `CLAUDE.md`, skills, plugins, hooks, MCP servers and custom agents; built-in tools still work. Used by `aicli`'s `claude_code_notools` profile beside `--tools ""`. |
| `--bare` | boolean | Minimal mode: skips hooks, LSP, plugin sync, auto-memory, keychain, `CLAUDE.md` auto-discovery. Sets `CLAUDE_CODE_SIMPLE=1`. Auth is strictly `ANTHROPIC_API_KEY` or `apiKeyHelper` (OAuth/keychain never read); skills still resolve via `/skill-name`. |
| `--setting-sources` | source list | Restrict which settings sources (user/project) are loaded. |
| `--mcp-config` | `<path>` | Load MCP servers from a specific config file instead of default discovery. |
| `--strict-mcp-config` | boolean | Enforce strict MCP config loading (blocks automatic project `.mcp.json` discovery). |
| `--disable-slash-commands` | boolean | Disable slash command expansion (note: on `2.1.348`, leading `/` on `stdin` still needs a leading `\n`). |

### Environment variables & NDJSON stdin format

- `CLAUDE_CONFIG_DIR` — relocate `.claude.json` and session files (e.g. `$HOME/.claude`).
- `DISABLE_AUTOUPDATER=1` — disable background auto-updates (set by `aicli`).
- `ANTHROPIC_API_KEY` — API-key auth (unverified in `aicli` v0.4).
- **Warm `stream-json` stdin line:** `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"..."}]}}`.

### Exact `aicli` profile argv ([`claudeprofile.go`](../../cli/claude/claudeprofile/claudeprofile.go))

| Profile | `Args` / `SessionArgs` |
| --- | --- |
| `claude_code` | `--allowedTools Read,Edit,Write,Bash -p <prompt_file_instruction> --output-format json` |
| `claude_code_notools` | `--tools "" --safe-mode --strict-mcp-config -p <prompt_file_instruction> --output-format json` |
| `claude_code_notools` (`SessionArgs`) | `--print --input-format stream-json --output-format stream-json --verbose --strict-mcp-config --tools ""` |

## Provider research sheet summary (A–G, per [new-provider.md](new-provider.md))

| Area | Verified facts | Open / unknown |
| --- | --- | --- |
| **A. Program** | Binary `claude`, npm `@anthropic-ai/claude-code` (postinstall `install.cjs`), pinned `2.1.357`, self-update disabled via `DISABLE_AUTOUPDATER=1`. | — |
| **B. Login** | `claude auth login`; sign-in hosts `claude.ai`, `claude.com`, `platform.claude.com` ([login.ts](../../web/src/client/login.ts)); auth check `claude auth status` (JSON `"loggedIn": false` and exit `1` when signed out); credential file `.claude/.credentials.json`; `CLAUDE_CONFIG_DIR=.claude`; API key env `ANTHROPIC_API_KEY` (unverified in v0.4). | Token refresh write behavior on expiry (gate 4). |
| **C. Task** | `OutputSchemaFlag: "--json-schema"`, `OutputSchemaMode: "inline"`. Leading `/` prompt over `stdin` needs a leading `\n` on `2.1.348`. `low` to `max` reach the request on `2.1.357`, on a first and on a resumed run. | How much each effort level changes. |
| **D. Stream & tokens** | [`claudestream.go`](../../cli/claude/claudestream/claudestream.go): `system`/`init` (`session_id`, `model`), `system`/`permission_denied` (`message` is a plain string on `2.1.348`), `assistant`/`user` content blocks (`text`, `tool_use`, `tool_result`), `result` (`subtype`, `is_error`, `session_id`, `usage`, `permission_denials`, `structured_output`). Pseudo-tool `StructuredOutput` delivers `--json-schema` answers (skipped as tool event). Tokens: `input_tokens`, `output_tokens`, `cache_creation_input_tokens`, `cache_read_input_tokens` (**cached excluded** from `input_tokens`; `aicli` sums `input + cache_creation + cache_read`). `total_cost_usd` and `modelUsage` are client-side estimates (not read by `claudestream`). Resuming, also with another model or effort, is recorded on `2.1.357`; a resumed run without an effort goes back to the default. Resuming a session that is gone exits `1` with `startup_failure_reason: "resume_target_not_found"`; the `session_id` beside it is the ID that was asked for. `SecretDescriber`: `sk-ant-…`. | `SessionKeeper`. |
| **E. Account** | **Plan:** `claude auth status` → `subscriptionType` (seen `pro` on `2.1.332`; JSON also has `authMethod`, `configDirectory`, `loginExpiresAt`). **Models:** `control_request` `initialize` ([`claudemodels.go`](../../cli/claude/claudemodels/claudemodels.go)) returns `claude_code_version` + `models[]` (`value`, `resolvedModel`, `displayName`, `supportsEffort`, `supportedEffortLevels`), **identical when signed out** → `aicli` uses a static list. **Quota:** no idle CLI command (and undocumented `/api/oauth/usage` is intentionally skipped). Instead, [`claudestream.go`](../../cli/claude/claudestream/claudestream.go) decodes passive `rate_limit_event` lines (`unifiedWindows.five_hour`, `seven_day`) during `stream-json` turns and `account.Pool` persists them into `Account.Quota`; an unknown form of the event is ignored and does not fail the run. Quota regex matches `usage limit reached`, `session limit`, `rate limit` (`Resets 12:10pm (UTC)`). | Exact quota-exhausted message & exit code; `MaxConcurrent`. |
| **F. No tools** | `claude_code_notools`: `NoTools: true`, pinned `2.1.357`, `verify-notools` passed 5/5 on `2.1.357`. | Re-verify after every CLI upgrade. |
| **G. Recordings** | `cli/claude/claudestream/testdata/`: `claude-2.1.348-{auth,cut,denied,schema,success}.jsonl`, `claude-2.1.357-nosession.jsonl` + `synthetic-*.jsonl`. | Quota error; token refresh; live `Resume` recording. |

## Headless execution

```bash
claude -p --permission-mode plan "Explain how this project is organized"

# Read a long prompt from stdin until EOF and emit a JSON result envelope.
claude -p --permission-mode plan --output-format json < prompt.md > result.json
```

`--model` accepts an alias (`fable`, `opus`, `sonnet`, `haiku`) or an exact model ID; `--effort` sets reasoning effort (`low` to `max`) on supported models. `aicli` runs a `claude-fable-*` model only for a call that names it ([why](../models.md#models-that-run-only-when-named)). Use `--append-system-prompt` or `--append-system-prompt-file` to keep system instructions separate from untrusted user input on `stdin`.

### Output formats, schemas, and resume

Keep `stderr` separate from `stdout`.

- `--output-format json` emits one JSON envelope on `stdout`. **Check both exit status and `is_error: false`** before reading `result` (an auth, quota, or turn error can still emit a valid JSON object with `is_error: true`).
- For structured output hints, pass `--json-schema '<json>'` and read `structured_output` when present, then still validate against your schema in the caller.
- `--output-format stream-json` (requires `--verbose` with `-p`) emits NDJSON lines. Require a terminal `type: "result"` event with `is_error: false` rather than assuming the last line before EOF is complete.

```bash
claude -p "Summarize README.md" --permission-mode plan \
  --output-format stream-json --verbose --include-partial-messages

claude -p --resume "$session_id" --permission-mode plan "Expand the summary"
```

Use an explicit `--resume "$session_id"` (never `--continue` when runs may overlap), verify the returned `session_id` matches `$session_id`, keep `CLAUDE_CONFIG_DIR` bound to the same account, and pass `--no-session-persistence` on stateless one-shot runs.

## Skills & customization ecosystem

### 1. Skills (`SKILL.md`)

Claude Code skills are folder-based instruction packs that load on demand using **progressive disclosure** (only `name` and `description` stay in context at startup; the body and references load when triggered).

- **Discovery paths:**
  - **Project:** `.claude/skills/<skill-name>/SKILL.md`.
  - **User:** `~/.claude/skills/<skill-name>/SKILL.md`.
  - **Plugin-bundled:** packaged inside installed plugins.
- **Claude-specific frontmatter fields:**
  ```markdown
  ---
  name: deploy-prod
  description: Deploys the application to production.
  disable-model-invocation: true
  allowed-tools:
    - Bash(npm run build)
    - Read
  ---
  ```
  - `disable-model-invocation: true`: prevents automatic model triggering; the skill becomes **manual-only** via `/<skill-name>` (ideal for destructive or sensitive workflows).
  - `allowed-tools`: grants listed tools without permission prompts for the turn when the skill is invoked (cleared on the next message; does not override stricter global managed policies).

### 2. Project memory (`CLAUDE.md`) and rules

- **`CLAUDE.md` (root):** loaded automatically at session start and kept persistent in context (build commands, layout, architecture, team norms).
- **`CLAUDE.md` (subdirectories):** loaded lazily only when Claude accesses files under that directory.
- **Rules (`.claude/rules/`):** path-scoped or user-level constraints injected when relevant.

### 3. Plugins (`.claude-plugin/plugin.json`)

Plugins bundle **skills**, **subagents**, **hooks**, and **MCP servers** into a single shareable package managed interactively via `/plugin`.

### 4. Hooks and subagents

- **Hooks:** deterministic lifecycle triggers (shell commands or JS modules/"mods"), such as running a linter or formatter after edits.
- **Subagents:** isolated child instances with separate context windows and tool restrictions for parallel or heavy tasks, returning summaries to the parent session.

### 5. MCP servers (`.mcp.json`)

Connect external tools via project `.mcp.json`, user/plugin configs, or `--mcp-config`. In headless runs, project `.mcp.json` is discovered automatically unless blocked with `--strict-mcp-config`.

## Permissions vs true tool/MCP lockdown

**Permission modes control approval prompts, not tool visibility or isolation.**

- For tool-enabled unattended runs inside a container sandbox, combine `--permission-mode dontAsk` with `--tools` (restricting built-in tools) and narrowly scoped `--allowedTools` rules. Avoid `bypassPermissions` as a default:

```bash
claude -p "Run the test suite and summarize failures" \
  --permission-mode dontAsk \
  --tools "Read,Bash" \
  --allowedTools "Read" "Bash(npm test)"
```

- **Project discovery risk:** by default `claude -p` can load project `.mcp.json`, `.claude/` settings, hooks, skills, and `CLAUDE.md` from the working directory without an interactive trust prompt.
- **Text-only (`_notools`) lockdown requirements:** passing `--permission-mode plan` is **not** tool disablement. A strict text-only invocation must run in an empty temp directory, disable all built-in tools (`--tools ""`), block automatic MCP loading (`--strict-mcp-config`), and block project hooks/settings (`--bare` skips hooks and auto-discovered MCP for `ANTHROPIC_API_KEY` runs, though it does not reuse subscription logins; subscription logins must isolate setting sources explicitly). Never accept a model's text reply (*"I don't have tools"*) as proof — verify on the pinned binary with canary files, hooks, and `.mcp.json`.

## Running with `aicli`

- [`claude_code`](../../cli/claude/claudeprofile/claudeprofile.go) runs with `--allowedTools Read,Edit,Write,Bash`, `--output-format json`, `CLAUDE_CONFIG_DIR` under `.claude`, and supports `ResumeSessionID` (`--resume`). `Request.OnEvent` switches to `stream-json` while the default JSON decoder reads the final result.
- [`claude_code_notools`](../host-runtime.md#one-shot-text-input) supports plain text on `stdin` with `PromptViaStdin: true` (omitting the file-prompt argument) and also defines `SessionArgs` for warm `stream-json` processes. Unlike `agy`, a warm `claude` process prints **nothing** (no `system/init` line) until the first turn's bytes arrive on `stdin`. Before running `claude_code_notools` without container isolation, verify on the exact pinned binary in a decoy workspace that project `.claude/` hooks, skills, and `.mcp.json` cannot load.
- **Leading-slash prompt quirk:** a prompt that starts with `/` gets a line break in front when it goes over `stdin` — `claude` `2.1.348` otherwise runs it as its own slash command, even with `--disable-slash-commands`.
- **Credential file:** both profiles read the subscription login file `.claude/.credentials.json`. `aicli` does not support or verify API-key login for Claude in v0.4.

## Verification checklist & gotchas

- [ ] Check `"loggedIn": true` in `claude auth status` JSON output, not the exit code alone.
- [ ] Require `exit 0` **and** `is_error: false` on terminal `result` event.
- [ ] Use `--verbose` whenever pairing `-p` with `--output-format stream-json`.
- [ ] Pass explicit `--resume "$session_id"` (not `--continue`) and verify returned `session_id`.
- [ ] Guard leading `/` prompts when sending over `stdin`.
- [ ] For `_notools`, run canary tests proving `.claude/` hooks, skills, and `.mcp.json` cannot load.

## Upstream references

- [Setup](https://code.claude.com/docs/en/setup)
- [Headless usage](https://code.claude.com/docs/en/headless)
- [CLI reference](https://code.claude.com/docs/en/cli-reference)
- [Permission modes](https://code.claude.com/docs/en/permission-modes)
