# Implementation Map: aicli v0.4.0

Status: pending approval

Each phase stops for the maintainer's approval. **Approve Phase 0 first**; freeze Phases 1–6 only after Phase 0 produces live CLI evidence ([research.md](research.md)). No commit, tag, or push unless the maintainer asks. Tests are table-driven and run with `-race`; `make verify` must pass at the end of every phase. Scenarios live in [specs.md](specs.md); decisions V1–V19 in [proposal.md](proposal.md).

## Phase 0: Live CLI & runtime verification gate (approve and run before Phase 1)

Phase 0 writes no aicli production code. Its outputs are scrubbed fixtures, small throwaway spike scripts kept outside the module, written test scenarios, and one evidence matrix covering the four exit gates in [proposal.md](proposal.md). Behavior that aicli itself will implement later (process-group kill, `1 MiB` cap) is tested in Phase 2, not here.

- [ ] Maintainer commits the staged `*_notools` work on its own; `make verify` passes with the `go 1.27.5` directive (downstream callers on an older Go note the upgrade prerequisite before pinning `v0.4.0`).
- [ ] *(live — gate 1 Codex)* Test `codex-cli 0.177.0` with direct exec (no shell), stdin EOF, private `catalog.json` tool lockdown with `-m <model>`, `--output-schema`, and `CODEX_API_KEY` vs `auth.json`. Record scrubbed JSONL fixtures (success, auth, quota, truncated stream). Run `openai_codex` without `--full-auto` and record whether it still completes unattended in the sandbox (V19 evidence).
- [ ] *(live — gate 1 Claude)* Lock exact `claude` version and test login file, `ANTHROPIC_API_KEY` (`--bare`), OAuth env, `--output-format json` (`is_error`) and `stream-json` (`type: "result"`), and `--json-schema` inside a decoy workspace (`.mcp.json`, `.claude/` settings/hooks/skills, `CLAUDE.md`) with canary proof of zero tool/MCP execution. Record scrubbed fixtures.
- [ ] *(live — gate 1 Antigravity)* Test pinned `agy 1.4.10` in a disposable `HOME`: (1) whether login files can be staged per account for Docker agentic runs without `$HOME`; (2) whether `agy -p` / `stream-json` has any true tool + `.agents/mcp_config.json` lockdown. Keep `antigravity_notools` `NoTools: false` unless (2) is proven by canary probes. If (1) fails, `antigravity` stays out of `account.Store` and keeps host-file login only.
- [ ] *(live — gate 2 Docker & OS)* Verify `0600` credential staging with matching and mismatched image/host UIDs, custom image `ENTRYPOINT` with direct exec, stdin EOF through the Docker attach stream, `ContainerStop` delivering `SIGTERM` before `SIGKILL`, and whether Codex `-C` works on a read-only directory (decides the `StateWritable` fallback).
- [ ] *(live — gate 3 resume)* Run a 2-turn Docker Codex `exec resume` with `--session-dir`; record fixtures showing where Codex, Claude and `agy` report the session ID in structured output.
- [ ] *(live — gate 4 OAuth)* For each CLI with file-based OAuth, record whether and when it rewrites its login file during a run (start, mid-run, exit). Write the `account/storetest` scenarios (two-worker contention, lease expiry after a crash, renewal failure, stale-revision quarantine, crash during commit, write-back failure) as the contract Phase 5 must pass.
- [ ] Maintainer reviews the Phase 0 evidence matrix, decides V19 (`--full-auto`), and approves freezing Phases 1–6.

## Phase 1: External state directory, direct exec, memory stdin & strict `--ro-mount` (V1, V4, V11)

- [ ] `sandbox` & conformance (`sandbox/internal/conformance`): `Layout.State`, `StateDir = "/run/aicli"`, `CommandRequest.{StateDir, StateWritable, WorkDir, Stdin}`, `validateTargets`; implement in `sandbox/docker`, `sandbox/host`, and mocks.
- [ ] `run`: move state dir out of `/workspace` (`StateRoot`), add `{state_dir}`, typed argv builder in `registryRun` (allowing profile-owned `""` flag values while preserving `CommandRequest.Profile`), `DirectExec` + in-memory `Stdin` (zero `prompt.md`, zero `bash -lc`).
- [ ] `cmd/aicli-run`: `--ro-mount HOST:CONTAINER` rejecting any source at, covering, or inside host `$HOME`.
- [ ] Tests: clean `git status` mid-run, RO `/run/aicli`, pre-existing `.aicli/` untouched, direct exec (no shell started, stdin closed after the prompt is written), `$HOME` and colliding `--ro-mount` rejections.

## Phase 2: Process-group `SIGTERM`→`SIGKILL`, `1 MiB` stream cap & live watchdog split (V3, V13, V14)

- [ ] `sandbox`: `CommandRequest.{KillGrace, MaxOutputBytes, StructuredStdout, InternalProbe}`, `KillReasonOutputLimit`, `CommandResult.OutputLimitExceeded`; `toolchain` skips health reporting on `InternalProbe`.
- [ ] `sandbox/host` & `sandbox/docker`: `-pgid` `SIGTERM` → `KillGrace` (`3s`) → `SIGKILL` (plus Linux `Pdeathsig: SIGKILL` on host; `ContainerStop` grace in Docker); independent `limitedBuffer` on stdout/stderr killing and failing on byte `1 MiB + 1`; `LoopDetector` detached from `stdout` when `StructuredStdout` is true.
- [ ] Tests: child trapping `SIGTERM` + sleeping grandchild reaped; `1 MiB + 1` byte overflow fails (never returns partial JSON as success); 50 repeated stdout lines on `StructuredStdout` do not trigger live loop kill; `InternalProbe` does not reset `toolchain` probation failures.

