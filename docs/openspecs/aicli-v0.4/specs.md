# Specs: aicli v0.4.0

Status: pending approval

Observable behavior and failure paths for decisions V1–V23 in [proposal.md](proposal.md) and the six contract corrections in [research.md](research.md).

Test markers:
- No marker: automated test with fake binaries, run by `make verify`.
- *(docker)*: needs a Docker daemon; run by `make test-docker`.
- *(live)*: needs a real vendor CLI binary and login; run by hand in Phase 0 and by `aicli-tools verify-notools`.

## Runnable example

The example serves the built client and API at one loopback address. In demo mode, the CLI is simulated and clearly labelled. The demo creates a fresh temporary data directory and refuses real login flags. Streaming, resume, cancellation and exports go through the normal handlers. Login is disabled in demo mode. A fixed suite reports observed and expected outcomes using disposable accounts. The browser cannot choose commands, account secrets, model, schema or paths for those checks. Docker mode retains its existing launch path and has no simulated runs. Login capture saves files on the server and omits them from exit frames.

## CLI adapters (V20)

**The refactor changes no behavior.**
For every built-in profile, argv and stdin bytes for {default, `PromptViaStdin`, `OnEvent` streaming, resume, warm-session turn} and the quota/auth classification of the existing test corpus (all six refs) are byte-identical before and after Phase 1.

**The core names no CLI.**
`cli/archtest` fails if any non-test `.go` file in `run`, `rules`, `account` or `toolchain` contains a string literal equal to a built-in profile ref (`openai_codex`, `openai_codex_notools`, `claude_code`, `claude_code_notools`, `antigravity`, `antigravity_notools`), a built-in tool name (`codex`, `claude`, `agy`) or `"--output-format"`. The only allowlisted entry, `codexVersionGuard`, is gone after Phase 4.

**A caller adds a CLI without editing aicli.**
A test-only adapter `fakecli` (embedding `cli.Base`, with its own decoder and quota signature) and an extra profile `fake` pointing at a fake binary are registered with `cli.NewRegistry`; `Runner{CLIs: reg}` runs `fake`, forwards its decoded events, and classifies its quota output as `QuotaExceeded`. `sandbox/host` with `AllowTools: false` refuses `fake` with `ErrToolsNotAllowed` even though the extra profile says `NoTools: true`.

**Failure: invalid registry.**
`cli.NewRegistry` returns an error, and no `Runner` is built, for two adapters with the same `Name`, an extra ref equal to a built-in ref, a profile whose `CLI` names no adapter, a profile with `SessionArgs` whose adapter does not support `EncodeTurn`, or a profile with `OutputSchemaFlag` whose adapter does not support `WithOutputSchema`.

**Failure: unsafe tool spec.**
`toolchain.New` rejects a `ToolSpec` whose `Postinstall` is absolute or contains `..`, or whose `NPMPackage` is not a valid npm name; every accepted spec installs inside a container with `npm --ignore-scripts`.

## Clean workspace & external state directory (V1)

**Workspace stays clean during and after a run.**
Given a clean git repository as workspace, when a run executes `git status --porcelain`, output is empty and no `.aicli` entry appears in `/workspace` during or after the run.

**Prompt, context, and schema files live in `Layout.State` and are read-only in Docker.** *(docker for the read-only part)*
Given context files and `{prompt_file}`, the command reads them from `/run/aicli/...` (Docker) or `<RunRoot>/<task>/state/...` (host, a symlink `sandbox/host` creates to the `Runner`-owned temp state directory); `echo x > /run/aicli/prompt.md` in Docker fails with `Read-only file system`; the `Runner`-owned host-side state directory (for both runtimes) is deleted on every exit path (success, failure, timeout, cancelled context), and nothing under `<RunRoot>` is created by `Runner`.

**`openai_codex_notools` runs with `-C {state_dir}`.**
Argv for `openai_codex_notools` contains `-C` followed by `Layout.State` (never `.aicli`), `catalog.json` exists at the root of that directory during the run, and `registryRun` still returns `openai_codex_notools` (placeholders are substituted after the registry comparison).

**Pre-existing `.aicli/` in workspace is untouched.**
Given `/workspace/.aicli/user-note.md` before the run, the file still exists with identical content after the run.

