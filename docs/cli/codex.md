---
name: cli-codex
description: Run, stream, resume, customize (skills, AGENTS.md, config.toml, MCP), and isolate OpenAI Codex CLI (codex) on Linux and inside aicli.
provider: codex
binary: codex
pinned_version: "0.180.0"
category: provider-skill
tags:
  - codex
  - openai-codex
  - headless
  - skills
  - agents-md
  - mcp
---

# Codex CLI (`codex`) Skill Guide

Use this guide when running `codex exec` non-interactively on Linux, authoring portable Agent Skills (`.agents/skills/`), configuring `AGENTS.md` / `config.toml` / MCP, or integrating Codex with `aicli`.

## When to use

- Non-interactive CI/automation tasks (`codex exec`) with JSONL event streaming and thread resume.
- Authoring or auditing skills (`.agents/skills/<name>/SKILL.md`), persistent instructions (`AGENTS.md`), sandbox/approval policies (`config.toml`), and `[mcp_servers.*]`.
- Debugging `openai_codex` or `openai_codex_notools` inside `aicli`.

## Quick reference card

| Task | Command / Path |
| --- | --- |
| Install | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh` |
| Login (SSH/headless) | `codex login --device-auth` |
| Auth check | `codex login status` |
| Read-only exec | `codex exec --sandbox read-only "Summarize the current changes"` |
| Stdin + JSONL | `codex exec --sandbox read-only --json - < prompt.md > events.jsonl` |
| Last message file | `--output-last-message <path>` (`-o`) |
| Schema flag | `--output-schema ./schema.json` |
| Resume thread | `codex exec --sandbox read-only --json resume "$thread_id" - < next-prompt.md` |
| Config file | `~/.codex/config.toml` (override: `.codex/config.toml`) |
| Login file in `aicli` | `.codex/auth.json` (rotatable OAuth — single active owner) |

## Install and authenticate

```bash
curl -fsSL https://chatgpt.com/codex/install.sh | sh
codex --version
```

For ChatGPT sign-in over SSH, enable device-code authentication in your ChatGPT account/workspace settings and run:

```bash
codex login --device-auth
codex login status
```

ChatGPT sign-in writes rotatable OAuth tokens to `${CODEX_HOME:-~/.codex}/auth.json` (the rest of `~/.codex` holds instructions, rules, session rollouts, and caches, not login). Because an OAuth refresh can invalidate the previous refresh token, do not run concurrent processes against duplicated copies of `auth.json`; keep one active owner per account.

`aicli` uses the ChatGPT login file `.codex/auth.json`. API-key login for Codex is not verified in v0.4.

## Complete CLI syntax reference

General form:

```bash
codex <subcommand> [flags] [prompt|-]
codex exec resume [flags] <thread_id> <prompt|->
```

> **Flag ordering & resume trap (verified against `codex-cli 0.180.0 --help`):** place `exec` flags (`-m`, `--effort`, `-c`, `-s`, `--json`, `-C`, `--output-schema`) **after** `exec`. On `codex exec resume [OPTIONS] [SESSION_ID] [PROMPT]`, **`-s/--sandbox` and `-C/--cd` are NOT accepted** — only resume-compatible flags (`-m`, `--effort`, `--reasoning-summary`, `--verbosity`, `--web-search`, `--approvals-reviewer`, `--output-schema`, `--json`, `-o`, `--ephemeral`, `--ignore-user-config`, `--ignore-rules`, `--strict-config`, `--skip-git-repo-check`, `--enable`/`--disable`, `--dangerously-bypass-approvals-and-sandbox`). Pass `-` as the prompt token to read from `stdin`.

### Subcommands (verified against `codex-cli 0.180.0 --help`)

| Subcommand | Purpose |
| --- | --- |
| `codex exec [flags] <prompt\|->` | Non-interactive execution for scripts, CI, and automation (subcommands: `resume`, `fork`, `review`, `help`). |
| `codex exec resume [flags] <id> <prompt\|->` | Resume a saved thread non-interactively (`--last` exists; use explicit `<id>` in automation). |
| `codex review` | Review staged, unstaged, uncommitted, or branch/commit diffs. |
| `codex resume [--last \| <id>]` | Reopen an interactive session. |
| `codex fork [--last \| <id>]` | Fork a previous session into a new session. |
| `codex apply` | Apply a generated patch to local files. |
| `codex queue`, `archive`, `unarchive`, `delete` | Manage saved sessions and queued messages. |
| `codex mcp` | Manage MCP server entries. |
| `codex login [--device-auth]` / `codex login status` | Authenticate with ChatGPT/OpenAI (`--device-auth` for SSH/headless) or check status. |
| `codex logout` | Clear cached credentials. |
| `codex app-server` | Local JSON-RPC 2.0 server (stdio / unix socket / `ws://`); used by `aicli` for `model/list` and `account/rateLimits/read`. |
| `codex features` | List, enable, or disable feature flags. |
| `codex plugin <add\|list\|marketplace\|remove>` | Manage plugins and their marketplaces. |
| `codex agents`, `remote-control`, `doctor`, `completion`, `update` | Session browser, daemon remote control, health check, shell completion, self-update. |
| `codex sandbox`, `debug`, `exec-server`, `migrate-rollouts`, `migrate-nfs-db` | Diagnostics, sandbox helper, experimental exec server, and rollout/DB migrations. |

