# Specs: aicli v0.4.0

Status: pending approval

Observable behavior and failure paths for decisions V1–V19 in [proposal.md](proposal.md) and the six contract corrections in [research.md](research.md).

Test markers:
- No marker: automated test with fake binaries, run by `make verify`.
- *(docker)*: needs a Docker daemon; run by `make test-docker`.
- *(live)*: needs a real vendor CLI binary and login; run by hand in Phase 0 and by `aicli-tools verify-notools`.

## Clean workspace & external state directory (V1)

**Workspace stays clean during and after a run.**
Given a clean git repository as workspace, when a run executes `git status --porcelain`, output is empty and no `.aicli` entry appears in `/workspace` during or after the run.

**Prompt, context, and schema files live in `Layout.State` and are read-only in Docker.** *(docker for the read-only part)*
Given context files and `{prompt_file}`, the command reads them from `/run/aicli/...` (Docker) or `<RunRoot>/<task>/state/...` (host); `echo x > /run/aicli/prompt.md` in Docker fails with `Read-only file system`; the host-side state directory (for both runtimes) is deleted on every exit path (success, failure, timeout, cancelled context).

**Pre-existing `.aicli/` in workspace is untouched.**
Given `/workspace/.aicli/user-note.md` before the run, the file still exists with identical content after the run.

**Failure: runtime lacks `Layout.State` or state root is unwritable.**
`Run` returns `ErrInvalidRequest` (empty `Layout.State`) or the wrapped filesystem error before starting any process or container.

## Stream-aware outcome classification, live watchdog & decoders (V2, V3)

**Completed turn mentioning quota, auth, question, or 50 repeated stdout lines succeeds cleanly.**
Given `codex exec --json` or `claude --output-format stream-json` stdout completing normally with exit 0 whose assistant text contains `"HTTP 429 rate limit exceeded"`, ends with `"Which option?"`, and emits 50 identical stdout lines during the run, then the live loop watchdog does **not** kill the process (`StructuredStdout` detaches loop detection from `stdout`), `Success` is true, `TurnCompleted` is true, `ErrorKind` is `""` (`ErrorKindNone`), and `QuotaExceeded`, `AuthInvalid`, `AwaitingInput`, `LoopKilled` are all false.

**Real quota or auth failure is classified from stderr or decoder error events.**
Given assistant text containing `"429"` followed by `turn.failed` `"context_length_exceeded"` and exit 1, `QuotaExceeded` is false and `ErrorKind` is `error`. Given `turn.failed` `"rate limit exceeded"` or stderr `"429 Too Many Requests"`, `QuotaExceeded` is true and `ErrorKind` is `quota`.

**Failure: truncated structured stream or malformed JSONL fails the run.**
Given a structured invocation (`--json` or `--output-format json|stream-json`) whose stdout stops after `turn.started` (or contains non-JSON garbage) with exit 0, `TurnCompleted` is false, `Success` is **false**, `ErrorKind` is `error`, and `SkippedLines` counts the unparsed lines (never falling back to plain text to rescue broken JSONL). Plain-text classification applies only when the invocation itself selected plain-text output (such as `openai_codex` without `--json`).

**Passive decoding never changes CLI arguments.**
Without `OnEvent`, argv passed to the runtime matches the profile's non-streaming argv for every built-in profile.

## Read-only mounts, network, environment, and login env (V4, V7, V8, V12)

**`--ro-mount` exposes external skills staged outside `$HOME` read-only.** *(docker)*
`aicli-run --ro-mount /var/tmp/skill:/opt/skill` lets the container read `/opt/skill/SKILL.md`, denies writes to `/opt/skill`, leaves `git status` clean, and records `read_only_mounts` in `run.json`.

**Failure: `$HOME` paths and colliding `--ro-mount` targets are refused (exit 2, no container).**
Refuses: missing `:`, relative or missing host path, host path equal to `/`, `$HOME`, an ancestor of `$HOME`, **or any directory/file inside `$HOME`** (including via symlinks), target `/`, `/workspace/...`, `/run/aicli/...`, container `HOME`, a credential file target, or duplicate targets.

**`--network` and `--env` enforce isolation rules.** *(docker)*
`--network none` blocks DNS/outbound traffic and records `"network_mode": "none"`. `--env FOO=bar` passes `FOO=bar` to the child and records only `["FOO"]` in `run.json.env_names`.

