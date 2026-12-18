# Technical Report: Lessons from `oh-my-pi` for `aicli v0.4.0`

Status: pending approval

## Conclusion and Recommended Decision

`aicli v0.4.0` has a viable implementation path, **but the full `v0.4.0` contract should not be frozen for blind implementation before Phase 0 runs**. `aicli` should remain a sandboxed runner for vendor CLIs (`codex`, `claude`, `agy`), not a clone of `oh-my-pi` (`omp`).

From `oh-my-pi`, `aicli` should adopt three architectural patterns:
1. **Separate target selection (`profile` + `model`) from credential selection (`account`).**
2. **Bind stateful sessions to `(profile, account_id, vendor_session_id)`** and forbid replaying turns that may already have caused side effects.
3. **Coordinate OAuth token ownership with a per-account lease *before* launching a CLI**, rather than relying only on post-run file locks or compare-and-swap (CAS) writes.

**Decision requested now:** Approve **Phase 0** ([tasks.md](tasks.md)) first. Lock Phases 1–6 only after Phase 0 passes four exit gates (listed at the end of [proposal.md](proposal.md)): (1) a verified CLI/version/model lockdown matrix on real binaries, (2) the Docker and OS behavior the runtimes rely on, (3) a non-replaying resume contract, and (4) a locked single-owner OAuth lease contract.

## Scope and Evidence Boundary

- **Reviewed in this repository:** [proposal.md](proposal.md), [design.md](design.md), [specs.md](specs.md), [tasks.md](tasks.md), [profile/profile.go](../../../profile/profile.go), [run/run.go](../../../run/run.go), [run/events.go](../../../run/events.go), [sandbox/internal/watch/watch.go](../../../sandbox/internal/watch/watch.go), [sandbox/docker/docker.go](../../../sandbox/docker/docker.go), [toolchain/runtime.go](../../../toolchain/runtime.go), [toolchain/health.go](../../../toolchain/health.go), [conversation/turn.go](../../../conversation/turn.go), [docker/base/Dockerfile](../../../docker/base/Dockerfile), and [docs/cli/](../../cli/README.md).
- **Compared against:** reference checkout of `@oh-my-pi/pi-ai` `19.4.11` (`packages/ai/package.json`).
- **Confidence:** High for code-traced call paths in both repositories. **Not yet verified live:** vendor CLI runtime behavior on `codex-cli 0.177.0`, `claude 2.1.312`, and `agy 1.4.10`, real OAuth refresh rotation under contention, and Docker UID `0600` credential staging across mismatched host/image UIDs. No live credentials were opened and no tests were executed for this report.

---

## 1. How `oh-my-pi` Actually Uses CLIs and Models

`omp` is an agent CLI with its own tool loop, not a thin wrapper around `codex`, `claude`, and `agy`. Two boundaries must be kept distinct: how callers invoke `omp`, and how `omp` invokes model providers.

### 1.1 How applications invoke `omp`

Reference invocations (`docs/cli-reference.md`, `docs/rpc.md` in `oh-my-pi`):

```bash
omp --profile work login openai-codex
omp --profile work --no-session -p < prompt.md
omp --profile work --no-session --mode json -p < prompt.md > events.jsonl
omp --profile work --mode rpc
```

| Mode | Contract | Lesson for `aicli` |
| --- | --- | --- |
| `-p` (`--print`) | Reads non-TTY stdin until EOF, executes one turn, prints final text on `stdout` and progress/diagnostics on `stderr`, then exits. No trailing `-` marker needed. | Keep `stdout` pure for parsers; keep `stderr` separate for diagnostics and error classification. |
| `--mode json` | Headless execution emitting a stream of JSONL events on `stdout`, not a single JSON summary object. | Require a terminal completion event (`turn.completed` / `result`), not just `exit 0` or valid partial JSON lines. |
| `--mode rpc` | Long-lived process taking JSONL commands on `stdin` and emitting `ready`, ID-correlated responses, and events on `stdout` (custom framing, not JSON-RPC 2.0; prompt ack is distinct from final turn result). | Matches `aicli`'s split between one-shot `Run`/`OneShot` and warm `StartSession`. |

