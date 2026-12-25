---
name: cli-antigravity
description: Run, stream, resume, customize (skills, rules, hooks, plugins, MCP), and isolate Google Antigravity CLI (agy) on Linux and inside aicli.
provider: antigravity
binary: agy
pinned_version: "1.6.3"
category: provider-skill
tags:
  - agy
  - antigravity
  - headless
  - skills
  - mcp
  - hooks
  - plugins
---

# Antigravity CLI (`agy`) Skill Guide

Use this guide when running `agy` non-interactively on Linux, authoring Antigravity skills/rules/hooks/plugins, configuring MCP servers, or integrating `agy` with `aicli`.

## When to use

- One-shot headless queries (`agy -p`) or multi-turn NDJSON streaming (`stream-json`) on `stdin`/`stdout`.
- Creating or auditing workspace/global skills (`.agents/skills/`, `~/.gemini/config/skills/`), rules (`rules.json`), hooks (`hooks.json`), or plugins (`plugin.json`).
- Verifying `antigravity` / `antigravity_notools` behavior, quota probes, or credential files in `aicli`.

## Quick reference card

| Task | Command / Path |
| --- | --- |
| Install | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` |
| Version | `agy --version` (always exits `0`) |
| Sign in (headless/SSH) | `agy login --no-browser` |
| Auth check | `agy login --status` or `agy models` (exits `1` with `"Please sign in"` when logged out) |
| Quota probe | `agy usage --json` (no inference turn; requires network) |
| One-shot JSON | `agy --mode plan --output-format json --print-timeout 5m -p "…"` |
| Resume session | `agy --conversation "$conversation_id" --mode plan --output-format json -p "…"` |
| Validate plugin | `agy plugin validate --strict` |
| Add MCP server | `agy mcp add` (edits global `~/.gemini/config/mcp_config.json`) |
| State directory | `~/.gemini` |

## Install and authenticate

The `aicli` [base image](../../docker/base/Dockerfile) pins `agy` **`1.6.3`** by SHA-512 digest and sets `AGY_CLI_DISABLE_AUTO_UPDATE=1` so background updates cannot drift the binary:

```bash
curl -fsSL https://antigravity.google/cli/install.sh | bash
agy --version
agy login --no-browser
agy login --status
```

- `agy login --no-browser` prints a sign-in URL for another machine and prompts for the authorization code.
- `agy models` requires a valid sign-in (exiting `1` with `"Please sign in"` when logged out, whereas `agy --version` always exits `0`) and is the `AuthCheckCommand` used by `aicli`.
- State lives under `~/.gemini`. Never mount the host user's `HOME` into a container.

## Complete CLI syntax reference

General form:

```bash
agy [global/print flags] -p "<prompt>"
agy <subcommand> [subcommand flags]
```

> **Flag ordering rule (`flag` stdlib parser):** `-p` (`--print` / `--prompt`) consumes the **very next token** as its prompt value. Always put boolean and value flags **before** `-p`, or pass `-p ""` when reading NDJSON from `stdin`.

### Subcommands (verified against `agy 1.6.3 --help`)

| Subcommand | Purpose |
| --- | --- |
| `agy login [--no-browser] [--status]` | Authenticate with Google account, print SSH sign-in URL (`--no-browser`), or check auth (`--status`, exits `0` signed in / `1` otherwise). |
| `agy logout` | Sign out and clear saved credentials. |
| `agy models` | List available model slugs for the signed-in account. Exits `1` with `"Please sign in"` when logged out (`AuthCheckCommand` in `aicli`). |
| `agy usage [--json \| --output-format text\|json\|stream-json]` | Read quota utilization by model group without spending an inference turn. Requires network. |
| `agy mcp add [-t stdio\|http] [-e KEY=val] [-H "K: V"] <name> <cmdOrUrl> [args...]` | Register an MCP server (flags **must** precede `<name>`; use `--` before commands starting with `-`). Also `remove`, `list`, `enable`, `disable`. |
| `agy plugin <list\|import\|install\|uninstall\|enable\|disable\|validate>` | Manage plugins (`import` accepts `gemini` or `claude`; `validate [target] [--strict] [--json]`). Alias: `plugins`. |
| `agy agent` / `agy agents` | List available agents. |
| `agy agentview` | Open CLI on Agent View (conversations waiting on you). |
| `agy conversations` | Manage saved conversations (`list`, `clean`, `compact`). |
| `agy server` | Manage shared local CLI server (`start`, `status`, `stop`, `restart`, `run`). |
| `agy remote-control` | Manage web/mobile Remote Control (`start`, `status`, `stop`). |
| `agy acp [--stdio] [--sandbox] [--process-per-session] [--include-default-customizations]` | Start an Agent Client Protocol (ACP) stdio server. Also accepts `--gemini-dir` (default `.gemini`), `--app-data-dir` (default `antigravity-cli`), `--login`, `--disable-telemetry`. |
| `agy changelog`, `install`, `mic-serve`, `update`, `help` | Release notes, shell path setup, microphone relay, self-update, help. |

### Startup & headless flags (verified against `agy 1.6.3 --help`)

| Flag | Values / Default | Purpose |
| --- | --- | --- |
| `-p`, `--print`, `--prompt` | `<prompt>` (required next token) | Run one non-interactive turn and exit. Use `-p ""` with `--input-format stream-json`. |
| `-i`, `--prompt-interactive` | `<prompt>` | Run an initial prompt interactively and continue the session. |
| `-c`, `--continue` | boolean | Continue the most recent conversation. |
| `-r`, `--resume`, `--conversation` | `<conversation_id>` | Resume an existing conversation under the **same** `.gemini` account state. |
| `--model` | `<slug>` from `agy models` | Select model (place **before** `-p`). |
| `--effort` | `none`, `low`, `medium`, `high`, `xhigh`, `max` | Set reasoning effort (`aicli` `Adapter.Efforts()` currently exposes `low..max`; model-dependent). |
| `--mode` | `accept-edits`, `auto`, `plan` | Set editing approval mode. |
| `--agent` | `<name>` | Agent for the current CLI session. |
| `--add-dir` | `<dir>` (repeatable) | Add a directory to the workspace. |
| `--project` / `--new-project` | `<id\|name>` / boolean | Select or create a project for the session. |
| `--input-format` | `text` (default), `stream-json` | `stream-json` reads one NDJSON message per line from `stdin` (requires `--output-format stream-json`). |
| `--output-format` | `text` (default), `json`, `stream-json` | Select `stdout` contract. |
| `--json-schema` | `<path>` or inline JSON schema | Request schema-shaped `structured_output` (for `stream-json`, applies to final result). |
| `--print-timeout` | Go duration (default `0s` = unlimited) | Optional timeout for print mode; always add an outer timeout too. |
| `--sandbox` | boolean (default `false`) | Restrict terminal commands only (not full tool/MCP isolation). |
| `--disable-slash-commands` | boolean (default `false`) | Disable slash command and skill expansion in print mode. |
| `--dangerously-skip-permissions` | boolean | Auto-approve all tool permission requests (isolated containers only). |
| `--settings` | inline JSON or file path | Session-only `settings.json` overrides (never saved). |
| `--server` / `--no-server` | boolean | Attach to running shared server, or run embedded server. |
| `--hub` / `--hub-port` | boolean / int (`0` → `4400`) | Serve Web UI on a local port instead of TUI. |
| `--remote-agent` / `--remote-control` | boolean | Run using remote agents / create remote control connection on startup. |
| `--log-file` | `<path>` | Override CLI log file path. |

### Environment variables & interactive commands

- `AGY_CLI_DISABLE_AUTO_UPDATE=1` — disable background binary auto-updates (set by `aicli`).
- Interactive slash commands: `/antigravity-guide`, `/agy-customizations`, `/agents`, `/migrate-workflows`, `/remote-control`.

### Exact `aicli` profile argv ([`agyprofile.go`](../../cli/agy/agyprofile/agyprofile.go))

| Profile | `Args` / `SessionArgs` |
| --- | --- |
| `antigravity` | `--dangerously-skip-permissions -p <prompt_file_instruction> --output-format json` |
| `antigravity` (`stdin` mode) | `--dangerously-skip-permissions --disable-slash-commands --input-format stream-json --output-format stream-json -p ""` |
| `antigravity_notools` | `--disable-slash-commands --output-format json -p <prompt_file_instruction>` |
| `antigravity_notools` (`SessionArgs`) | `--sandbox --disable-slash-commands --input-format stream-json --output-format stream-json -p ""` |

## Provider research sheet summary (A–G, per [new-provider.md](new-provider.md))

| Area | Verified facts | Open / unknown |
| --- | --- | --- |
| **A. Program** | Binary `agy`, pinned `1.6.3` (Docker SHA-512 download), self-update disabled via `AGY_CLI_DISABLE_AUTO_UPDATE=1`. | — |
| **B. Login** | `agy login --no-browser`; sign-in host `accounts.google.com` ([login.ts](../../web/src/client/login.ts)); auth check `agy models`; credential file `.gemini/antigravity-cli/antigravity-oauth-token` (alias `antigravity-oauth-token-unified` since `1.6.1`). After a token refresh `agy` leaves an empty `…-unified-session` marker and from then on reads the `-unified` name alone; `aicli` removes the marker before a run (`CredentialMarkers`). | `LoginCommand` not recorded. |
| **C. Task** | `agy --model` / `--effort` before `-p`; `OutputSchemaFlag` not wired into `agyprofile.go` yet. | What `--effort` changes. `aicli.Client` does not offer it: the model names carry the effort (`-low`, `-high`), so another effort is another model. |
| **D. Stream & tokens** | [`agystream.go`](../../cli/agy/agystream/agystream.go): `init`, `step_update` (`agent_response` / `tool` states `ACTIVE\|DONE\|ERROR`), `result` (`status`, `error`, `num_turns`, `usage`). `tool_info.error` is an object (`type`, `message`). Denied marker: `"user denied permission"` (shell only). Tokens: `input_tokens`, `output_tokens`, `thinking_tokens`, `total_tokens`, `cache_read_tokens` (**excluded** from `input_tokens`/`total_tokens`; **cumulative** across resumed turns; `aicli` takes off the turns before). `init` names the `model` (not read by `agystream`). Resuming, also with another model, is recorded on `1.6.3`. `SecretDescriber`: `ya29.…`, `1//…`. | Refusal text of non-shell tools; `SessionKeeper`; cost reporting. |
| **E. Account** | **Plan:** not found in `agy login --status` or `agy usage --json`. **Models:** `agy models` (live on `1.6.3`). **Quota:** `agy usage --json` → `status: "SUCCESS"`, `command.name: "usage"`, `command.data.groups[].buckets[]` (`window`: `5h`/`weekly`, `remaining_fraction`: `0..1`, `reset_time`: RFC3339). Scope is `unknown` (groups name models in prose only). Quota classifier regex matches `quota exceeded/reached`, `rate limit`, `resource_exhausted`, `too many requests`, `429` (`Resets in …`). **Used-up limit** (recorded on `1.6.3`): exit code `3`, `Third-party quota reached. Please switch to Gemini models … Resets in 23h53m46s.` in the result's `error` and on stderr, where `AGY_ERROR:` adds `RESOURCE_EXHAUSTED`, `429`. It covers a group: `claude-*` with `gpt-*`, which `agy usage` calls "Claude and GPT models" (`QuotaScope`, `ModelPolicy` in [`agy.go`](../../cli/agy/agy.go)). A Gemini model got `Individual quota reached. … Resets in 22h11m47s.` (recorded on `1.6.3`) at the reset time of the weekly "Gemini Models" limit, which `agy usage` still showed as 99.4% used. That group has Neon, Carbon, Helium, Hydrogen and both Orchestrators (`agy usage` on `1.6.3`), so `aicli` rests every `gemini-*` model of the login. | Whether `gpt-*` models are refused with the Claude ones: `agy usage` names the group after both, but lists only Opus and Sonnet in it; `MaxConcurrent`. |
| **F. No tools** | `antigravity_notools` stays `NoTools: false` (canary run used tools). | Needs pinned-binary proof blocking file tools & MCP. |
| **G. Recordings** | `cli/agy/agystream/testdata/`: `agy-1.6.3-{basic,failed,notfound,quota,resume,tools}.jsonl`, `agy-1.6.3-{notfound,quota}.stderr`; from `1.6.1`, not recorded again: `agy-1.6.1-{auth,denied,success}.jsonl`, `agy-1.6.1-{auth-summary,summary}.json`. | Stream cut by timeout; non-shell denial. |