**Failure: unknown network mode or protected `--env` name (exit 2).**
Refuses `--network host`, malformed `FOO`, and protected keys (`HOME`, `PATH`, `USER`, `TMPDIR`, `PWD`, `BASH_ENV`, `CODEX_HOME`, profile `StateEnv` keys, `AICLI_*`, `LD_*`, and profile `CredentialEnv` keys).

**`CredentialEnv` and `--pass-env` authenticate with network on and scrub values.**
With `ANTHROPIC_API_KEY=sk-secret` in the caller environment and `--profile claude_code --pass-env ANTHROPIC_API_KEY`, the CLI receives the variable with bridge network enabled, `sk-secret` is scrubbed from every log/event/`run.json`, and `SecretEnv` with bridge network remains rejected by `ValidateRequest`.

**Exactly one explicit login source.**
`--account-store`, `--auth-dir`, and `--pass-env` are mutually exclusive. With none of them, `aicli-run` loads the profile's login files from the host as in `v0.3.3`. With one of them, host login files are never read.

**Failure: unallowlisted or empty `--pass-env`, more than one login source, or no credential source (exit 2).**
Refuses `--pass-env` for a variable not in `Profile.CredentialEnv`, refuses an unset/empty variable, refuses any two of `--account-store`, `--auth-dir`, `--pass-env` together (repeating `--pass-env` for several variables is allowed), and refuses a run when the chosen source supplies no login.

## Separate streams, `run.json` v2, and Codex resume (V5, V6, V9)

**Streams and normalized events are separated and scrubbed.**
A process printing secrets on stdout and stderr produces `stdout.log` (stdout only), `stderr.log` (stderr only), `trace.log` (combined), and `events.jsonl` (normalized events without session ID, only when a decoder exists; vendor raw `stdout.log` still holds vendor output), all with secrets scrubbed and preserved across an idle-timeout kill.

**`run.json` v2 is complete and backwards-compatible.**
Contains `schema_version: 2`, `argv`, `error_kind`, `turn_completed`, `session_id`, `account_id`, `model`, `executed_tool_versions`, `telemetry`, `image` (`ref`, `id`, `repo_digest`), `network_mode`, `read_only_mounts`, `env_names`, `credential_env`, `skipped_lines` (stdout lines the decoder could not parse plus lines dropped for length, the existing `Result.SkippedLines`), plus every `v0.3.3` field unchanged. Decoding a `v0.3.3` golden `run.json` succeeds.

**`profile.ResumeInvocation` and `aicli-run --resume` require positive ID confirmation and account affinity.**
`ResumeInvocation("openai_codex", "T1", ["exec","--json","-m","M","-"])` produces `["exec","resume","--json","-m","M","T1","-"]`. `aicli-run --session-dir D --resume T1` (compatible with `-- <args>`) succeeds only when the decoded stream positively reports `session_id == "T1"`. A two-turn run against the real Codex binary is checked *(live)*.

**Failure: mismatched or omitted session ID, account switch on resume, or missing `--session-dir`.**
If a resumed structured run reports a different ID **or omits `session_id` altogether**, `SessionMismatch` is true and `Success` is false. Resuming a session with a different `AccountID` than turn 1, resuming with a disabled account, passing `--resume` without `--session-dir`, Codex args without `exec`, or resuming a `*_notools` profile is rejected before launch.

## Strict one-shot LLM mode & verified `*_notools` profiles (V10–V15)

**Direct execution with typed argv builder, memory-only stdin, closed on EOF, zero shell.**
When `Runner.OneShot` runs a verified `*_notools` profile with `Model`, `OutputSchema`, and prompt `"--flag $( touch /tmp/pwn )\nline2"`, `Runner` builds argv from the registered profile (preserving `CommandRequest.Profile` for `sandbox/host` and allowing profile-owned flag pairs like `--tools ""` or `-p ""` while rejecting empty positional prompts), executes the resolved CLI binary directly (never `bash` or `sh`), writes zero `prompt.md` to disk, writes the prompt once to stdin and then closes stdin, and `/tmp/pwn` does not exist afterwards.

**Client input cannot choose the model or schema.**
`conversation` and `transport/httpapi` never set `run.Request.Model` or `run.Request.OutputSchema` from client-sent data: a client message carrying `model` or `output_schema` fields produces a `run.Request` where both are empty (or the server-configured value).

