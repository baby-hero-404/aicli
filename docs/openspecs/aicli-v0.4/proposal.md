# Proposal: aicli v0.4.0 — clean evals, strict one-shot LLM adapter, and account rotation

Status: pending approval

Builds on `v0.3.3` ([aicli-run](../aicli-run/proposal.md), [aicli-run-session](../aicli-run-session/proposal.md)) plus the staged `*_notools` profile change, which is committed on its own before work here starts. Architectural comparison and Phase 0 gate rationale are in [research.md](research.md).

> **Approval gate:** Approve **Phase 0** ([tasks.md](tasks.md)) first. Freeze Phases 1–6 only after Phase 0 passes the four exit gates listed at the end of this file: (1) a CLI/version/model lockdown matrix proven on real binaries, (2) the Docker and OS behavior the runtimes rely on, (3) a resume contract that never replays a turn, and (4) a locked single-owner OAuth lease contract.

## Problem

`aicli` has two headless callers today — an evaluation harness (`aicli-run`) that grades full agent runs, and a Go service adapter that calls a CLI as a pure text/JSON model with tools disabled — and both want to rotate across multiple logged-in accounts and models without hardcoding credentials in `$HOME`. In `v0.3.3` three sets of gaps block them:

1. **Agentic / eval runs pollute the workspace, misclassify Codex turns, and drop metadata.** `run.Runner` writes `<workspace>/.aicli/prompt.md` during the run (`git status` sees `?? .aicli/`), `aicli-run` has no `--ro-mount`, `--network`, or `--env`, passive Codex runs without `OnEvent` scan assistant text for `"429"` / `"rate limit"` (and feed live `stdout` into the repeated-line watchdog) causing false `quota_exceeded` / `loop_killed`, stdout and stderr are merged into one `trace.log`, and `run.json` lacks session ID, telemetry, image digest, and actual argv.
2. **One-shot text runs (`*_notools`) are neither shell-free nor strictly bounded.** Even with `PromptViaStdin`, `run.Runner` still writes `prompt.md` to disk and wraps execution in `bash -lc`. Unverified profiles (`antigravity_notools`) still carry `NoTools: true` without pinned-version proof that tools and MCP cannot fire. Timeouts send `SIGKILL` without `SIGTERM` first, stdout/stderr have no `1 MiB` cap, `Result.Error` embeds raw CLI output lines, callers must parse event streams themselves to get the final answer, and auth cannot easily point at a dedicated `cli-auth` volume instead of `$HOME`.
3. **Single-account `$HOME` login does not scale.** `aicli-run` only reads one login from the invoking user's `$HOME` and only for profiles with plain `CredentialFiles`. There is no application-agnostic store or CLI to capture multiple accounts (file-based OAuth or API keys), coordinate single-use OAuth refresh tokens across concurrent workers, rotate across accounts and models, quarantine broken logins safely by revision, or cool down rate-limited accounts.

## Goal

After `v0.4.0`:
- **Eval / agentic mode** keeps `/workspace` untouched, mounts external inputs outside `$HOME` read-only, classifies structured profiles without scanning assistant text or killing repeated tool output on live `stdout`, separates `stdout.log` / `stderr.log` / `trace.log` / `events.jsonl`, and writes a complete `run.json` v2.
- **One-shot strict mode (`run.OneShot`)** builds argv internally from verified, version-pinned `*_notools` profiles, executes the binary directly without a shell, pipes the prompt once from memory over stdin and closes stdin, isolates each turn in a fresh temp dir and minimal allowlisted env, caps stdout and stderr at `1 MiB` each, stops process groups with `SIGTERM` then `SIGKILL` (default `180s` total request budget), returns only the extracted `FinalMessage` plus a sanitized `ErrorKind` (`auth`, `quota`, `timeout`, `error`; empty on success) with zero prompt or raw output in errors or logs, and optionally forwards a JSON Schema hint. Callers map `ErrorKind` to their own error codes.
- **Account store & rotation (`account`, `cmd/aicli-auth`)** lets CLI users store multiple logins in a `0700` local directory and Go services plug in their own database via `account.Store`, acquiring a per-account lease before OAuth runs, sharing credentials by `CredentialProvider`, and rotating stateless `OneShot` calls across accounts and models with atomic token-refresh write-back, quota cooldown failover, and revision-scoped auth quarantine.

## Where the boundary sits

