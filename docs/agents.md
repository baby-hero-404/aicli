# aicli for agents: what it is and how to use it well

Written for an AI agent (or its author) that has to decide whether `aicli` fits a task and then
drive it correctly. Everything here was run against `codex-cli 0.179.0`, `claude 2.1.353` and
`agy 1.6.1` on 2026-12-19, and the main paths again on 0.180.0, 2.1.357 and 1.6.3 on 2026-12-24, unless a line says otherwise. Facts that are not recorded are marked
**unverified**.

## What aicli is

A Go library and four commands that run **vendor coding-agent CLIs** (Codex, Claude Code,
Antigravity `agy`) headlessly, in a hardened container, with a login you already have, and give back
a machine-readable record. It is application-agnostic: it knows profiles, accounts, sessions and
runs, not your product.

It is **not** an LLM API client (no model calls of its own), not a scheduler, and not a sandbox you
can point an untrusted model at without the limits below.

## Which entry point?

| You want | Use | Notes |
| --- | --- | --- |
| One agent turn in a script, with files in a workspace | `aicli-run` | exit code + `run.json` + logs |
| A prompt, job or conversation on whichever CLI and login can serve it | `aicli.Client`, or `aicli-run ask`, `run`, `conversation` | [routing.md](routing.md); read what works with a real CLI today |
| A stateless text answer, no tools, from Go code, on a profile you name | `run.Runner.OneShot` with a `*_notools` profile | strict limits, sanitized result, failover through `account.Pool.OneShot` |
| A picture from a prompt, and from other pictures (`InputImages`), from Go code | `run.Runner.OneShot` with `openai_codex_image` on the host runtime | off until `host.Config.AllowImageTool`; read [Pictures](host-runtime.md#pictures) first |
| A multi-turn chat service with HTTP/SSE and a UI | `conversation` + `transport/httpapi` (+ `web/`, `examples/`) | owner-only, resumable sessions |
| Several logins used in turn, quota failover | `account` + `aicli-auth` | leases; never replays a started agentic turn |
| Pin or upgrade the CLI versions runs use | `aicli-tools` | read-only mounts into the container |
| Prove a no-tools profile really runs no tool | `aicli-tools verify-notools` | canary files; per binary version, per machine |

## `aicli-run` in one screen

```bash
printf 'Reply with exactly the word: pong' > prompt.txt
aicli-run --profile openai_codex --workspace /abs/ws --prompt-file prompt.txt \
  --out /abs/out --image aicli/base:latest --timeout 5m \
  -- exec --json --skip-git-repo-check -
```

- Everything after `--` **replaces** the profile's arguments. The prompt arrives on stdin (or where
  `{prompt_file}` appears). Per-CLI argument shapes that worked:
  - Codex: `exec --json --skip-git-repo-check -` (add `--output-schema /workspace/schema.json -` for a schema)
  - Claude: `-p --output-format stream-json --verbose` (`--verbose` is required with `stream-json`; schema: `--json-schema '<json>'`)
  - agy: `--output-format stream-json -p "<prompt>"` (the prompt is the value of `-p`: put other flags **before** it)
- Login: by default the profile's login files from `$HOME` (only those files, never the directory).
  Alternatives, one at a time: `--auth-dir DIR`, `--account-store DIR [--account ID]`, `--pass-env NAME`
  (API key; **unverified** for all three CLIs).
- Needs Docker and an image whose agent user has **your** UID/GID (`make image-base`).
- Useful flags: `--network none|bridge`, `--model`, `--session-dir DIR` + `--resume ID`, `--ro-mount HOST:CTR`
  (never inside `$HOME`), `--memory`, `--cpus`, `--pids-limit`.

### Read the result, in this order

1. **Exit status:** `0` succeeded, `1` ran but did not succeed, `2` usage or pre-flight error (no container was created).
2. **`<out>/run.json`** (schema 2). Decide on `success`, then `error_kind`:
   `""` ok · `auth` · `quota` · `timeout` · `idle_timeout` · `loop` · `out_of_memory` · `output_limit` · `awaiting_input` · `exit` ·
   `incomplete_stream` · `turn_failed` · `session_mismatch`. Also: `turn_completed`, `session_id`, `argv`, `account_id`,
   `executed_tool_versions`, `image` (ref, id, digest), `network_mode`, `run_id`, `skipped_lines` (`undecodable_lines` + `overlong_lines`), `log_incomplete`, `tools_denied`,
   `kill_reason` (why it was stopped; empty if it ended by itself). `exit_code` is `-1` when it is not known.
3. **`events.jsonl`:** normalized events (`turn.started`, `assistant.text`, `tool.use`, `tool.result`, `turn.completed`);
   the last `assistant.text` before `turn.completed` is the answer. Raw output: `stdout.log`, `stderr.log`, `trace.log`.

`success` means exit 0 **and** a completed turn in the stream. A run that exits 0 with a truncated or
malformed stream is a failure (`incomplete_stream`). `run.json` never contains credentials; `error` is a
fixed sentence, not CLI output.