**Per-turn isolation and configurable auth directory (`--auth-dir` / `CredentialDir`).**
Each `OneShot` call creates its own empty temp workspace (`0700`) and private `HOME`, rejects `SessionDir`, `SessionMounts`, and `ResumeSessionID`, and copies login files from `CredentialDir` into the run's private `HOME` (`0600`) without mutating `CredentialDir`. The child environment contains only: `HOME` and `TMPDIR` (both private to the run), `PATH` (fixed runtime default), `LANG=C.UTF-8`, the profile's `StateEnv` entries, and the `CredentialEnv` variables chosen for this run.

**Failure: environment key outside the allowlist.**
`OneShot` with `Env` containing any other key (for example `BASH_ENV` or `LD_PRELOAD`) returns `ErrInvalidRequest` before starting a process.

**Pinned CLI version probe without resetting `toolchain` rollback counters & real-binary lockdown.** *(unit + live)*
`OneShot` resolves the CLI executable once and runs `<cli> --version` with `InternalProbe: true` (verifying `toolchain` probation failure counts are **not** reset by the probe's `exit 0`). It takes the first token of the output that looks like a version (`\d+\.\d+\.\d+`) and compares it exactly with `Profile.PinnedVersion`. The result is cached per resolved binary path, size and modification time, so a second call on the same binary starts one process, not two; a toolchain release swap invalidates the cache. `aicli-tools verify-notools --profile <ref>` runs against a decoy workspace (`.mcp.json`, `.claude/`, `.codex/`, `.gemini/`, `CLAUDE.md`, `AGENTS.md`, canary file + canary script), proving zero tools/MCP in metadata and zero canary reads or executions.

**Failure: CLI version mismatch, unparsable version, unverified profile.**
If `<cli> --version` differs from `PinnedVersion` or contains no version token, `OneShot` fails before sending stdin (`ErrorKind: error`). Calling `sandbox/host` (`AllowTools: false`) or `OneShot` with `antigravity_notools` (`NoTools: false`) returns `ErrToolsNotAllowed` immediately.

**Process-group `SIGTERM` → `SIGKILL` stops children and grandchildren within the `180s` budget plus `3s` grace.**
Given a child spawning a sleeping grandchild and trapping `SIGTERM`, cancelling the context or hitting the `180s` `OneShot` deadline sends `SIGTERM` to `-pgid`, waits `KillGrace` (`3s`), sends `SIGKILL` to `-pgid`, reaps both PIDs, and classifies the outcome as `ErrorKind: timeout`. Across multi-account retries in `Pool.OneShot`, the `180s` deadline applies to the whole request, never reset per attempt.

**Per-stream `1 MiB` limit truncates, kills, and fails the run.**
Writing `1 MiB + 1 byte` to stdout or stderr truncates the buffer at `1 MiB`, terminates the process with `KillReasonOutputLimit`, and returns `Success: false`, `ErrorKind: error` — never returning partial JSON as success.

**Sanitized errors/logs, `FinalMessage` extraction, and optional `OutputSchema`.**
Given prompt `"SECRET_PROMPT_42"` and raw stderr `"401 invalid token near SECRET_RAW_99"`, in `OneShot` mode `Result.ErrorKind` is `auth` and neither `Result.Error`, `Result.SafeError`, nor any `slog` record contains `"SECRET_PROMPT_42"` or `"SECRET_RAW_99"`. On success, `Result.FinalMessage` holds only the final assistant text. `OutputSchema` passes `--output-schema` / `--json-schema` via `Layout.State` when supported and sets `SchemaApplied: false` otherwise.

## Multi-account login store, OAuth lease & rotation (V16–V18)

**`aicli-auth` manages accounts keyed by `CredentialProvider` in single-file atomic `filestore`.**
`aicli-auth --store /abs/store add-key --profile claude_code --id acc-1 --env ANTHROPIC_API_KEY` reads the key from stdin and commits a single `0600` record `/abs/store/acc-1.json` under `/abs/store` (`0700`). One `cli:codex` account serves both `openai_codex` and `openai_codex_notools` without duplicating the OAuth refresh token. `aicli-auth list` never prints secret values. `--account ID` pins a single account (no failover to other accounts).

**`aicli-auth login` and `import-dir` never touch the user's `$HOME`.**
`aicli-auth --store S login --profile openai_codex --id acc-2` creates an empty `0700` temp `HOME`, runs the profile's vendor login command with that `HOME` (interactive, attached to the terminal), copies the profile's `CredentialFiles` from it into `S/acc-2.json`, and deletes the temp `HOME` on every exit path. `import-dir --profile P --id ID --dir D` copies the same files from directory `D` without modifying `D`. After either command, no file under the invoking user's `$HOME` has changed.

**Failure: login or import produces no credential files.**
If the vendor login exits non-zero, or the expected `CredentialFiles` are missing afterwards, `aicli-auth` exits 1, writes no record, and removes the temp `HOME`. Adding an ID that already exists exits 2 unless `--replace` is given.

**Account maintenance commands.**
`check --id ID` runs the profile's auth check with the stored login in a temp `HOME` and prints `ok` or `auth_invalid` (no secrets). `disable` / `enable` set `Disabled` and bump `Revision`. `clear-cooldown --id ID [--model M]` clears the account or model cooldown. `remove --id ID` deletes `ID.json` and `ID.lock`. Each command on an unknown ID exits 2; `remove` on an account with a live lease exits 1 unless `--force`.

**Per-account OAuth lease (`MaxConcurrent = 1`) prevents concurrent refresh-token redemption.**
When two workers call `Pool.OneShot` concurrently against a store with one OAuth file account `acc-1` and one backup `acc-2`, worker 1 acquires the lease on `acc-1` (atomically recording selection in the store) and worker 2 immediately selects `acc-2` (or waits up to its context deadline when only `acc-1` exists) rather than launching two CLI processes with the same single-use refresh token. `Pool.Run` waits the same way, bounded by its own context.

**Lease expiry and renewal.**
A lease lasts `LeaseTTL` (default `2m`). While the CLI runs, `Pool` renews it every `LeaseTTL / 4` (`30s`). A lease whose holder crashed is free once `ExpiresAt` passes: after killing worker 1 with `SIGKILL`, worker 2 acquires `acc-1` no later than `2m` later.

**Failure: lease renewal fails mid-run.**
If renewal returns an error, or the lease has already expired, `Pool` stops the CLI (the `SIGTERM` → `SIGKILL` path), returns `ErrorKind: error` wrapping `account.ErrLeaseLost`, does not save credentials from that run, and does not retry on another account.

**Stateless `OneShot` failover vs non-replaying agentic/resumed `Run`.**
In `Pool.OneShot`, `QuotaExceeded` records a cooldown and retries on the next healthy account in the current `Target` (then the next `Target` if configured). The cooldown lasts until the reset time the CLI reported (parsed by `rules.DetectQuotaExceeded`), else `DefaultCooldown` (`5m`). It is recorded in `ModelCooldowns[model]` when the request named a model, otherwise in `CooldownUntil` for the whole account. `AuthInvalidConfirmed` (a profile-specific "login is dead" signature from `rules.DetectAuthInvalid`, such as "not logged in" or "token has been revoked") quarantines **only if `Revision` still matches `expectedRev`**; a stale error from `rev 1` does not quarantine a freshly refreshed `rev 2`, and a generic-fallback match (`AuthInvalidSuspected`, for example a bare `401`) never quarantines. In `Pool.Run` (agentic or resumed turns), cooldown/quarantine is recorded on failure, **but the turn is never replayed onto another account or target after launch**.

**Failure: saving refreshed credentials fails.**
If `SaveCredentials` returns a revision conflict or an I/O error after a run whose CLI rewrote its login file, `Pool` returns the run's result together with a wrapped `account.ErrCredentialWriteBack`, and `Release` marks the account `AuthInvalid` so `aicli-auth check` / re-login is required before reuse. The refreshed credential is never written to logs.

**Failure: all accounts exhausted or non-retryable failure.**
When all matching accounts are disabled, quarantined, or in cooldown, `Pool` fails fast without spawning a sandbox, returning `ErrorKind: quota` (with earliest `RetryAfter`) or `ErrorKind: auth`. Timeouts, context cancellation, `1 MiB` output overflow, lost leases, and truncated streams never retry onto another account.

**Failure: crash during a `filestore` commit.**
A process killed between writing `<id>.json.tmp` and the rename leaves the previous `<id>.json` intact; the next `Acquire` ignores and removes the stale temp file. A `<id>.json` that fails to parse makes `Acquire` skip that account and `aicli-auth list` mark it `corrupt`; no other account is affected.