| aicli owns | The caller (eval adapter or host Go application) owns |
| --- | --- |
| Sandbox isolation, direct exec, mounts, network, process-group `SIGTERM`→`SIGKILL`, per-stream `1 MiB` cap | Eval directory layout (`turn-N/`, `git-status-*.txt`, rebuilding `output.md` for a grader) |
| Verified `*_notools` version guard, event decoding, `FinalMessage` extraction, optional CLI schema flag | Go-side JSON Schema validation of `FinalMessage` and domain error handling |
| `ErrorKind` (`auth`, `quota`, `timeout`, `error`) and sanitized `SafeError` | Mapping `ErrorKind` to the caller's own error codes |
| `account.Store` interface, local `0700` `filestore`, OAuth leases, `aicli-auth`, and `account.Pool` | Its own database-backed implementation of `account.Store` and any ownership model for accounts |

## Already decided by the maintainer (2026-12-18)

| Topic | Decision |
| --- | --- |
| Version and scope | `v0.4.0` includes all eval fixes listed under Problem 1, strict one-shot MVP requirements, and the multi-account login store + account/model rotation pool, gated by Phase 0 live verification first. |
| Staged `*_notools` work | Committed first as its own change; `v0.4.0` builds on top of it. |
| Go toolchain version | **Keep the `go` directive at its current value (`go 1.27.5` in the staged `go.mod`) or newer; never downgrade.** Downstream callers on an older Go toolchain must upgrade their toolchain / builder image before pinning `aicli v0.4.0`. |
| Purpose-separated modes | Strict limits (`180s` timeout, `1 MiB` per stream, sanitized errors/logs without raw output, `FinalMessage`) live in an explicit `OneShot` / strict mode for the LLM adapter; agentic runs keep the `5h` default timeout and full logs for evals. |
| Unproven `*_notools` profiles | Mandatory pinned CLI version + real-binary tool/MCP verification test; any profile not yet proven on a real binary (`antigravity_notools` today) has `NoTools: false` by default. |
| State directory & `--ro-mount` | Per-run state dir outside `/workspace` (`/run/aicli` read-only in Docker, `<RunRoot>/<task>/state` on host). **`--ro-mount` strictly forbids any path at, covering, or inside the host user's `$HOME`** (preserving `CLAUDE.md`; callers stage skills outside `$HOME`). |
| `aicli-run` output files | Keep `trace.log`; add `stdout.log`, `stderr.log`, and `events.jsonl` (session ID stripped from normalized events; raw vendor `stdout.log` may still carry vendor IDs). |
| Account storage & replay | Application-agnostic `account.Store` Go interface + zero-dependency `0700` local file store (`account/filestore`) with per-account OAuth leases (`MaxConcurrent = 1` for refresh-token files) and single-file atomic commits. Cross-account/cross-profile `Targets` failover applies **only** to stateless `OneShot` runs within a single caller deadline budget, never to started agentic or resumed turns. |

## Proposed decisions

Details are in [design.md](design.md); testable scenarios and failure paths in [specs.md](specs.md). The IDs (V1–V19) are trace labels used by the other files.

### Eval / agentic runs