## Headless execution

```bash
agy --mode plan --output-format json --print-timeout 5m \
  -p "Read README.md and propose a documentation outline"
```

- **Flag ordering trap (`-p`):** `agy` uses Go's standard `flag` parser, where `-p` (`--print` / `--prompt`) consumes the **immediately following token** as the prompt value. Put all other flags before `-p` (or after its value); writing `agy -p --mode plan "…"` makes `"--mode"` the literal prompt.
- Select a model slug from `agy models` with `--model` and reasoning effort (`low`, `medium`, `high`, `xhigh`, `max`, model-dependent) with `--effort`.
- `--print-timeout` defaults to `0s` (no CLI deadline); always enforce an outer runtime timeout in automation.
- `--mode plan`, `--mode auto`, and `--mode accept-edits` control editing approvals; denied tool calls in current upstream versions can still exit `0`, so verify required side effects explicitly. Reserve `--dangerously-skip-permissions` for isolated Docker sandboxes. **`--sandbox` only restricts terminal commands; it is neither container isolation nor full tool disablement.**

### Output formats and schemas

| Output flag | `stdout` contract |
| --- | --- |
| `--output-format text` (default) | Plain response text. |
| `--output-format json` | Single JSON envelope with `conversation_id`, `status`, `response`, and `usage`. |
| `--output-format stream-json` | NDJSON lines: `init`, `step_update`, and terminal `result`. |