### `codex exec` & global flags (verified against `codex-cli 0.180.0 --help`)

| Flag | Values / Default | Purpose |
| --- | --- | --- |
| `-s`, `--sandbox` | `read-only`, `workspace-write`, `danger-full-access` | Filesystem/command sandbox boundary (`read-only` does **not** disable tools). |
| `-m`, `--model` | `<model-id>` | Select model (after `exec`). |
| `--effort` | `<LEVEL>` (e.g. `high`) | Reasoning effort (in `0.180.0`, not in `0.177.3`). Sends the same request as `-c model_reasoning_effort="…"`, which still works and is what `aicli` passes. Codex does not check the level: a misspelled one is sent as it is. |
| `-c`, `--config` | `<key>=<TOML-value>` (repeatable) | **Deprecated** legacy override (dotted paths; parsed as TOML or string). |
| `-p`, `--profile` | `<name>` | Layer `$CODEX_HOME/<name>.config.toml` on top of base user config. |
| `--web-search` | `disabled`, `cached`, `indexed`, `live` | Built-in web search mode for local exec. |
| `--approvals-reviewer` | `user`, `auto-review`, `auto_review` | Reviewer for `on-request` / granular approvals. |
| `--reasoning-summary` / `--verbosity` | `auto\|concise\|detailed\|none` / `low\|medium\|high` | Control reasoning summary and response detail. |
| `--subagents` / `--no-subagents` | boolean | Enable or disable subagent tools for a new local thread. |
| `--read-memories` / `--no-read-memories` | boolean | Toggle reading saved memories. |
| `--service-tier` | `<tier>` (e.g. `fast`, `flex`) | Request a service tier. |
| `-i`, `--image` | `<file>...` | Attach image(s) to the initial prompt. |
| `-C`, `--cd` | `<path>` | Set working root directory before running. |
| `--worktree` | boolean | Run in a new managed Git worktree. |
| `--add-dir` | `<path>` (repeatable) | Grant write access to additional directories. |
| `--json` | boolean | Stream JSONL events on `stdout`. |
| `-o`, `--output-last-message` | `<file>` | Write only the final assistant message to `<file>`. |
| `--output-schema` | `<path>` | Constrain final output using a JSON Schema file (`OutputSchemaMode: "file"` in `aicli`). |
| `--ephemeral` | boolean | Do not persist session files to disk (do **not** use on turn 1 if resuming later). |
| `--skip-git-repo-check` | boolean | Allow running outside a Git repository. |
| `--ignore-user-config` | boolean | Skip loading `$CODEX_HOME/config.toml` (auth still uses `CODEX_HOME`). |
| `--ignore-rules` | boolean | Skip loading user/project execpolicy `.rules` files. |
| `--strict-config` | boolean | Fail on invalid/unknown `config.toml` fields. |
| `--trust` | boolean | Save trust for this project (persists even with `--ephemeral`). |
| `--enable <feature>` / `--disable <feature>` | feature name (repeatable) | Toggle built-in features/tools for one run. |
| `--dangerously-bypass-approvals-and-sandbox` | boolean | Disable approvals and Codex's internal sandbox (**Docker container only**). |
| `--dangerously-bypass-hook-trust` | boolean | Run enabled hooks without persisted hook trust. |
| `-` | positional prompt token | Read prompt text from `stdin` until EOF. |

### Key `-c` config overrides & `--disable` flags (from [`codexprofile.go`](../../cli/codex/codexprofile/codexprofile.go))