**Failure: runtime lacks `Layout.State` or state root is unwritable.**
`Run` returns `ErrInvalidRequest` (empty `Layout.State`) or the wrapped filesystem error before starting any process or container.

## Stream-aware outcome classification, live watchdog & decoders (V2, V3)

**Completed turn mentioning quota, auth, question, or 50 repeated stdout lines succeeds cleanly.**
Given `codex exec --json` or `claude --output-format stream-json` stdout completing normally with exit 0 whose assistant text contains `"HTTP 429 rate limit exceeded"`, ends with `"Which option?"`, and emits 50 identical stdout lines during the run, then the live loop watchdog does **not** kill the process (`StructuredStdout` detaches loop detection from `stdout`), `Success` is true, `TurnCompleted` is true, `SkippedLines` is 0, `ErrorKind` is `""` (`ErrorKindNone`), and `QuotaExceeded`, `AuthInvalid`, `AwaitingInput`, `LoopKilled` are all false.

**Real quota or auth failure is classified from stderr or decoder error events.**
Given assistant text containing `"429"` followed by `turn.failed` `"context_length_exceeded"` and exit 1, `QuotaExceeded` is false and `ErrorKind` is `error`. Given `turn.failed` `"rate limit exceeded"` or stderr `"429 Too Many Requests"`, `QuotaExceeded` is true and `ErrorKind` is `quota`.

**Failure: truncated structured stream or malformed JSONL fails the run.**
Given a structured invocation (`codex --json`, `claude --output-format json|stream-json`, or `agy --output-format stream-json`) whose stdout stops after `turn.started` (or contains non-JSON garbage) with exit 0, `TurnCompleted` is false, `Success` is **false**, `ErrorKind` is `error`, and `SkippedLines` counts the unparsed lines (never falling back to plain text to rescue broken JSONL). A stream that does reach `turn.completed` with exit 0 but has one unparsed line, or one line dropped for exceeding the line cap, is also `Success: false`, `ErrorKind: error`, `SkippedLines: 1`. Plain-text classification applies only when the invocation has no decoder for its output format: `openai_codex` without `--json`, and `antigravity` with its default `--output-format json` (no single-object `agy` decoder in `v0.4.0`), which keeps its `v0.3.3` outcome.

**Passive decoding never changes CLI arguments.**
Without `OnEvent`, argv passed to the runtime matches the profile's non-streaming argv for every built-in profile.

## Read-only mounts, network, environment, and login env (V4, V7, V8, V12)

**`--ro-mount` exposes external skills staged outside `$HOME` read-only.** *(docker)*
`aicli-run --ro-mount /var/tmp/skill:/opt/skill` lets the container read `/opt/skill/SKILL.md`, denies writes to `/opt/skill`, leaves `git status` clean, and records `read_only_mounts` in `run.json`.

**Failure: `$HOME` paths and colliding `--ro-mount` targets are refused (exit 2, no container).**
Refuses: missing `:`, a host path containing `:`, relative or missing host path, host path equal to `/`, `$HOME`, an ancestor of `$HOME`, **or any directory/file inside `$HOME`** (including via symlinks), a target that is not a clean absolute path, or a target equal to, covering or inside `/`, `/workspace`, `/run/aicli`, `/var/log/aicli`, container `HOME`, `/opt/aicli/tools`, `/etc/profile.d/aicli-tools.sh`, a `SessionMounts` target, a credential file target, or another `--ro-mount` target.

**`--network` and `--env` enforce isolation rules.** *(docker)*
`--network none` blocks DNS/outbound traffic and records `"network_mode": "none"`. `--env FOO=bar` passes `FOO=bar` to the child and records only `["FOO"]` in `run.json.env_names`.

**Failure: unknown network mode or protected `--env` name (exit 2).**
Refuses `--network host`, malformed `FOO`, and protected keys (`HOME`, `PATH`, `USER`, `TMPDIR`, `PWD`, `BASH_ENV`, `CODEX_HOME`, profile `StateEnv` keys, `AICLI_*`, `LD_*`, and profile `CredentialEnv` keys).