## Accounts

```bash
aicli-auth import-dir --profile openai_codex --id work --dir /abs/dir-laid-out-like-HOME
aicli-auth login --profile openai_codex --id work      # Codex: interactive login in a temporary HOME (Claude has a login command, its flow is not recorded live; agy uses import-dir)
aicli-auth list ; aicli-auth check --id work           # ok | auth_invalid | uncertain | error | busy | disabled
export AICLI_ACCOUNT_PASSPHRASE_FILE=/abs/pass          # optional: encrypt the store (AES-256-GCM)
aicli-auth encrypt
```

- One account per login; one lease at a time on a file-based login (refresh tokens must not be used twice).
- Login files: Codex `.codex/auth.json`, Claude `.claude/.credentials.json`, agy `.gemini/antigravity-cli/antigravity-oauth-token`
  (a login since agy 1.6.1 writes `antigravity-oauth-token-unified`; aicli reads either and prefers that one).
  A login kept only in an OS keyring (for example Claude on macOS) has no file and cannot be imported.
- `aicli-run --resume` with a store needs the session's recorded owner; it will not continue another account's session.
- Details: [accounts.md](accounts.md).

## Rules an agent must follow

1. **Treat the prompt and the workspace as untrusted input to a tool-running agent.** A prompt-injected agent with
   network access can send out whatever it can read. Give a run only the workspace and login it needs; use
   `--network none` when the task allows. aicli does not filter egress.
2. **"No tools" is a measured property, not a name.** Only `openai_codex_notools` and `claude_code_notools`
   passed `verify-notools` (on the versions above). **`antigravity_notools` failed**: do not rely on it. Re-run
   `verify-notools` after every CLI upgrade; both no-tools profiles are pinned (Codex 0.180.0, Claude 2.1.357).
3. **Never put a secret in an argument, `--env` or the prompt.** Logins go through files or `--pass-env`; values are
   redacted by exact match, which is not a barrier against a model that rewrites them.
4. **Never mount `$HOME`.** aicli refuses it; do not work around it with a symlink.
5. **Do not construct `run.Request` from client input.** Only the prompt and an allowlisted profile name may come
   from a client (see the conversation package).
6. **Stored logins are plaintext unless you set `AICLI_ACCOUNT_PASSPHRASE_FILE`.** Copies you make for a test
   (`--auth-dir`, capture directories) hold live tokens: use mode `0700` and delete them.

## Pitfalls that cost time (recorded)

- Codex 0.179.0 **rejects `--full-auto`**. The `openai_codex` profile uses
  `--dangerously-bypass-approvals-and-sandbox` because the container is the sandbox; never use that flag outside one.
- A Codex signed in with a ChatGPT account **loads the apps connected to that account**, which act outside the
  container, and downloads plugins by itself. The built-in profiles pass `--disable apps --disable plugins`.
  Arguments that you write yourself after `aicli-run --` replace those of the profile: add both there too.
- Codex reports the tokens of the **whole session**. Conversations take off the turns before, so each turn shows its
  own; `run.Result` and the `run.json` of `aicli-run` with a resumed session keep Codex's running total.
- Codex's own sandbox (`--sandbox workspace-write`) cannot start inside the container: writes fail.
- A session directory belongs to one account; a fresh run in another account's directory is refused.
- An image built for another UID fails to write mounted state. Build with your IDs.
- The default tools root `~/.aicli/tools` cannot be used for `aicli-tools install` (its staging mount is inside `$HOME`
  and policy refuses it): use `--root` or `AICLI_TOOLS_ROOT` outside `$HOME`.
- With `claude --json-schema`, the answer arrives as a `StructuredOutput` pseudo-tool; aicli hides it and delivers the
  JSON as the final text. It does not validate the answer against your schema.
- `aicli.Client.Quota` reads the quota of a Codex (0.180.0) or agy (1.6.3) login; Claude has no such probe, but its stream
  has `rate_limit_event` lines, which `account.Pool` keeps in `Account.Quota`. aicli does not route on any of them yet.

## Extending it

A new CLI is a `cli.Adapter` (output format and decoder, resume and schema argument forms, version parsing) plus a
`profile.Profile`; no vendor name belongs in `run`, `rules` or `account` (an architecture test enforces it).
`aicli.BuiltinProviders()` lists the CLIs that aicli ships, for `aicli.Config.Providers`. Start with the research sheet in
[cli/new-provider.md](cli/new-provider.md); [cli/adapters.md](cli/adapters.md) describes the interfaces.

## Where to read next

[aicli-run.md](aicli-run.md) · [accounts.md](accounts.md) · [conversation.md](conversation.md) ·
[host-runtime.md](host-runtime.md) · [cli-toolchain.md](cli-toolchain.md) · [cli/README.md](cli/README.md) ·
[migration-v0.5.md](migration-v0.5.md) · [migration-v0.4.md](migration-v0.4.md) · [openspecs/aicli-v0.4/](openspecs/aicli-v0.4/)