| ID | Decision | Rejected alternative and why |
| --- | --- | --- |
| V1 | **External state directory.** Prompt files (when used), context files, output schemas, and Codex catalogs live in a per-run host temp directory outside `/workspace`, mounted read-only at `/run/aicli` in containers. | Keeping `.aicli/` in `/workspace`: pollutes `git status` and lets the agent read/overwrite state. |
| V2 | **Decode structured stdout even without a caller callback.** Whenever the profile emits JSON/JSONL, aicli decodes it (new Codex and Claude decoders alongside the existing `agy` one) without changing argv. | Regex checks on raw stdout: misses telemetry, session ID, and the final answer. |
| V3 | **Classify structured runs from the stream, not from text.** For JSON/JSONL output, the repeated-line watchdog watches only stderr; success requires a "turn completed" event, exit 0 and no kill; truncated or malformed JSON fails instead of falling back to plain text; failure reasons are read only from stderr and decoder error events. | Post-run classification alone: the live watchdog can kill repeated tool output before the turn completes, and a plain-text fallback disguises broken JSON as success. |
| V4 | **`--ro-mount HOST:CONTAINER`** on `aicli-run`, plus generic mount-target collision checks. Any source at, above or inside host `$HOME` is rejected. | Allowing `$HOME` subdirectories or copying skills into `/workspace`: weakens the `$HOME` rule or pollutes `git status`. |
| V5 | **Separate `stdout.log`, `stderr.log`, `trace.log`, and `events.jsonl`**, written in real time and scrubbed of secrets. | Splitting `trace.log` after exit: stream origin is already lost. |
| V6 | **`run.json` schema 2 (additive only).** Adds argv, error kind, session ID, account, model, tool versions, telemetry, image digest, network mode, mounts, env names and skipped-line count (full list in [specs.md](specs.md)). | Separate `manifest.json`: two files to keep in sync. |
| V7 | **`--network none\|bridge` and `--env NAME=VALUE`** on `aicli-run`, with a denylist protecting `HOME`, `PATH`, state vars, `AICLI_*`, `LD_*`, and login vars. | Unchecked `--env`: can redirect CLI state into `/workspace` or hijack dynamic linking. |
| V8 | **Login through environment variables (`CredentialEnv`, `--pass-env NAME`).** Profiles declare which API-key variables they accept; these work with network enabled and are added to redaction automatically. | Reusing `SecretEnv`: it rightly forbids network egress to protect app secrets. |
| V9 | **Codex resume that cannot silently start fresh.** `aicli-run --resume ID` builds `codex exec resume … <id>`, succeeds only when the stream positively reports the same session ID, and pins the account that ran turn 1. | Accepting a missing ID or switching accounts: can start a new conversation unnoticed or mix vendor state across accounts. |
| V19 | **Drop `--full-auto` from `openai_codex`, only if Phase 0 shows Codex 0.177.0 still runs unattended in the sandbox without it.** Phase 0 records the evidence; if dropping it breaks unattended runs, the flag stays and this row is withdrawn. | Dropping it unconditionally now: research.md treats it as a Phase 0 decision, and it changes agentic behavior for existing callers. |

### Strict one-shot mode

| ID | Decision | Rejected alternative and why |
| --- | --- | --- |
| V10 | **Pinned-version gate and real-binary lockdown test for `*_notools`.** Before a run, aicli checks the resolved binary's version against `Profile.PinnedVersion` (the check does not count as a healthy run for tool rollback, and its result is cached per binary). `aicli-tools verify-notools` proves with canary files that no tool or MCP server can fire. Unproven profiles keep `NoTools: false`. | Running `--version` as a normal run (resets rollback counters), or trusting `--sandbox read-only` / mock tests. |
| V11 | **No shell, no prompt file.** `Runner` builds argv itself from the allowlisted profile plus typed `Model` and `OutputSchema` fields, runs the binary directly, pipes the prompt from memory and closes stdin. `Model` and `OutputSchema` are set only by trusted Go code, never from client input. | Mutating `req.Args` outside `Runner` (breaks the `NoTools` guard), or `< prompt.md` redirection (needs `bash -lc` and a file on disk). |
| V12 | **One explicit login source per run.** `--account-store`, `--auth-dir` (`CredentialDir`) and `--pass-env` are mutually exclusive; with none of them, host login files are used as in `v0.3.3`. Login files are copied into each run's private `HOME`, never shared in place. | A precedence order between explicit flags: silently ignores a flag the user typed. Mounting `cli-auth` as `$HOME`: concurrent runs corrupt state. |
| V13 | **`SIGTERM`, then `SIGKILL` after a `3s` grace, for the whole process group; `180s` total budget for `OneShot`.** The grace runs after the deadline fires, so the worst case is about `183s`. Retries never reset the budget. | Immediate `SIGKILL` (`v0.3.3`): skips cleanup. Resetting `180s` per retry multiplies tail latency. |
| V14 | **`1 MiB` cap per stream in `OneShot`.** Going over the cap kills the process and fails the run. | Truncating silently and returning success: hands partial JSON to the caller as if complete. |
| V15 | **Sanitized results.** `Result.ErrorKind` is one of `""`, `auth`, `quota`, `timeout`, `error`. In `OneShot`, neither the error text nor any log line contains the prompt or raw CLI output; `FinalMessage` holds only the final answer; an optional `OutputSchema` is passed to CLIs that support it. | Embedding the last output line in `Result.Error` (`v0.3.3`): can leak prompt echoes or model output into logs. |

### Multiple accounts

