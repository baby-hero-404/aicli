# Codex CLI on Linux

Use `codex exec` for a non-interactive run. The examples below call the vendor
CLI directly. See [Running with aicli](#running-with-aicli) for the built-in
profiles, version pins and strict text-only requirements.

## Install and authenticate

```bash
curl -fsSL https://chatgpt.com/codex/install.sh | sh
codex --version
```

For ChatGPT sign-in over SSH, enable device-code authentication in your ChatGPT
account/workspace settings and run:

```bash
codex login --device-auth
codex login status
```

ChatGPT sign-in writes rotatable OAuth tokens to `${CODEX_HOME:-~/.codex}/auth.json`
(the rest of `~/.codex` holds instructions, rules, session rollouts and caches,
not login). Because an OAuth refresh can invalidate the previous refresh token,
do not run concurrent processes against duplicated copies of `auth.json`; keep
one active owner per account.

aicli uses the ChatGPT login file `.codex/auth.json`. API-key login for Codex is not verified
in v0.4.

## Run headless

```bash
# Read-only review inside a Git repository.
codex exec --sandbox read-only "Summarize the current changes"

# Read a long prompt from stdin until EOF and emit JSON Lines on stdout.
codex exec --sandbox read-only --json - < prompt.md > events.jsonl

# Allow workspace edits without interactive approval prompts.
codex exec --sandbox workspace-write -c 'approval_policy="never"' \
  "Update the README examples to match the current CLI"
```

- `--full-auto` [was removed from `codex exec`](https://github.com/openai/codex/pull/36054);
  `--sandbox workspace-write` also failed inside the aicli container on 0.179.0 (Codex's own sandbox
  cannot start there), so the `openai_codex` profile passes `--dangerously-bypass-approvals-and-sandbox`
  and relies on the container. Do not use that flag outside a container.
- **`--sandbox read-only` restricts filesystem writes; it does not disable tools.**
  Built-in model catalog metadata in Codex can still expose shell, patch or code
  tools unless overridden by a private `model_catalog_json` alongside explicit
  `--disable` flags (see `openai_codex_notools` below).
- Use `--skip-git-repo-check` only when intentionally running outside a Git
  repository.
- Select a model with `--model` (`-m`) and reasoning effort with
  `-c 'model_reasoning_effort="high"'` when supported.

## Read output, schemas and resume

Keep `stdout` and `stderr` separate (do not merge `2>&1` into a JSONL reader).
Without `--json`, `stdout` carries the final message and `stderr` carries
progress and diagnostics. With `--json`, read `stdout` line by line:

- `thread.started` reports `thread_id`.
- `item.completed` with `item.type == "agent_message"` carries assistant text;
  use the final completed `agent_message` of a successful turn rather than
  concatenating raw logs.
- `turn.completed` (with token `usage`, the running total of the thread, not of the turn) or `turn.failed` / `error` terminates
  the turn. **Require `turn.completed` alongside `exit 0`**: a stream that stops
  after `turn.started` is truncated and must be treated as a failure. Classify
  quota/auth errors from `turn.failed`, `error` events, or `stderr`, never by
  scanning assistant message text for strings like `"429"`.
- Use `--output-last-message <path>` (`-o`) to write only the final message to a
  file, and `--output-schema ./schema.json` to request schema-constrained output
  (still validate the returned JSON in your own caller).

```bash
codex exec resume --last "Expand the summary"
codex exec --sandbox read-only --json resume "$thread_id" - < next-prompt.md
```

In automation, always pass the recorded `$thread_id` rather than `--last`, keep
`~/.codex/sessions` bound to the **same account** that created the thread, put
`exec` flags (`--sandbox`, `--json`, `-C`, `-m`) in the positions accepted by
`exec resume`, verify that the resumed stream emits `thread.started` with the
same `$thread_id`, and do **not** pass `--ephemeral` on turn 1 if a later turn
must resume it.

## Running with aicli

- **Version mismatch to watch:** [`docker/base/Dockerfile`](../../docker/base/Dockerfile)
  currently pins `@openai/codex@0.177.3`.
  - [`openai_codex`](../../profile/profile.go) defaults to
    `codex exec --dangerously-bypass-approvals-and-sandbox --disable apps --disable plugins …`
    (the container is the sandbox; apps connected to a ChatGPT account act outside it, and plugins are downloaded
    without being asked for).
    `--full-auto` was removed from Codex (rejected by `0.179.0`). The adapter supports `Request.OnEvent` and `ResumeSessionID`.
  - [`aicli-run`](../aicli-run.md) overrides those arguments after `--` (for
    example `-- exec --sandbox read-only --json -`), injects `~/.codex/auth.json`
    into the container, and persists `~/.codex` across turns when `--session-dir`
    is set (scrubbing `auth.json` out of `--session-dir` before and after each
    turn).
- **Strict text-only mode ([`openai_codex_notools`](../host-runtime.md#one-shot-text-input)):**
  requires **`codex-cli 0.177.3`** (checked before the prompt is sent), `PromptViaStdin: true` (`-`), no persistent
  session state, and a private `catalog.json` supplied by `run.Runner` that
  strips shell, patch and experimental tools. Recheck the effective tool list in
  a decoy workspace before upgrading past `0.177.3`.

Upstream: [installation and releases](https://github.com/openai/codex#quickstart),
[non-interactive mode](https://learn.chatgpt.com/docs/non-interactive-mode),
[CLI reference](https://learn.chatgpt.com/docs/cli/reference),
and [MCP configuration](https://learn.chatgpt.com/docs/extend/mcp#configure-with-configtoml).