Keep `stderr` separate from `stdout`. Require **both** `exit 0` and `status: "SUCCESS"` in the terminal `result` / JSON envelope before consuming the output. Pass `--json-schema ./schema.json` to request schema-shaped output (`structured_output` in the envelope), and still validate the JSON in your own caller.

### Stdin framing, resume, and session-ID verification

To send multiline or large prompts over `stdin` without `argv` limits, pass `--input-format stream-json --output-format stream-json -p ""` (the empty string after `-p` prevents `-p` from consuming a neighboring flag; the prompt is read as NDJSON from `stdin` until EOF):

```bash
jq -n -c --rawfile prompt prompt.md '{event:"user",message:{content:$prompt}}' \
  | agy --mode plan --input-format stream-json --output-format stream-json -p ""
```

To resume in a new process, pass `--conversation "$conversation_id"` with the **same account's** `.gemini` state directory and workspace:

```bash
agy --conversation "$conversation_id" --mode plan --output-format json \
  -p "Expand the outline into a migration plan"
```

**Mandatory ID check on resume:** on `agy 1.6.3` an unknown `--conversation` ID exits `1` with `status: "ERROR"` and `error: conversation "…" not found` ([fixture](../../cli/agy/agystream/testdata/agy-1.6.3-notfound.jsonl)). The `conversation_id` beside that error is **the ID that was asked for**, so it does not prove that the conversation exists. `agy 1.4.8` silently started a brand-new conversation and exited `0`. Any automation resuming `agy` must check that the returned `conversation_id` is **present and equal** to the requested `$conversation_id` — treating both a different ID and an omitted ID as a failed resume — and must never switch accounts across turns of one session.