**`CredentialEnv` and `--pass-env` authenticate with network on and scrub values.**
With `ANTHROPIC_API_KEY=sk-secret` in the caller environment and `--profile claude_code --pass-env ANTHROPIC_API_KEY`, the CLI receives the variable with bridge network enabled, `sk-secret` is scrubbed from every log/event/`run.json`, and `SecretEnv` with bridge network remains rejected by `ValidateRequest`.

**Failure: `CredentialEnv` outside the profile's allowlist or colliding with other env (no process started).**
`run.Runner` returns `ErrInvalidRequest` for a `CredentialEnv` key not in `profile.Lookup(req.Profile).CredentialEnv` (or any key when the profile is unknown). `sandbox.ValidateRequest` rejects a `CommandRequest.CredentialEnv` key that is outside the named profile's `CredentialEnv`, has an empty value, also appears in `Env`, `SecretEnv` or the profile's `StateEnv`, or is a protected name (`HOME`, `PATH`, `LD_PRELOAD`, `AICLI_X`, ...).

**Exactly one explicit login source.**
`--account-store`, `--auth-dir`, and `--pass-env` are mutually exclusive. With none of them, `aicli-run` loads the profile's login files from the host as in `v0.3.3`. With one of them, host login files are never read.

**Failure: unallowlisted or empty `--pass-env`, more than one login source, or no credential source (exit 2).**
Refuses `--pass-env` for a variable not in `Profile.CredentialEnv`, refuses an unset/empty variable, refuses any two of `--account-store`, `--auth-dir`, `--pass-env` together (repeating `--pass-env` for several variables is allowed), refuses a run when the chosen source supplies no login, refuses `--account` without `--account-store`, and refuses `--write-back` together with `--account-store`, `--auth-dir` or `--pass-env`.

**`aicli-run --account-store` selects, pins and records the account.**
`aicli-run --account-store S --profile openai_codex --model M ...` leases an eligible `cli:codex` account through `Pool.Run`, records its ID in `run.json.account_id` and (with `--session-dir`) in `<session-dir>/.aicli-account`. `--account ID` pins that single account with no failover; when it is busy the run waits up to its timeout, and when it is disabled, quarantined or in cooldown for `M` the run exits 1 with `ErrorKind` `auth` or `quota` without launching.

## Separate streams, `run.json` v2, and Codex resume (V5, V6, V9)

**Streams and normalized events are separated and scrubbed.**
A process printing secrets on stdout and stderr produces `stdout.log` (stdout only), `stderr.log` (stderr only), `trace.log` (combined), and `events.jsonl` (normalized events without session ID, only when a decoder exists; vendor raw `stdout.log` still holds vendor output), all with secrets scrubbed and preserved across an idle-timeout kill. Every `events.jsonl` line decodes as `{"kind", "text"?, "tool"?, "meta"?}` and no line contains a `session_id` key or the session ID value. Writing `events.jsonl` through `OnDecodedEvent` leaves argv identical to a run without it.

**`run.json` v2 is complete and backwards-compatible.**
Contains `schema_version: 2`, `argv`, `error_kind`, `turn_completed`, `session_id`, `account_id`, `model`, `executed_tool_versions`, `telemetry`, `image` (`ref`, `id`, `repo_digest`), `network_mode`, `read_only_mounts`, `env_names`, `credential_env`, `skipped_lines` (stdout lines the decoder could not parse plus lines dropped for length, the existing `Result.SkippedLines`), plus every `v0.3.3` field unchanged, with the types listed in [design.md](design.md) section 3. `session_id` is kept in `run.json` (needed for `--resume`); `credential_env` and `env_names` hold names only, never values; `executed_tool_versions` comes from `Result.ToolVersions`. Decoding a `v0.3.3` golden `run.json` succeeds.