| ID | Decision | Rejected alternative and why |
| --- | --- | --- |
| V16 | **Account store and `aicli-auth`.** Accounts are keyed by credential provider (one Codex login serves both `openai_codex` and `openai_codex_notools`) and stored one file per account, written atomically with `0600` permissions. `aicli-auth login` runs the vendor login in a fresh temporary `HOME`, never the user's own. | Two files per account: split writes on crash. One login per profile: two profiles redeem one single-use refresh token. |
| V17 | **Lease before launch, with expiry and renewal.** A worker must hold a lease on an OAuth account before starting the CLI (one lease at a time for file-based OAuth). Leases last `2m` and are renewed every `30s` while the CLI runs; if renewal fails, the run is stopped and not retried elsewhere. A crashed worker's lease simply expires. | Post-run compare-and-swap alone: two workers can redeem one refresh token concurrently. Leases without expiry: a crash locks the account forever. |
| V18 | **Rotation rules.** Only stateless `OneShot` calls fail over, and only on quota or a confirmed dead login, within one shared deadline. Quota cools down the model (or the account) until the CLI's stated reset time, else for `5m`. A dead login is quarantined only if the stored credential has not been refreshed since the run started. If saving a refreshed token fails, the account is quarantined for re-login. | Replaying agentic turns: repeats side effects. Quarantining on any 401: disables good accounts. |

## What changes for existing callers

- **Go toolchain:** the `go` directive is `go 1.27.5`. Downstream projects on an older Go must upgrade before bumping `aicli`.
- **Workspace state path:** `/workspace/.aicli/` is gone; custom `sandbox.Runtime` implementations must populate `Layout.State` and honor `CommandRequest.StateDir` and `Stdin`.
- **`antigravity_notools`:** `NoTools` becomes `false` until verified on a pinned `agy` binary, so `sandbox/host` with `AllowTools: false` refuses it rather than making an unproven safety claim.
- **`profile.ResumeArgs`:** replaced by `profile.ResumeInvocation` (pre-1.0 minor bump).
- **Structured-output outcomes:** a JSON/JSONL run whose stream is truncated or contains non-JSON lines now fails, where `v0.3.3` fell back to plain-text classification and could report success. A resumed run that does not report its session ID now fails.
- **`openai_codex`:** the Docker base image moves from Codex `0.165.0` to `0.177.0`, and `--full-auto` is dropped if Phase 0 confirms it is safe (V19).
- **`aicli-run` CLI:** every `v0.3.3` flag keeps its meaning; `run.json` only adds fields. Outcomes can still differ because of the two items above.

## Risks

- **Grandchildren escaping process groups on `sandbox/host`.** If a CLI child calls `setsid()`, `-pgid` on the host OS does not reach the new session (unlike Docker's PID cgroup). Mitigated on Linux with `Pdeathsig: SIGKILL` + process-group `SIGTERM`→`SIGKILL`, and documented as a non-container boundary limit (`sandbox/host` runs only verified `NoTools` profiles under a dedicated OS user).
- **Codex `-C` read-only state directory.** Verified in Phase 0; if Codex requires writes inside `-C`, `openai_codex_notools` mounts an isolated ephemeral writable state dir (still outside `/workspace` and fresh per turn).
- **Crash mid-refresh on single-use OAuth tokens.** If a process is `SIGKILL`ed after the provider rotates a refresh token in flight but before `aicli` reads back the updated login files, client-side leases/CAS cannot recover the unpersisted token; the account will require re-login.
- **Lease renewal stops a healthy run.** If the store is unreachable for more than one lease period (`2m`), V17 stops the run to protect the refresh token. A caller with a flaky database will see these as `error` failures.

## Phase 0 exit gates (must be answered by live checks before Phase 1)

1. **CLI/version/model lockdown matrix:** exact pinned versions and decoy-workspace canary proof for `openai_codex_notools` (`0.177.0`) and `claude_code_notools`; evidence for or against dropping `--full-auto` from `openai_codex` (V19); and, separately, whether `agy 1.4.10` supports reusable file login for Docker agentic runs, while `antigravity_notools` stays `NoTools: false`.
2. **Docker and OS behavior:** `0600` credential staging with matching and mismatched image/host UIDs, a custom image `ENTRYPOINT` with direct exec, stdin EOF through the Docker attach stream, `ContainerStop` delivering `SIGTERM` before `SIGKILL`, and whether Codex `-C` works on a read-only directory.
3. **Resume contract:** a recorded two-turn Codex `exec resume` run with `--session-dir`, and fixtures showing where each structured CLI reports its session ID, so positive confirmation (V9) can be tested.
4. **OAuth lease contract:** for each CLI, a record of whether and when it rewrites its login file during a run; and the `account/storetest` scenarios (two-worker contention, lease expiry, stale-revision quarantine, crash during commit) written down as the contract Phase 5 must pass.