## Skills & customization ecosystem

Antigravity organizes customizations into **Skills**, **Rules**, **Hooks**, **Plugins**, and **MCP servers**. Active user skills and inline rules share a customization token budget (~20,000 tokens).

### 1. Skills (`SKILL.md`)

- **Discovery paths:**
  - **Workspace:** `.agents/skills/<skill-name>/SKILL.md` (optional `.agents/skills.json` manifest to map deeper paths).
  - **Global user:** `~/.gemini/config/skills/<skill-name>/SKILL.md` (some community docs also reference `~/.gemini/antigravity-cli/skills/`).
  - **Plugin-bundled:** inside installed plugins.
- **Directory layout:**
  ```text
  <skill-name>/
  ├── SKILL.md          # Required: YAML frontmatter + instructions
  ├── scripts/          # Optional: helper scripts
  ├── references/       # Optional: detailed docs loaded on demand
  └── examples/         # Optional: sample inputs/outputs
  ```
- **Progressive disclosure:** Only the YAML frontmatter (`name` and concise `description`, kept under 1,024 characters) is indexed at startup. The full `SKILL.md` body and supplementary files are loaded only when a prompt matches.

### 2. Rules (`rules.json` & `.agents/rules/`)

- **Locations:** Workspace `.agents/rules/` or global `~/.gemini/config/rules.json`.
- **Scoping:** Rules can apply globally or be scoped to file globs via `include_only` blocks.
- **Budgets:** Individual rule files have a **24 KB** cap; inline/always-on rules share a **20,000-token** aggregate limit (oversized files collapse to on-demand pointers).