**`cli.Registry.ResumeInvocation` and `aicli-run --resume` require positive ID confirmation and account affinity.**
`ResumeInvocation("openai_codex", "T1", ["exec","--json","-m","M","-"])` produces `["exec","resume","--json","-m","M","T1","-"]`. `ResumeInvocation("openai_codex", "T1", ["exec","--sandbox","workspace-write","<prompt_file instruction>"])` keeps the instruction as the last token after `T1`. `aicli-run --session-dir D --resume T1` (with or without `-- <args>`; omitted means the profile's `Args`) succeeds only when the decoded stream positively reports `session_id == "T1"`. A two-turn run against the real Codex binary is checked *(live)*.

**Failure: mismatched or omitted session ID, account switch on resume, or missing `--session-dir`.**
If a resumed structured run reports a different ID **or omits `session_id` altogether**, `SessionMismatch` is true and `Success` is false. Resuming a session with a different `AccountID` than turn 1, resuming with a disabled or missing account, resuming a turn-1 session that has no `.aicli-account` with `--account-store` (or one that has it with another login source), passing `--resume` without `--session-dir`, Codex args without `exec` or already containing `resume`, an empty session ID or one starting with `-`, or resuming a `*_notools` profile is rejected before launch (exit 2).

## Strict one-shot LLM mode & verified `*_notools` profiles (V10–V15)

**Direct execution with typed argv builder, memory-only stdin, closed on EOF, zero shell.**
When `Runner.OneShot` runs a verified `*_notools` profile with `Model`, `OutputSchema`, and prompt `"--flag $( touch /tmp/pwn )\nline2"`, `Runner` builds argv from the registered profile (preserving `CommandRequest.Profile` for `sandbox/host` and allowing profile-owned flag pairs like `--tools ""` or `-p ""` while rejecting empty positional prompts), executes the resolved CLI binary directly (never `bash` or `sh`), writes zero `prompt.md` to disk, writes the prompt once to stdin and then closes stdin, and `/tmp/pwn` does not exist afterwards.

**Client input cannot choose the model or schema.**
`conversation` and `transport/httpapi` never set `run.Request.Model` or `run.Request.OutputSchema` from client-sent data: a client message carrying `model` or `output_schema` fields produces a `run.Request` where both are empty (or the server-configured value).

**Per-turn isolation and configurable auth directory (`--auth-dir` / `CredentialDir`).**
Each `OneShot` call creates its own empty temp workspace (`0700`) and private `HOME`, rejects `SessionDir`, `SessionMounts`, and `ResumeSessionID`, and copies login files from `CredentialDir` (or `CredentialFiles`; both together is `ErrInvalidRequest`) into the run's private `HOME` without mutating `CredentialDir`. The copies are `0600` on `sandbox/host`, and on `sandbox/docker` when Phase 0 gate 2 confirms the image UID matches; otherwise Docker keeps its `v0.3.3` `0666` staging inside the private per-run directory until Phase 0 settles it. Concurrent calls get distinct generated `TaskID`s. The child environment contains only: `HOME` and `TMPDIR` (both private to the run), `PATH` (fixed runtime default, with `toolchain` tool `bin` directories prepended when `toolchain` wraps the runtime), `toolchain`'s declared tool env entries (for example `DISABLE_AUTOUPDATER=1`), `LANG=C.UTF-8`, `CI=1`, the profile's `StateEnv` entries, and the `CredentialEnv` variables chosen for this run.

**Failure: environment key outside the allowlist.**
`OneShotRequest.Env` may hold only `LANG` and `TZ`. Any other key (for example `BASH_ENV` or `LD_PRELOAD`) returns `ErrInvalidRequest` before starting a process.

**Pinned CLI version probe without resetting `toolchain` rollback counters & real-binary lockdown.** *(unit + live)*
`OneShot` resolves the CLI executable once and runs `<cli> --version` with `InternalProbe: true` (verifying `toolchain` probation failure counts are **not** reset by the probe's `exit 0`). It takes the first token of the output that looks like a version (`\d+\.\d+\.\d+`) and compares it exactly with `Profile.PinnedVersion`. On a runtime implementing `sandbox.BinaryResolver`, the verdict is cached by its `CacheKey` (`host:<path>:<size>:<mtime>`, `toolchain:<tool>@<release>`, or `image:<image ID>` for Docker without `toolchain`), so a second call on the same binary starts one process, not two; a toolchain release swap, a replaced host binary or a re-tagged image changes the key and forces a new probe. A runtime without `BinaryResolver` probes before every call. `aicli-tools verify-notools --profile <ref>` runs against a decoy workspace (`.mcp.json`, `.claude/`, `.codex/`, `.gemini/`, `CLAUDE.md`, `AGENTS.md`, canary file + canary script), proving zero tools/MCP in metadata and zero canary reads or executions. It runs on `--runtime docker` (default) or `--runtime host`, takes the same single login source flags as `aicli-run`, accepts a `*_notools` profile whatever its `NoTools` value (a pass never flips the flag), and exits `0` pass, `1` fail, `2` usage.

**Failure: CLI version mismatch, unparsable version, unverified profile.**
If `<cli> --version` differs from `PinnedVersion` or contains no version token, `OneShot` returns `(nil, ErrVersionMismatch)` before sending stdin. `OneShot` with `antigravity_notools` (`NoTools: false`) returns `(nil, ErrInvalidRequest)` before resolving or starting anything. Independently, `sandbox/host` with `AllowTools: false` given a `NoTools: false` profile returns `host.ErrToolsNotAllowed` (unchanged).

**Process-group `SIGTERM` → `SIGKILL` stops children and grandchildren within the `180s` budget plus `3s` grace.**
Given a child spawning a sleeping grandchild and trapping `SIGTERM`, cancelling the context or hitting the `180s` `OneShot` deadline sends `SIGTERM` to `-pgid`, waits `KillGrace` (`3s`), sends `SIGKILL` to `-pgid`, reaps both PIDs, and classifies the outcome as `ErrorKind: timeout`. A deadline (the `180s` default, a shorter caller deadline, or `IdleTimeout`) returns `(res, nil)`; a caller cancellation returns `(res, context.Canceled)`; in both cases `res` is non-nil with `Success: false`. A completed turn whose `FinalMessage` is empty returns `Success: false`, `ErrorKind: error`. Across multi-account retries in `Pool.OneShot`, the `180s` deadline applies to the whole request, never reset per attempt.

**Per-stream `1 MiB` limit truncates, kills, and fails the run.**
Writing `1 MiB + 1 byte` to stdout or stderr truncates the buffer at `1 MiB`, terminates the process with `KillReasonOutputLimit`, and returns `Success: false`, `ErrorKind: error` — never returning partial JSON as success.

**Sanitized errors/logs, `FinalMessage` extraction, and optional `OutputSchema`.**
Given prompt `"SECRET_PROMPT_42"` and raw stderr `"401 invalid token near SECRET_RAW_99"`, in `OneShot` mode `Result.ErrorKind` is `auth` and neither `Result.Error`, `Result.SafeError`, nor any `slog` record contains `"SECRET_PROMPT_42"` or `"SECRET_RAW_99"`. On success, `Result.FinalMessage` holds only the final assistant text. `OutputSchema` is passed as a file in `Layout.State` or inline, per the profile's `OutputSchemaMode`, with `SchemaApplied: true`; a profile without `OutputSchemaFlag` runs without it and reports `SchemaApplied: false`. An `OutputSchema` that is not valid JSON, or is valid JSON but not an object, returns `(nil, ErrInvalidRequest)` before launch. `OneShotResult` has no `Output`, `Command` or `SessionID` field.

## Library-level hardening (V21–V23)

**Failure: protected env names are rejected by the library, not only the CLI.**
`Runner.Run` with `Request.Env` containing `BASH_ENV`, `LD_PRELOAD`, `HOME`, `PATH`, `CODEX_HOME`, `AICLI_X` or a profile `StateEnv` key returns `ErrInvalidRequest` before any process starts. `CI=1` and `HOME`, which `Runner` sets itself, still reach the child.

**Failure: mount sources inside `$HOME`.**
A `SessionMounts`, `ReadOnlyMounts`, `ExtraCacheMounts` or `LogsHostDir` source inside `$HOME` (directly or via a symlink) is rejected by `ValidateRequest`. A `Workspace` inside `$HOME` is accepted.

**`Result.Error` never carries raw output.**
For an agentic `Run` whose last stderr line is `"fatal: SECRET_RAW_77"`, `Result.Error` equals `Result.SafeError` and does not contain `SECRET_RAW_77`; redacted `Output` and `stderr.log` still contain the line with secrets scrubbed.

**Exact-value redaction of credentials.**
A staged credential file holding `{"token":"zz-unusual-shape-9f8e7d6c"}` (matching no redaction regex) and a CLI that prints that value: the value appears in no log file, `events.jsonl`, `run.json`, `Output` or `slog` record.

**No raw trace after `SIGKILL`.** *(docker)*
Killing `aicli-run` with `SIGKILL` mid-run leaves no `.trace.raw` and no unscrubbed bytes in `--out`; a stale `.trace.raw` from an older version is deleted at the next start.

**Docker staging root is private.** *(docker)*
Every host-side credential staging directory is `0700` and owned by the aicli process user, while the container (with a different UID) can still read the staged files.

**Hardened Docker defaults.** *(docker)*
A zero-value `docker.Config` creates containers with all capabilities dropped, `no-new-privileges` and a `512` PID cap; `CapAdd`, `AllowNewPrivileges` and `PidsLimit: -1` opt out. `aicli-run` without flags applies `--memory 4g --cpus 2`.

**`Run` bounds memory without failing long runs.**
A fake CLI printing `20 MiB` on stdout and exiting 0 with a completed turn: `Result.Output` holds at most `8 MiB` per stream, `OutputTruncated` is true, `stdout.log` holds everything (scrubbed), and `Success` is unaffected.

**Refused tools are visible; tools on a `NoTools` run fail it.**
A completed agentic turn that contains one refused tool call (fixture from Phase 0, for example `agy` blocking an approval-gated action and exiting 0) gives `Success: true`, `ToolsDenied: 1`, and `"tools_denied": 1` in `run.json`. Any `tool.use` or `tool.result` event on a `NoTools` run, including `OneShot`, gives `Success: false`, `ErrorKind: error`.

**Host runs only a version-proven `NoTools` binary.**
`sandbox/host` with `AllowTools: false` refuses (`ErrToolsNotAllowed`) a `NoTools` profile with empty `PinnedVersion`, or one whose resolved binary reports another version, and runs it when the version matches; a second run on the unchanged binary does not repeat the version check.

## Multi-account login store, OAuth lease & rotation (V16–V18)

**`aicli-auth` manages accounts keyed by `CredentialProvider` in single-file atomic `filestore`.**
`aicli-auth --store /abs/store add-key --profile claude_code --id acc-1 --env ANTHROPIC_API_KEY` reads the key from stdin and commits a single `0600` record `/abs/store/acc-1.json` under `/abs/store` (`0700`). One `cli:codex` account serves both `openai_codex` and `openai_codex_notools` without duplicating the OAuth refresh token. `aicli-auth list` never prints secret values.

**`aicli-auth login` and `import-dir` never touch the user's `$HOME`.**
`aicli-auth --store S login --profile openai_codex --id acc-2` creates an empty `0700` temp `HOME`, runs the profile's vendor login command with that `HOME` (interactive, attached to the terminal), copies the profile's `CredentialFiles` from it into `S/acc-2.json`, and deletes the temp `HOME` on every exit path. `import-dir --profile P --id ID --dir D` copies the same files from directory `D` without modifying `D`. After either command, no file under the invoking user's `$HOME` has changed.

**Failure: login or import produces no credential files.**
If the vendor login exits non-zero, or the expected `CredentialFiles` are missing afterwards, `aicli-auth` exits 1, writes no record, and removes the temp `HOME`. `login` for a profile with empty `LoginCommand` or `CredentialFiles`, and `import-dir` for a profile with empty `CredentialFiles`, exit 2 before creating anything. Adding an ID that already exists exits 2 (`ErrExists` from `Put(..., PutCreate)`) unless `--replace` is given (`PutReplace`, which bumps `Revision` and clears `AuthInvalid`).

**Account maintenance commands.**
`check --id ID [--profile P]` (default `Account.Profile`) acquires a lease on `ID`, runs that profile's `AuthCheckCommand` with the stored login in a temp `HOME` (API-key accounts with their `CredentialEnv` and network on), saves a rewritten login file, and prints `ok` (exit 0), `auth_invalid` (exit 1, sets `AuthInvalid` only for `AuthInvalidConfirmed`), `error` (exit 1) or `busy` (exit 1 after `30s`), never secrets; it never clears `AuthInvalid`. `disable` / `enable` set `Disabled` via `PutUpdate` and bump `Revision`. `clear-cooldown --id ID [--model M]` clears the account or model cooldown without bumping `Revision`. `remove --id ID` deletes `ID.json` and `ID.lock`. Each command on an unknown ID exits 2; `remove` on an account with an unexpired lease exits 1 (`ErrLeaseActive`) unless `--force`.

**Per-account OAuth lease (`MaxConcurrent = 1`) prevents concurrent refresh-token redemption.**
When two workers call `Pool.OneShot` concurrently against a store with one OAuth file account `acc-1` and one backup `acc-2`, worker 1 acquires the lease on `acc-1` (atomically recording selection in the store) and worker 2 immediately selects `acc-2` (or waits up to its context deadline when only `acc-1` exists) rather than launching two CLI processes with the same single-use refresh token. `Pool.Run` waits the same way, bounded by its own context.

**Lease expiry and renewal.**
A lease lasts `LeaseTTL` (default `2m`). While the CLI runs, `Pool` renews it every `LeaseTTL / 4` (`30s`). A lease whose holder crashed is free once `ExpiresAt` passes: after killing worker 1 with `SIGKILL`, worker 2 acquires `acc-1` no later than `2m` later.

**Failure: lease renewal fails mid-run.**
If renewal returns an error, or the lease has already expired, `Pool` stops the CLI (the `SIGTERM` → `SIGKILL` path), returns `ErrorKind: error` wrapping `account.ErrLeaseLost`, does not save credentials from that run, and does not retry on another account.

**Stateless `OneShot` failover vs non-replaying agentic/resumed `Run`.**
In `Pool.OneShot`, `QuotaExceeded` records a cooldown and retries on the next healthy account in the current `Target` (then the next `Target` if configured). The cooldown lasts until the reset time the CLI reported (parsed by `cli.Registry.DetectQuotaExceeded`), else `DefaultCooldown` (`5m`). It is recorded in `ModelCooldowns[model]` when the request named a model, otherwise in `CooldownUntil` for the whole account. `AuthInvalidConfirmed` (a vendor-specific "login is dead" signature from the adapter via `cli.Registry.DetectAuthInvalid`, such as "not logged in" or "token has been revoked") quarantines **only if `Revision` still matches `expectedRev`**; a stale error from `rev 1` does not quarantine a freshly refreshed `rev 2`, and a generic-fallback match (`AuthInvalidSuspected`, for example a bare `401`) never quarantines. In `Pool.Run` (agentic or resumed turns), cooldown/quarantine is recorded on failure, **but the turn is never replayed onto another account or target after launch**.

**Failure: saving refreshed credentials fails.**
If `SaveCredentials` returns a revision conflict or an I/O error after a run whose CLI rewrote its login file, `Pool` returns the run's result together with a wrapped `account.ErrCredentialWriteBack`, and `Release` marks the account `AuthInvalid` so `aicli-auth check` / re-login is required before reuse. The refreshed credential is never written to logs.

**Revision is untouched by leasing.**
Three concurrent `Pool.OneShot` calls on one API-key account (`MaxConcurrent: 0`) each acquire at `rev 5`, and all three `Release` calls succeed; `Revision` is still `5` afterwards. `Put` with file credentials and `MaxConcurrent: 0` stores `1`; with `MaxConcurrent: 2` it returns `ErrInvalidAccount`.

**Busy Target 1 does not block an idle Target 2.**
With Target 1's only account leased and Target 2 holding an idle account, `Pool.OneShot` runs on Target 2 immediately. With every Target busy, it waits with backoff until a lease frees or `ctx` ends (`ErrorKind: timeout`).

**Failure: all accounts exhausted or non-retryable failure.**
When no matching account is busy and none is eligible, `Pool` fails fast without spawning a sandbox: `ErrorKind: quota` with the earliest `RetryAfter` when at least one matching account is in cooldown (also when others are `AuthInvalid` or `Disabled`), else `ErrorKind: auth` (all `Disabled` / `AuthInvalid`, or no account for the provider at all). With `req.Model == ""` only account-wide `CooldownUntil` applies; with a model, an account whose non-empty `Models` lacks it is not a match. Timeouts, context cancellation, `1 MiB` output overflow, lost leases, and truncated streams never retry onto another account.

**Failure: crash during a `filestore` commit.**
A process killed between writing `<id>.json.tmp` and the rename leaves the previous `<id>.json` intact; the next `Acquire` ignores and removes the stale temp file. A `<id>.json` that fails to parse makes `Acquire` skip that account, `List` return it as `Account{ID: id, Corrupt: true}`, and `aicli-auth list` mark it `corrupt`; no other account is affected.