Two benchmarks inside `oh-my-pi` illustrate why `aicli v0.4.0` needs separate contracts for **evaluation runs** and **strict one-shot LLM calls**:
- **Harbor adapter** (`packages/metaharness/agent/omp_local.py`) runs `omp --print --mode json --no-session` via a shell and merges `stderr` into the benchmark trace.
- **Terminal-Bench** (`packages/metaharness/src/tb/trial.ts`) drives a long-lived process inside a VM via `RpcClient`.

`aicli` should preserve the two-mode split (`aicli-run` agentic/eval vs `Runner.OneShot` strict adapter), and **never** merge `2>&1` into a strict JSON/JSONL parser channel.

### 1.2 How `omp` calls providers

| Provider path in `omp` | What `omp` actually executes | Implication for `aicli` |
| --- | --- | --- |
| **Codex** (`packages/ai/src/stream.ts`, `providers/openai-codex-responses.ts`) | Calls the HTTP Responses endpoint directly from TypeScript (`POST`). Does **not** spawn `codex exec`. | Useful reference for account routing and error taxonomy only. Cannot be used as evidence for `codex exec` argv order, JSONL schema, or `~/.codex/auth.json` behavior. |
| **Claude** (`packages/ai/src/providers/anthropic.ts`) | Calls the Anthropic TypeScript SDK (`messages.create` / `beta.messages.create`). Does **not** spawn `claude -p` on the inspected inference path. | Live tests against the pinned `claude` CLI binary remain mandatory for `--tools ""`, `--strict-mcp-config`, `--bare`, and JSON envelopes. |
| **Antigravity** (`packages/ai/src/providers/antigravity-cli.ts`, `antigravity-cli/acp.ts`) | Spawns `agy acp` directly via argv and stdio pipes, stages an isolated credential directory per account, keys warm processes by `(account, session)`, and tears down the process if the session's account changes. | Closest precedent to `aicli`. Adopt per-account isolated staging and account-bound session lifecycle. Do **not** treat `agy acp` as proof that `agy -p` disables tools: `omp`'s ACP bridge exposes MCP and broad permissions. |
| **`--from-claude`, `--from-codex`, `--from-agy`** (`packages/coding-agent/src/main.ts`) | Transcript importers that convert saved history into `omp`'s format; they do **not** spawn the vendor binary to resume a native session. | Native CLI resume in `aicli` (`codex exec resume`, `claude --resume`, `agy --conversation`) still relies on each vendor's own `StateDirs`. |