- **Config keys (`-c key=value`):** `model_reasoning_effort="low|medium|high"`, `approval_policy="never"`, `web_search="disabled"`, `mcp_servers={}`, `model_catalog_json="catalog.json"`, `project_root_markers=["catalog.json"]`, `project_doc_max_bytes=0`, `skills.bundled.enabled=false`, `skills.include_instructions=false`, `tools.update_plan.enabled=false`, `tools.experimental_request_user_input.enabled=false`.
- **Feature flags (`--disable <name>`):** `shell_tool`, `unified_exec`, `exec_permission_approvals`, `goals`, `image_generation`, `view_image`, `multi_agent`, `multi_agent_v2`, `apps`, `plugins`, `hooks`, `code_mode`. `0.180.0` still accepts `js_repl`, but lists it as `removed`, and disabling it changes nothing in the request, so `aicli` does not pass it. An unknown name is an error.
- **Environment variables:** `CODEX_HOME` (default `~/.codex`), `CODEX_API_KEY` (unverified in `aicli` v0.4; ignored by `codex login status` on `0.177.3` and `0.180.0`).

### Exact `aicli` profile argv ([`codexprofile.go`](../../cli/codex/codexprofile/codexprofile.go))

| Profile | `Args` |
| --- | --- |
| `openai_codex` | `exec --dangerously-bypass-approvals-and-sandbox --disable apps --disable plugins <prompt_file_instruction>` |
| `openai_codex_notools` | `exec --sandbox read-only --ephemeral --ignore-user-config --ignore-rules --skip-git-repo-check --strict-config --json -C {state_dir} -c model_catalog_json="catalog.json" -c project_root_markers=["catalog.json"] -c approval_policy="never" -c web_search="disabled" -c mcp_servers={} -c project_doc_max_bytes=0 -c skills.bundled.enabled=false -c skills.include_instructions=false -c tools.update_plan.enabled=false -c tools.experimental_request_user_input.enabled=false --disable shell_tool --disable unified_exec --disable exec_permission_approvals --disable goals --disable image_generation --disable view_image --disable multi_agent --disable multi_agent_v2 --disable apps --disable plugins --disable hooks --disable code_mode -` |
| `openai_codex_image` | As `openai_codex_notools`, without `--disable image_generation`. Its private `catalog.json` also declares `image` input. `InputImages` add `--image {state_dir}/input-N.png` (or `.jpg`) right after `exec`: the flag takes every value up to the next flag and splits them at commas. See [Pictures](../host-runtime.md#pictures). |

## Provider research sheet summary (A–G, per [new-provider.md](new-provider.md))

| Area | Verified facts | Open / unknown |
| --- | --- | --- |
| **A. Program** | Binary `codex`, npm `@openai/codex`, pinned `0.180.0`. | — |
| **B. Login** | `codex login` / `codex login --device-auth`; sign-in host `auth.openai.com` ([login.ts](../../web/src/client/login.ts)); auth check `codex login status` (prints `"Logged in using ChatGPT"`; **ignores `CODEX_API_KEY`**; still says so after the server revoked the token); credential file `.codex/auth.json` (rotatable OAuth); `CODEX_HOME=.codex`. Confirmed dead-login message: `"Your access token could not be refreshed. Please log out and sign in again"`. | Token refresh write behavior on expiry (gate 4); `CODEX_API_KEY` end-to-end verification. |
| **C. Task** | `OutputSchemaFlag: "--output-schema"`, `OutputSchemaMode: "file"`. `--disable apps --disable plugins` stops ChatGPT apps (116 cached tools) & auto-downloaded plugins (4 curated plugins). `low` to `max` reach the request on `0.180.0`, on a first and on a resumed run. | How much each effort level changes. |
| **D. Stream & tokens** | [`codexstream.go`](../../cli/codex/codexstream/codexstream.go): `thread.started` (`thread_id`), `turn.started`, `item.started`/`item.completed` (`agent_message`, `command_execution`, `mcp_tool_call`, `file_change`, `web_search`, `tool_call`), `turn.completed` (`usage`), `turn.failed`, `error`. Does **not** distinguish refused vs failed tool calls (`Tool.Denied` never set). Tokens: `input_tokens`, `cached_input_tokens`, `output_tokens` (**cumulative** across the thread; `aicli` diffs against previous total). Since `0.180.0` a `tool_call` item (only the tool's name) encloses each `command_execution`; `aicli` shows the command alone, and the call itself when it encloses nothing. Resuming with another model or effort is recorded on `0.180.0`; a resumed run without an effort goes back to the default of the model. Resuming a thread that is gone exits `1` with nothing on `stdout` (`no rollout found for thread id …` on `stderr`). `SecretDescriber`: signed tokens (`eyJ…`), `rt_…`/`rt.…`, `sk-…`. | `SessionKeeper`; cost reporting. |
| **E. Account** | **Plan:** `codex app-server` `account/read` and `account/rateLimits/read` → `planType` (seen `team` on `0.180.0`). **Models:** `model/list` (live on `0.180.0`; returns 15 built-in models with no error when signed out — `models_cache.json` proves backend answered). **Quota:** `account/rateLimits/read` ([`quota.go`](../../cli/codex/codexmodels/quota.go)) → `rateLimits` / `rateLimitsByLimitId` (`limitId`, `limitName`, `normalModelSlug`, `primary`/`secondary` with `usedPercent`, `windowDurationMins`, `resetsAt` unix seconds). `limitId == "codex"` is login-scoped; `normalModelSlug != ""` is model-scoped. Quota regex matches `rate limit`, `quota exceeded`, `too many requests`, `429` (no reset time). | Exact quota-exhausted message & exit code; multi-page `model/list`; `MaxConcurrent`. |
| **F. No tools** | `openai_codex_notools`: `NoTools: true`, pinned `0.180.0`, `verify-notools` passed 5/5 on `0.180.0` + stand-in backend verified `tools: []` (private `catalog.json` is what strips tools, not `--disable` alone). | Re-verify after every upgrade. |
| **G. Recordings** | `cli/codex/codexstream/testdata/`: `codex-0.177.3-{auth,cut,refused,schema,success}.jsonl`, `codex-0.180.0-schema.jsonl`, `standin-0.180.0-toolcalls.jsonl` + `synthetic-*.jsonl`. | Quota error; token refresh. |

## Headless execution

```bash
# Read-only review inside a Git repository.
codex exec --sandbox read-only "Summarize the current changes"

# Read a long prompt from stdin until EOF and emit JSON Lines on stdout.
codex exec --sandbox read-only --json - < prompt.md > events.jsonl

# Allow workspace edits without interactive approval prompts.
codex exec --sandbox workspace-write -c 'approval_policy="never"' \
  "Update the README examples to match the current CLI"
```

- `openai_codex` passes `--dangerously-bypass-approvals-and-sandbox` because Codex's own sandbox cannot start inside the `aicli` container; it relies on the container itself. **Do not use that flag outside a container.**
- **`--sandbox read-only` restricts filesystem writes; it does not disable tools.** Built-in model catalog metadata in Codex can still expose shell, patch, or code tools unless overridden by a private `model_catalog_json` alongside explicit `--disable` flags (see `openai_codex_notools` below).
- Use `--skip-git-repo-check` only when intentionally running outside a Git repository.
- Select a model with `--model` (`-m`) and reasoning effort with `--effort high`, or `-c 'model_reasoning_effort="high"'` before `0.180.0`. Which levels exist depends on the model (`model/list` names them). `aicli` offers `low` to `max` where the model lists them, and `low`, `medium`, `high` for a fixed profile, which has no list.

### Output formats, schemas, and resume

Keep `stdout` and `stderr` separate (do not merge `2>&1` into a JSONL reader). Without `--json`, `stdout` carries the final message and `stderr` carries progress and diagnostics. With `--json`, read `stdout` line by line:

- `thread.started` reports `thread_id`.
- `item.completed` with `item.type == "agent_message"` carries assistant text; use the final completed `agent_message` of a successful turn rather than concatenating raw logs.
- `turn.completed` (with token `usage`, the running total of the thread, not of the turn) or `turn.failed` / `error` terminates the turn. **Require `turn.completed` alongside `exit 0`**: a stream that stops after `turn.started` is truncated and must be treated as a failure. Classify quota/auth errors from `turn.failed`, `error` events, or `stderr`, never by scanning assistant message text for strings like `"429"`.
- Use `--output-last-message <path>` (`-o`) to write only the final message to a file, and `--output-schema ./schema.json` to request schema-constrained output (still validate the returned JSON in your own caller).

```bash
codex exec resume --last "Expand the summary"
codex exec --sandbox read-only --json resume "$thread_id" - < next-prompt.md
```

In automation, always pass the recorded `$thread_id` rather than `--last`, keep `~/.codex/sessions` bound to the **same account** that created the thread, put `exec` flags (`--sandbox`, `--json`, `-C`, `-m`) in the positions accepted by `exec resume`, verify that the resumed stream emits `thread.started` with the same `$thread_id`, and do **not** pass `--ephemeral` on turn 1 if a later turn must resume it.

## Skills & customization ecosystem

### 1. Skills (`.agents/skills/` & `SKILL.md`)

Codex follows the open **Agent Skills** specification with **progressive disclosure** (only `name` and `description` are read at startup; full body, scripts, and references load on match).

- **Discovery order:**
  1. `$CWD/.agents/skills/` (active directory)
  2. Parent `.agents/skills/` directories up to `$REPO_ROOT` (monorepo support)
  3. `$REPO_ROOT/.agents/skills/` (repository-wide)
  4. User-level `~/.agents/skills/` (or `~/.codex/skills/`)
  5. System-level `/etc/codex/skills/`
- **Directory layout:**
  ```text
  my-skill/
  ├── SKILL.md            # Required: YAML frontmatter (name, description) + instructions
  ├── references/         # Optional: specs and docs loaded on demand
  ├── scripts/            # Optional: deterministic helper scripts
  └── assets/             # Optional: templates or static files
  ```
- **Example frontmatter:**
  ```markdown
  ---
  name: database-migration
  description: Run and verify SQL database migrations safely when modifying schemas.
  ---
  ```

### 2. Project instructions (`AGENTS.md`)

- Persistent workspace context read automatically at session start (build/test commands, architecture, conventions, pitfalls).
- Supports layering: global `~/.codex/AGENTS.md` plus repo-root and nested subdirectory `AGENTS.md` files.
- Keep `AGENTS.md` for always-on project rules; move task-specific runbooks into `.agents/skills/`.

### 3. Configuration (`config.toml`)

- Global `~/.codex/config.toml` (overrideable per project with `.codex/config.toml`).
- Controls default model, reasoning effort, custom providers, sandbox mode (`read-only`, `workspace-write`, `danger-full-access`), approval policy, and MCP servers.

### 4. MCP servers (`[mcp_servers.*]`)

Configured directly inside `config.toml` (local stdio via `command`/`args` or remote URLs). Scope or disable servers explicitly for security and performance.

## Security, isolation & lockdown

- Never mount the host user's `HOME` or share duplicated `auth.json` copies across concurrent processes.
- To block config/rules/MCP discovery in text-only runs, pass:
  `--ignore-user-config --ignore-rules --strict-config -c mcp_servers={}`
  with `-C` pointing to a clean isolated directory and a tool-free `model_catalog_json`.

## Running with `aicli`

- **Version pin:** [`docker/base/Dockerfile`](../../docker/base/Dockerfile) currently pins `@openai/codex@0.180.0`.
- [`openai_codex`](../../cli/codex/codexprofile/codexprofile.go) defaults to `codex exec --dangerously-bypass-approvals-and-sandbox --disable apps --disable plugins …` (the container is the sandbox; apps connected to a ChatGPT account act outside it, and plugins are downloaded without being asked for). The adapter supports `Request.OnEvent` and `ResumeSessionID`.
- [`aicli-run`](../aicli-run.md) overrides those arguments after `--` (for example `-- exec --sandbox read-only --json -`), injects `~/.codex/auth.json` into the container, and persists `~/.codex` across turns when `--session-dir` is set (scrubbing `auth.json` out of `--session-dir` before and after each turn).
- **Strict text-only mode ([`openai_codex_notools`](../host-runtime.md#one-shot-text-input)):** requires **`codex-cli 0.180.0`** (checked before the prompt is sent), `PromptViaStdin: true` (`-`), no persistent session state, and a private `catalog.json` supplied by `run.Runner` that strips shell, patch, and experimental tools. Recheck the effective tool list in a decoy workspace before every upgrade.

## Verification checklist & gotchas

- [ ] Keep one active owner per `auth.json` (OAuth tokens rotate on refresh).
- [ ] Never use `--dangerously-bypass-approvals-and-sandbox` outside a container.
- [ ] Require `exit 0` **and** `turn.completed` (do not assume EOF means success).
- [ ] Always resume with explicit `$thread_id` (not `--last`) and verify `thread.started.thread_id` matches.
- [ ] Remember `turn.completed` token `usage` is cumulative for the thread, not a single turn.
- [ ] Recheck `openai_codex_notools` `catalog.json` and tool list before every upgrade.

## Upstream references

- [Installation and releases](https://github.com/openai/codex#quickstart)
- [Non-interactive mode](https://learn.chatgpt.com/docs/non-interactive-mode)
- [CLI reference](https://learn.chatgpt.com/docs/cli/reference)
- [MCP configuration](https://learn.chatgpt.com/docs/extend/mcp#configure-with-configtoml)