### 3. Hooks (`hooks.json`)

- **Locations:** Workspace `.agents/hooks.json` (requires workspace trust), global `~/.gemini/config/hooks.json`, or inside plugins.
- **Lifecycle events:** Aligned with the Agent Plugins 1.1.0 schema — including `SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, and `Stop`.

### 4. Plugins (`plugin.json`)

A plugin (`plugin.json` manifest) bundles **skills**, **MCP servers** (namespaced as `<plugin-name>_<server-name>`), **custom agents/subagents**, **rules**, and **lifecycle hooks** into a versioned unit. Validate locally before distribution with:

```bash
agy plugin validate --strict
```

### 5. MCP servers (`mcp_config.json`)

- **Locations:** Global `~/.gemini/config/mcp_config.json` (edited by `agy mcp add`) and workspace `<workspace>/.agents/mcp_config.json`.
- **Useful interactive commands:** `/antigravity-guide`, `/agy-customizations`, `/agents`, `/remote-control` (or `agy --remote-control`).

## Security, isolation & lockdown

- Never mount the host user's `HOME` into a container.
- `--sandbox` restricts terminal commands only — it does **not** disable file tools, hooks, or MCP config discovery.
- For untrusted or text-only workloads, run in an empty disposable `HOME` and empty workspace, and verify with canary probes on the exact pinned binary.

## Running with `aicli`

- [`antigravity`](../../cli/agy/agyprofile/agyprofile.go) uses `.gemini` for state, supports `Request.OnEvent` via [`cli/agy/agystream`](../../cli/agy/agystream/) (fixtures recorded on `1.6.1` and `1.6.3`; re-verify on every `agy` bump), and reports `Result.SessionMismatch` for a resumed run whose conversation is gone, or whose stream names a different `conversation_id` (that run is stopped).
- **Why `antigravity_notools` is not a proven strict `OneShot` boundary:** [`antigravity_notools`](../host-runtime.md#one-shot-text-input) passes `--disable-slash-commands` (and `--sandbox` in warm `SessionArgs`) and accepts one NDJSON user turn on `stdin` when `PromptViaStdin: true`. However, disabling slash commands and sandboxing terminal commands do **not** prove that file tools or MCP configs (`~/.gemini/config/mcp_config.json`, `<workspace>/.agents/mcp_config.json`) are unreachable. Until canary tests on the pinned `agy` binary prove zero tool/MCP exposure, [aicli v0.4.0](../openspecs/aicli-v0.4/proposal.md) marks `antigravity_notools` `NoTools: false` by default for unconfined one-shot calls.
- **Models and quota:** on `1.6.3` `aicli` reads `agy models` and `agy usage --json` (recorded in [`agymodels`](../../cli/agy/agymodels/)). Neither spends an inference turn, and both fail without a network. When a run says "Third-party quota reached", `aicli` rests every `claude-*` and `gpt-*` model on the login, and the Gemini models go on. When a Gemini model gets "Individual quota reached", it is the other way round.
- **Credential files:** both profiles list `.gemini/antigravity-cli/antigravity-oauth-token` in `CredentialFiles`. A login of `agy 1.6.1` (recorded 2026-12-23) writes `antigravity-oauth-token-unified` instead: `aicli` reads that name when it exists and passes it on under the listed name, from which `agy` still signs in. On hosts using the OS keyring there is no plain file to copy. In Docker, sign in inside an isolated per-account directory, or capture it via package `capture`.

## Verification checklist & gotchas

- [ ] Put all flags before `-p`, or pass `-p ""` when reading NDJSON from `stdin`.
- [ ] Enforce an external timeout (`--print-timeout` defaults to `0s`).
- [ ] Require `exit 0` **and** `status: "SUCCESS"`.
- [ ] On resume, verify returned `conversation_id` is present and equals the requested ID.
- [ ] On any `agy` version bump, re-record `agystream` fixtures, re-verify `agy models` / `agy usage --json`, and check credential filename changes.

## Upstream references

- [Installation](https://antigravity.google/docs/getting-started#antigravity-cli)
- [Headless usage](https://antigravity.google/docs/cli/headless/)
- [CLI reference](https://antigravity.google/docs/cli/reference/)
- [MCP configuration](https://antigravity.google/docs/mcp?tab=cli)