**Spike candidate for Phase 0 (`agy` multi-account login):** `omp` runs `agy` login inside a private temporary directory, exports file-based credentials, and stages them per account with a lock and atomic rename (`registry/oauth/antigravity-cli.ts`, `providers/antigravity-cli/credentials.ts`). However, `omp` targets **`agy 1.5.9`**, whereas [docker/base/Dockerfile](../../../docker/base/Dockerfile#L26) currently pins **`agy 1.4.10`**. Phase 0 must test on the actual pinned version without assuming `1.5.9` flags or scraping internal `agy` databases.

---

## 2. What `omp` Stores vs What `aicli v0.4.0` Should Store

| Data | How `omp` stores it | `aicli v0.4.0` contract |
| --- | --- | --- |
| **Credentials** | `~/.omp/agent/agent.db` (SQLite): credential kind, provider, payload (optionally encrypted via OS keyring key), identity, disabled flag; named profiles can relocate the dir (`docs/providers.md`, `auth/sqlite-credential-store.ts`). | Keep application-agnostic `account.Store` + zero-dependency Go `account/filestore` (no SQLite/CGo driver). Separate stable `Account.ID` from rotatable token payloads. Group accounts by `Profile.CredentialProvider` (`cli:codex`, `cli:claude`, `cli:antigravity`) so `openai_codex` and `openai_codex_notools` share **one** OAuth record instead of duplicating a single-use refresh token. Document clearly that `0700`/`0600` permissions are local filesystem access control, not encryption at rest. |
| **Routing & quota blocks** | Persistent blocks keyed by `(credential, provider, scope)`; session affinity pins by stable credential ID rather than pool index; round-robin cursor is in-memory (`sqlite-credential-store.ts`, `auth/affinity.ts`, `auth/select.ts`). | Persist `CooldownUntil`, `ModelCooldowns`, and `AuthInvalid` by stable `Account.ID`. Update reservation state (`LastSelectedAt` / active lease) atomically inside `Store.Acquire` so multi-process callers distribute load fairly instead of racing on post-run `LastUsedAt`. |
| **Sessions & transcripts** | `sessions/<encoded-cwd>/<timestamp>_<sessionId>.jsonl` tree plus separate `history.db` (`docs/session.md`). | Keep vendor `SessionDir` as opaque CLI-owned state required for native resume; `events.jsonl` and `run.json` are observability artifacts, not a replacement for `SessionDir`. Bind every resumable session to `(Profile, AccountID, SessionID)`. |

### Critical storage correction: OAuth refresh lease vs post-run CAS

Post-run `SaveCredentials(expectedRev)` + short file locks prevent a stale write from overwriting a newer file, **but do not stop two concurrent CLI processes from reading and redeeming the same single-use OAuth refresh token before either exits**. `omp` solves this by acquiring a per-credential lease *before* refreshing, re-reading the record under the lease, and conditioning writes/disables on the current revision (`packages/ai/src/auth/refresh.ts`).

Because `aicli` cannot intercept when a vendor binary decides to refresh its token mid-run:
- **Default concurrency for file-based OAuth accounts (`len(Credentials.Files) > 0`) is `MaxConcurrent = 1` active lease per account.** API-key accounts (`CredentialEnv` only) allow concurrent leases.
- `filestore` uses a **per-account lock/lease** (`<account-id>.lock`) and a **single authoritative file** (`<account-id>.json`, mode `0600`) containing metadata, credentials, and `Revision`, committed via temp file + `fsync` + single `os.Rename`.
- An `AuthInvalidConfirmed` failure from `rev N` only quarantines the account if the store is still at `rev N`.
- Known boundary (documented, not hidden): if a worker process receives `SIGKILL` *after* the upstream provider rotates a single-use refresh token in flight but *before* the CLI finishes writing or `aicli` reads back `UpdatedCredentialFiles`, no client-side CAS can recover the lost token; the account will require re-login.

---

## 3. Routing and Replay Safety

In `omp`, resolving the model/role is separate from filtering eligible accounts, and the turn-recovery layer refuses automatic replay once content or side-effecting tool calls have been emitted (`auth/select.ts`, `session/retry-fallback-chains.ts`, `session/turn-recovery.ts`).

Unlike `omp`, `aicli` supervises an opaque vendor subprocess: "no event received yet" is **not** proof that a tool-enabled CLI has not touched `/workspace`. Therefore:
- Trusted server code supplies an explicit ordered `Targets []Target{{Profile, Model}}` list. `account.Pool` performs no dynamic model discovery and accepts no raw argv/endpoints from untrusted clients (preserving [conversation/turn.go](../../../conversation/turn.go#L202-L231)).
- **Replay / failover matrix:**

| Attempt outcome | `Pool.OneShot` (stateless, verified `NoTools`) | `Pool.Run` (agentic or `--resume`) |
| --- | --- | --- |
| Terminal success (`TurnCompleted && exit 0 && !killed`) | Return result + actual `(AccountID, Profile, Model)`. | Return result + actual `(AccountID, Profile, Model)`. |
| `QuotaExceeded` (verified signal) | Record model or account cooldown; try next healthy account in current `Target`, then next `Target` within caller's remaining `ctx` deadline. | Record cooldown; **do not auto-replay** once the subprocess started (only pre-launch selection skips cooled-down accounts). |
| `AuthInvalidConfirmed` | Quarantine `expectedRev` (not generic 401/model-permission errors); fail over to next account/target. | Quarantine `expectedRev`; **do not auto-replay** a started or resumed turn onto a different account. |
| Timeout, context cancel, `1 MiB` output limit, truncated stream, unclassified exit | Fail immediately; never burn another account. Timeout budget (`180s` default) covers the **entire** `Pool.OneShot` call, never reset per retry. | Fail immediately; never switch accounts. |

---

## 4. Six Spec Corrections Folded into `aicli v0.4.0`

Verifying the review against current code surfaced six concrete issues that are updated directly in [proposal.md](proposal.md), [design.md](design.md), [specs.md](specs.md), and [tasks.md](tasks.md):

1. **Bind `NoTools` guardrail to the actual constructed argv ([run/run.go](../../../run/run.go#L176-L185)).**
   `registryRun` currently returns `""` whenever `req.Args` differs from `p.Args`, which would trip `sandbox/host`'s `ErrToolsNotAllowed` as soon as `WithModel` or `OutputSchema` inserts flags. Fix: `Runner` accepts typed `Request.Model` and `Request.OutputSchema` fields, validates `req.Args` against `p.Args` *before* inserting those profile-owned flags at verified positions, and allows profile-owned empty flag arguments (`--tools ""`, `--setting-sources ""`, `-p ""`) while rejecting empty positional prompts. Both the `--version` check and the run resolve the **exact same executable path** once.
2. **Prevent live loop-watchdog false kills and reject truncated structured streams ([sandbox/internal/watch/watch.go](../../../sandbox/internal/watch/watch.go#L74-L109), [run/run.go](../../../run/run.go#L484-L542)).**
   Skipping `DetectLoop` in post-run `classify()` is insufficient because `watch.LoopDetector` watches live `stdout` inside `sandbox/docker` and `sandbox/host` and kills the process before `turn.completed` if tool output repeats 50 identical lines. Fix: when structured stdout decoding is active, `CommandRequest.StructuredStdout` detaches `LoopDetector` from `stdout` (keeping `Activity` idle tracking on both streams and `LoopDetector` on `stderr`), requires `TurnCompleted == true` for `Success == true`, and removes the "20 non-JSON lines → plain-text fallback" for invocations configured to emit JSON/JSONL (truncated or non-JSON stdout on a structured run fails with `Success: false`, `ErrorKindError`).
3. **Require positive session-ID confirmation and account affinity on resume ([run/events.go](../../../run/events.go#L84-L101)).**
   Today `eventSink` flags `SessionMismatch` only when a *different* non-empty ID appears; an omitted ID passes silently. Fix: when `ResumeSessionID != ""` on a structured run, `sessionID == ""` at exit also fails (`SessionMismatch` / unconfirmed resume); resumed runs pin the originating `AccountID`; `aicli-run` keeps `-- <args>` backwards-compatible alongside `--resume`.
4. **Separate atomic storage commit, OAuth refresh lease, and fair selection in `account`.**
   Replace the two-file `account.json` + `creds.json` draft with one `0600` `<account-id>.json` committed by a single `os.Rename` under `<account-id>.lock`, add `Store.Acquire` / `Release` leases (`MaxConcurrent = 1` for file-based OAuth, revision-checked quarantine), key accounts by `CredentialProvider`, and make `aicli-run` login sources mutually exclusive (proposal V12).
5. **Keep `$HOME` completely off `--ro-mount` and define deadline/UID rules ([CLAUDE.md](../../../CLAUDE.md), [sandbox/docker/docker.go](../../../sandbox/docker/docker.go#L248-L315)).**
   Do **not** relax `CLAUDE.md` to allow `--ro-mount` under the host user's `$HOME`; callers stage skills outside `$HOME` first. Prefer `0600` private credential staging and test UID mismatch explicitly in Phase 0. Fix the `180s` `OneShot` budget as the total wall-clock context deadline, with `KillGrace` (`3s`) running during teardown once the deadline fires.
6. **Exclude `--version` probes from `toolchain` health rollback ([toolchain/runtime.go](../../../toolchain/runtime.go#L142-L166), [toolchain/health.go](../../../toolchain/health.go#L268-L295)).**
   `toolchain.Runtime` treats every `exit 0` mentioning a mounted tool binary as a healthy run and resets `Failures = 0`. A synthetic `<cli> --version` probe before a failing run would prevent automatic rollback of a broken probation release. Fix: `CommandRequest.InternalProbe = true` bypasses `toolchain` health reporting, and `run.json` records both the actual executed tool version and resolved container image ID/digest.

---

## 5. Phase 0 Research Plan and Required Exit Evidence

| Priority & Target | Live Spike to Execute | Evidence Required Before Phase 1 |
| --- | --- | --- |
| **P0 — Codex** (`0.177.0` vs image `0.165.0`) | Direct exec (no shell), stdin EOF, `-C` on read-only `/run/aicli`, private `catalog.json` tool lockdown with `-m <model>`, `--output-schema`, `CODEX_API_KEY` vs `auth.json`. Separate 2-turn Docker test of `exec resume` with `--session-dir`. | Scrubbed JSONL fixtures (success, auth error, quota error, truncated stream, 2-turn resume). Evidence for the maintainer's decision on removing `--full-auto` from `openai_codex` (proposal V19), and confirmation that bumping `docker/base/Dockerfile` `CODEX_VERSION` from `0.165.0` to `0.177.0` works. |
| **P0 — Claude** (`2.1.312` or new pin) | Test subscription login file, `ANTHROPIC_API_KEY` (`--bare`), OAuth env var, `--output-format json` (`is_error`) and `stream-json` (`type: "result"`), `--json-schema`. Run inside decoy workspace containing `.mcp.json`, `.claude/` settings/hooks/skills, and `CLAUDE.md`. | Exact `PinnedVersion` and argv for `claude_code_notools` with canary proof that zero tools, hooks, skills, or MCP servers load (not merely the model claiming it lacks tools). Scrubbed error & success fixtures. |
| **P0 — Antigravity** (`1.4.10` pin) | Split two independent checks in an isolated disposable `HOME`: (1) can login files be staged and reused across containers without `$HOME`? (2) does `agy -p` / `stream-json` have a flag set that truly blocks all tools and `.agents/mcp_config.json`? | If (1) passes: enable `antigravity` in `account.Store` / `aicli-run` for Docker agentic runs. If (1) fails: `antigravity` stays out of `account.Store` and keeps host-file login only. Unless (2) passes, `antigravity_notools` keeps `NoTools: false` (ineligible for `OneShot`). |
| **P0 — Runtimes** (`host` & `docker`) | Check on real Docker the platform behavior the design relies on: `0600` credential staging with matching and mismatched UIDs, custom `ENTRYPOINT` with direct exec, stdin EOF through attach, `ContainerStop` delivering `SIGTERM` before `SIGKILL`, Codex `-C` on a read-only directory. aicli's own kill and `1 MiB` logic is built and tested in Phase 2. | Recorded results for each check; decision whether `openai_codex_notools` needs an isolated writable temp state dir (`StateWritable`). |
| **P0 — OAuth lease contract** | Live: record whether and when each file-based OAuth CLI rewrites its login file during a run. Written contract (`account/storetest` scenarios): simultaneous `Acquire` on one OAuth account (`MaxConcurrent = 1`), lease expiry after a crashed holder, renewal failure, refresh rotation, stale-revision `AuthInvalidConfirmed`, simulated crash mid-write, write-back failure, all accounts in cooldown (fast fail with earliest `RetryAfter`). | Locked `account.Store` interface (`Acquire`/`Renew`/`SaveCredentials`/`Release`; outcomes are recorded by `Release`, there is no separate `RecordOutcome`) and single-file atomic `filestore` format. |