## Phase 3: Decoders, strict classification, `OneShot` mode & `verify-notools` (V2, V3, V10, V12, V15)

- [ ] `run/stream/codex` and `run/stream/claude` (`is_error`-aware) decoders + contract tests on Phase 0 fixtures.
- [ ] Passive `eventSink`, strict `StructuredStdout` classification (`TurnCompleted` required for `Success`; truncated JSONL fails without plain-text fallback), `Result.{TurnCompleted, FinalMessage, ErrorKind, SafeError, SchemaApplied}`.
- [ ] `profile`: `PinnedVersion`, `OutputSchemaFlag`, `StructuredOutput`, `WithModel`, `ReadCredentials`, `antigravity_notools` `NoTools: false`, verified `claude_code_notools` flags, and `openai_codex` without `--full-auto` if V19 was approved; `docker/base/Dockerfile` Codex `0.165.0` → `0.177.0`; single-path `InternalProbe` `--version` check in `run` with exact version-token comparison and per-binary cache.
- [ ] `Runner.OneShot` (`180s` request budget, `1 MiB` cap, temp `0700` workspace, env allowlist from [specs.md](specs.md), `CredentialDir`, zero prompt/raw-output in errors or logs) + `run/notoolstest` + `aicli-tools verify-notools --profile <ref>`.
- [ ] Tests: `"429"` / `"?"` in completed turn succeed; truncated JSONL fails; real quota/auth in `turn.failed` or stderr classified; zero secret prompt or raw output in `Error`/`slog`; version mismatch and unparsable version blocked before stdin; version cache starts one process per call on an unchanged binary; non-allowlisted `Env` key rejected; client `model`/`output_schema` fields never reach `run.Request` (`conversation`, `transport/httpapi`); *(live)* `aicli-tools verify-notools` passes for enabled `*_notools` profiles.

## Phase 4: Separate streams, `run.json` v2, network/env/login flags & Codex resume (V5–V9)

- [ ] `CommandRequest.{StdoutLogPath, StderrLogPath, CredentialEnv}`, `CommandResult.{Image, NetworkMode}`, per-run extra redaction secrets, `profile.ResumeInvocation` (replacing `ResumeArgs`), positive `session_id` resume check (missing ID fails).
- [ ] `cmd/aicli-run`: `stdout.log`, `stderr.log`, `events.jsonl`, `run.json` v2 (including `executed_tool_versions` and resolved image ID/digest), `--network`, `--env`, `--pass-env`, `--auth-dir`, `--model`, `--resume` (with `.aicli-account` session-owner check and `-- <args>` compatibility).
- [ ] Tests: per-stream scrubbing across kills, `v0.3.3` golden `run.json` compatibility, `SecretEnv` vs `CredentialEnv` network policy, mutually exclusive login sources (any two exit 2; none falls back to host files), `ResumeInvocation` + missing/mismatched session ID + disabled/changed account refusal; *(live)* 2-turn Codex `--session-dir` + `--resume`.

## Phase 5: Multi-account `Store`, OAuth lease, rotation `Pool` & `cmd/aicli-auth` (V16–V18)

- [ ] `account` & `account/storetest`: `Store` (`Acquire`/`Renew`/`SaveCredentials`/`Release`), `Provider`-keyed accounts (`MaxConcurrent = 1` default for file-based OAuth), `Pool` (`LeaseTTL` `2m` with renewal every `30s`, `DefaultCooldown` `5m`, `OneShot` multi-account/target failover within one shared `ctx` deadline vs non-replaying `Run`), revision-checked quarantine on `rules.AuthInvalidConfirmed` only, quarantine on credential write-back failure.
- [ ] `account/filestore`: `0700` directory, per-account `<id>.lock` (`flock`), single authoritative `0600` `<id>.json` atomic rename, passes every `account/storetest` scenario written in Phase 0 (contention, lease expiry, renewal failure, stale revision, crash during commit, corrupt record).
- [ ] `cmd/aicli-auth` (`login` in a temp `HOME`, `add-key`, `import-dir`, `list`, `check`, `enable`, `disable`, `clear-cooldown`, `remove`) wired into `Makefile` `tools`; `--account-store` and `--account` wired into `cmd/aicli-run`.
- [ ] Tests: two-worker OAuth lease contention, stale-revision auth failure ignored after refresh, 429 cooldown failover in `OneShot`, no replay on started agentic/resumed `Run`, fast fail with `RetryAfter` when pool exhausted, no secret printed by `aicli-auth list`; lease lost mid-run stops the CLI without failover; `SaveCredentials` failure quarantines; `login`/`import-dir` leave `$HOME` unchanged and write nothing on failure; `check`, `enable`, `disable`, `clear-cooldown`, `remove` behave as in [specs.md](specs.md).

## Phase 6: Documentation & `v0.4.0` release

- [ ] Update `docs/aicli-run.md`, `docs/host-runtime.md`, `docs/cli/*.md` (switching planned notes to shipped behavior), `README.md`, and add `docs/accounts.md` (`account.Store` DB integration, OAuth lease & mid-refresh `SIGKILL` boundary, `0700`/`0600` vs encryption at rest, `aicli-auth` workflow).
- [ ] Migration notes for eval harness wrappers and downstream Go service adapters (`go 1.27.5` prerequisite, `ErrorKind` values, structured-output outcome changes, and V19 if approved).
- [ ] `make verify` green; maintainer reviews, commits, and tags `v0.4.0`.
