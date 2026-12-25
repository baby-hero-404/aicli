# Technical Report: Lessons from `oh-my-pi` for `aicli v0.4.0`

Status: pending approval

## Conclusion and Recommended Decision

`aicli v0.4.0` has a viable implementation path, **but the full `v0.4.0` contract should not be frozen for blind implementation before Phase 0 runs**. `aicli` should remain a sandboxed runner for vendor CLIs (`codex`, `claude`, `agy`), not a clone of `oh-my-pi` (`omp`).

From `oh-my-pi`, `aicli` should adopt three architectural patterns:
1. **Separate target selection (`profile` + `model`) from credential selection (`account`).**
2. **Bind stateful sessions to `(profile, account_id, vendor_session_id)`** and forbid replaying turns that may already have caused side effects.
3. **Coordinate OAuth token ownership with a per-account lease *before* launching a CLI**, rather than relying only on post-run file locks or compare-and-swap (CAS) writes.

**Decision requested now:** Approve **Phase 0** ([tasks.md](tasks.md)) first. Lock Phases 1–7 only after Phase 0 passes four exit gates (listed at the end of [proposal.md](proposal.md)): (1) a verified CLI/version/model lockdown matrix on real binaries, (2) the Docker and OS behavior the runtimes rely on, (3) a non-replaying resume contract, and (4) a locked single-owner OAuth lease contract.

## Scope and Evidence Boundary

- **Reviewed in this repository:** [proposal.md](proposal.md), [design.md](design.md), [specs.md](specs.md), [tasks.md](tasks.md), [profile/profile.go](../../../profile/profile.go), [run/run.go](../../../run/run.go), [run/events.go](../../../run/events.go), [sandbox/internal/watch/watch.go](../../../sandbox/internal/watch/watch.go), [sandbox/docker/docker.go](../../../sandbox/docker/docker.go), [toolchain/runtime.go](../../../toolchain/runtime.go), [toolchain/health.go](../../../toolchain/health.go), [conversation/turn.go](../../../conversation/turn.go), [docker/base/Dockerfile](../../../docker/base/Dockerfile), and [docs/cli/](../../cli/README.md).
- **Compared against:** reference checkout of `@oh-my-pi/pi-ai` `19.4.11` (`packages/ai/package.json`).
- **Confidence:** High for code-traced call paths in both repositories. **Not yet verified live:** vendor CLI runtime behavior on `codex-cli 0.179.0`, `claude 2.1.312`, and `agy 1.6.1`, real OAuth refresh rotation under contention, and Docker UID `0600` credential staging across mismatched host/image UIDs. No live credentials were opened and no tests were executed for this report.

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

**Spike candidate for Phase 0 (`agy` multi-account login):** `omp` runs `agy` login inside a private temporary directory, exports file-based credentials, and stages them per account with a lock and atomic rename (`registry/oauth/antigravity-cli.ts`, `providers/antigravity-cli/credentials.ts`). However, `omp` targets **`agy 1.5.9`**, whereas [docker/base/Dockerfile](../../../docker/base/Dockerfile#L26) currently pins **`agy 1.6.1`**. Phase 0 must test on the actual pinned version without assuming `1.5.9` flags or scraping internal `agy` databases.

---

## 2. What `omp` Stores vs What `aicli v0.4.0` Should Store

| Data | How `omp` stores it | `aicli v0.4.0` contract |
| --- | --- | --- |
| **Credentials** | `~/.omp/agent/agent.db` (SQLite): credential kind, provider, payload (optionally encrypted via OS keyring key), identity, disabled flag; named profiles can relocate the dir (`docs/providers.md`, `auth/sqlite-credential-store.ts`). | Keep application-agnostic `account.Store` + zero-dependency Go `account/filestore` (no SQLite/CGo driver). Separate stable `Account.ID` from rotatable token payloads. Group accounts by `Profile.CredentialProvider` (`cli:codex`, `cli:claude`, `cli:antigravity`) so `openai_codex` and `openai_codex_notools` share **one** OAuth record instead of duplicating a single-use refresh token. Document clearly that `0700`/`0600` permissions are local filesystem access control, not encryption at rest. |
| **Routing & quota blocks** | Persistent blocks keyed by `(credential, provider, scope)`; session affinity pins by stable credential ID rather than pool index; round-robin cursor is in-memory (`sqlite-credential-store.ts`, `auth/affinity.ts`, `auth/select.ts`). | Persist `CooldownUntil`, `ModelCooldowns`, and `AuthInvalid` by stable `Account.ID`. Update reservation state (`LastSelectedAt` / active lease) atomically inside `Store.Acquire` so multi-process callers distribute load fairly instead of racing on post-run `LastUsedAt`. |
| **Sessions & transcripts** | `sessions/<encoded-cwd>/<timestamp>_<sessionId>.jsonl` tree plus separate `history.db` (`docs/session.md`). | Keep vendor `SessionDir` as opaque CLI-owned state required for native resume; `events.jsonl` and `run.json` are observability artifacts, not a replacement for `SessionDir`. Bind every resumable session to `(Profile, AccountID, SessionID)`. |

### Vendor CLI login storage and reuse

Research checked on 2026-12-19 against vendor documentation, the OMP provider guide, and the OMP Antigravity issue history. The table describes documented behavior. Section 5 tracks verification against the pinned binaries.

| CLI | What sign-in saves and where | How a later invocation reuses it |
| --- | --- | --- |
| **Codex** | `codex login` with ChatGPT saves OAuth credentials. With `cli_auth_credentials_store = "file"`, the cache is `$CODEX_HOME/auth.json` (`~/.codex/auth.json` by default). `keyring` uses the OS credential store, `auto` prefers that store and falls back to the file, and the current documentation also lists an in-memory `ephemeral` mode. | Codex reads the configured store and refreshes ChatGPT tokens during use. Use `codex login status` under the same `CODEX_HOME` to check the active authentication method. OpenAI documents reusing the file cache in trusted headless environments. [OpenAI Codex authentication](https://learn.chatgpt.com/docs/auth?surface=cli#credential-storage) |
| **Claude Code** | `claude auth login` with a Claude subscription saves OAuth credentials. Linux uses `~/.claude/.credentials.json` (mode `0600`), Windows uses `%USERPROFILE%\.claude\.credentials.json`, and macOS uses Keychain with a file fallback when it cannot write to Keychain. `CLAUDE_CONFIG_DIR` relocates the file and scopes the macOS Keychain entry. | Later invocations use the saved login for the same configuration directory, subject to authentication precedence and expiry. `claude auth status` reports the active method and, since v2.1.268, `configDirectory`. The separate `loginExpiresAt` field starts at v2.1.318, above the v4 research pin of 2.1.312. [Claude Code authentication](https://code.claude.com/docs/en/authentication#credential-management), [CLI reference](https://code.claude.com/docs/en/cli-reference) |
| **Antigravity CLI** | Local `agy login` uses the OS credential store, such as Linux Secret Service over D-Bus, macOS Keychain, or Windows Credential Manager. In file-backed environments, CHIA v2.0.1 documents the OAuth refresh credential at `~/.gemini/antigravity-cli/antigravity-oauth-token`. File storage is environment- and version-dependent. | Native `agy` and `agy acp` can reuse a saved login. Use `agy login --status` to check it. The file-backed path and reuse across containers still need a live check with the pinned `agy 1.6.1`. [Google authentication](https://antigravity.google/docs/install/?tab=cli), [Google ACP guide](https://antigravity.google/docs/cli/acp/), [CHIA v2.0.1](https://docs.chialoops.ai/_/downloads/en/v2.0.1/pdf/#page=75) |

OMP's `openai-codex` and `anthropic` provider logins save provider-scoped credentials in OMP's active auth store, which defaults to `~/.omp/agent/agent.db` for local profiles. OMP refreshes stored OAuth credentials as needed. The inference paths in Section 1.2 call provider APIs directly, so these logins are evidence for OMP's own credential lifecycle. The native CLIs above read their own configured stores. [OMP provider authentication](https://github.com/can1357/oh-my-pi/blob/main/docs/providers.md#credentials-and-precedence)

For the OMP 18.20.3 Antigravity provider, `omp login antigravity-cli` uses an isolated `agy` sign-in and saves the resulting OAuth credential to OMP's auth store. At runtime, OMP stages an access token and refresh token at `~/.omp/antigravity-cli/gemini/<account>/antigravity-cli/antigravity-oauth-token` and launches its ACP subprocess with the corresponding `--gemini-dir`. `PI_AGY_PATH` selects the binary only. The same issue records a macOS regression with `agy 1.5.16` where sign-in reached Keychain but OMP's isolated file was missing. OMP's v19.7.1 release notes still mention its ACP integration. They do not establish the storage behavior of the current login path. [OMP auth isolation #19444](https://github.com/can1357/oh-my-pi/issues/19444), [staged tokens #19326](https://github.com/can1357/oh-my-pi/issues/19326), [OMP v19.7.1](https://github.com/can1357/oh-my-pi/releases/tag/v19.7.1)

For the Phase 0 login checks, use the same private CLI directory for sign-in, status, and the headless invocation. Record the active auth method, whether the run reuses the login, and whether the CLI updates its credential file. For Claude, verify the exact `-p` flags independently of `claude auth status`, especially `--bare`. For Antigravity, verify file-backed login and reuse before treating the older OMP flow as a precedent for Docker on the pinned version. [Claude CLI reference](https://code.claude.com/docs/en/cli-reference), [OMP auth isolation #19444](https://github.com/can1357/oh-my-pi/issues/19444)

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

### 3.1 Usage sources and quota signals

Per-turn usage answers how much one run consumed. Account quota answers whether the next run fits within a provider's current windows. The existing stream decoders capture token counters from terminal events. [Codex](../../../cli/codex/codexstream/codexstream.go), [Claude](../../../cli/claude/claudestream/claudestream.go), [agy](../../../cli/agy/agystream/agystream.go)

OMP exposes provider quota through `omp usage` and `/usage`. Its Codex and Claude paths have collected request rate-limit headers and per-account quota observations, with usage history keyed by provider, account, and limit window. [OMP CLI reference](https://github.com/can1357/oh-my-pi/blob/main/docs/cli-reference.md), [OMP usage data discussion #5017](https://github.com/can1357/oh-my-pi/issues/5017)

| Provider | Candidate signal for `aicli` | What remains to verify |
| --- | --- | --- |
| **Codex** | The official App Server's `account/rateLimits/read` returns used percentages, window durations, and reset times, with an optional map of metered buckets. `account/rateLimits/updated` provides live updates when a server is already running. | Confirm the pinned binary's payload and identify which buckets actually govern each supported model. Preserve provider bucket IDs and keep unmapped buckets explicit. [Codex App Server](https://learn.chatgpt.com/docs/app-server#6-rate-limits-chatgpt), [Codex issue #36432](https://github.com/openai/codex/issues/36432) |
| **Claude Code** | Interactive `/usage` shows subscription limits. The Agent SDK documents `rate_limit_event` with status and optional reset and utilization fields. OMP has also observed unified limit headers and queried an OAuth usage endpoint from its direct provider path. | Capture the events from the pinned `claude -p --output-format stream-json` invocation. Confirm which signals distinguish a warning, a temporary throttle, and a rejected request. Treat missing fields as unknown. The reviewed CLI documentation does not establish an equivalent structured, read-only subscription snapshot command. [Claude Code commands](https://code.claude.com/docs/en/commands), [Agent SDK rate-limit event](https://code.claude.com/docs/en/agent-sdk/typescript#sdkratelimitevent), [OMP issue #5017](https://github.com/can1357/oh-my-pi/issues/5017) |
| **Antigravity** | Google documents `agy usage --json` since v1.5.22. It reports quota by model group with remaining capacity and reset time. OMP tracked ACP quota reporting separately from its legacy Antigravity provider. | Check the v1.6.1 schema and run the probe using the same account environment as inference. Preserve count-based and percentage-based limits as distinct units. Google excludes Gemini API-key login from this command. [Google model quotas](https://antigravity.google/docs/cli/commands/usage/#checking-usage-from-your-shell), [OMP issue #19444](https://github.com/can1357/oh-my-pi/issues/19444) |

OMP release notes describe credential selection using the last known quota while slow reports refresh in the background, and a later Codex fix that preserves the reset time from streaming errors when the cached report still shows capacity. For `aicli`, a fresh observation can inform selection before launch. A confirmed rejection from the current run supplies stronger evidence for its affected scope. Record when a snapshot was observed and when its window expires so stale data cannot keep an account blocked indefinitely. [OMP releases](https://github.com/can1357/oh-my-pi/releases), [OMP v19.8.1](https://github.com/can1357/oh-my-pi/releases/tag/v19.8.1)

### 3.2 Model, provider, and account selection

| OMP decision | What to learn for `aicli` |
| --- | --- |
| **Resolve model and provider.** The model registry combines bundled, custom, and discovered models. A concrete `provider/model` pins the provider. The interactive resolver uses recent model variants and provider priority when the same bare ID has multiple matches. | Keep the caller's ordered `(Profile, Model)` targets explicit. Record both the requested and selected target so a fallback can be explained without inferring it from the response text. [OMP model resolution](https://github.com/can1357/oh-my-pi/blob/main/docs/models.md) |
| **Select an account within that provider.** With account policies configured, OMP checks blocks, plan eligibility and quota reserve before priority. It can retain session affinity and prefer an eligible account whose allowance resets soonest when choosing between otherwise comparable accounts. | Reuse `Store.Acquire` for eligibility, fairness and leases. The current ledger already filters account and model cooldowns and orders eligible accounts by selection history. Quota could inform selection before launch once its scope and freshness are established. Preserve the originating account for native resume. [OMP account policies](https://github.com/can1357/oh-my-pi/blob/main/docs/auth-broker-gateway.md#how-sessions-choose-and-keep-an-account), [account ledger](../../../account/internal/ledger/ledger.go) |
| **Pick an authorized fallback.** OMP's retry chain chooses the most specific applicable chat chain, in order of exact model, provider wildcard, role, and default. Opt-in `retry.usageAwareFallback` favors healthy sibling accounts before configured fallback models, and unknown usage keeps the current model. | Reuse the explicit target order and shared deadline in `Pool.OneShot`. Record why an account or target was skipped. Apply the replay rules above to agentic and resumed runs because a subprocess may already have changed the workspace. [OMP retry settings](https://github.com/can1357/oh-my-pi/blob/main/docs/settings.md), [account pool](../../../account/pool.go) |

### 3.3 Follow-up research for v4

1. **Measure quota coverage on the pinned binaries.** Capture redacted fixtures for a fresh login, normal usage, a quota error, and a reset. Check the account identity, bucket scope, units, optional fields, and timestamp format. Include two models sharing one provider bucket and one with its own bucket. The result should show which current model cooldowns can safely map to shared limits. [Codex rate limits](https://learn.chatgpt.com/docs/app-server#6-rate-limits-chatgpt), [Google model quotas](https://antigravity.google/docs/cli/commands/usage/), [account ledger](../../../account/internal/ledger/ledger.go)
2. **Test ownership when a quota probe and a run overlap.** Determine whether opening a native status or usage subprocess can refresh the same OAuth credential as inference. Test a stalled probe, expiration during a run, and a subsequent restart with a dedicated test account under the existing lease contract. Compare cold, cached, and unreachable quota lookup latency. This establishes whether background refresh can stay off the launch path without introducing a second writer. [OpenAI login caching](https://learn.chatgpt.com/docs/auth?surface=cli#login-caching), [account store](../../../account/store.go)
3. **Measure routing behavior before adding ranking policy.** Compare the current ordered targets and least-recent selection against an offline policy that skips only fresh, confirmed exhaustion. Replay the same scrubbed fixtures for all-busy accounts, missing or stale quota, shared-bucket exhaustion, and inconsistent provider timestamps. Compare tail latency, attempts per successful run, and unnecessary provider switches. Weighted cross-provider routing in OMP issue #5017 is a proposal and gives no measured benefit for this repo. [OMP issue #5017](https://github.com/can1357/oh-my-pi/issues/5017), [account pool tests](../../../account/pool_test.go)
4. **Check whether existing diagnostics explain failures.** Use the same fixtures to see whether `run.json` and normalized events identify the selected profile, model and account, explain cooldown or fallback, and preserve the distinction between estimated cost, observed token usage, and provider quota. Exercise partial output and a cancelled agentic run to confirm a vendor error produces neither a spurious success nor a replay. [Run events](../../../run/events.go), [account pool tests](../../../account/pool_test.go)

**Live findings, 2026-12-19 (claude 2.1.353, agy 1.6.1, subscription logins, scrubbed):**
- **Claude:** `claude -p --output-format stream-json --verbose` emits `{"type":"rate_limit_event","rate_limit_info":{...}}` lines before the result. Fields seen: `status` (`allowed`, `allowed_warning`), `rateLimitType`, `resetsAt` (Unix seconds), `utilization` (0..1), `surpassedThreshold`, `overageStatus`, and `unifiedWindows.{five_hour,seven_day}.{utilization,resetsAt,status}`. The decoder reads them since 2026-12-24 (see [claude.md](../../cli/claude.md), row E).
- **Antigravity:** `agy usage --json` works in a container with only the OAuth token file. The reply has `command.data.groups[].buckets[]` with `id`, `window` (`5h`, `weekly`), `remaining_fraction` (0..1) and `reset_time` (RFC 3339). It is a count-free fraction per model group, not per model, and it makes no inference call.
- **Codex:** `account/rateLimits/read` through the App Server was not probed.
- Not measured: two accounts, a quota error, a reset, and whether `agy usage` or a Claude turn rewrites the login file while a run holds the lease (item 2 above). Across three short runs per CLI the stored login files did not change (gate 4: no rewrite at start or exit; mid-run and near-expiry refresh unrecorded).

The usage and routing findings are based on vendor documentation, OMP's current documentation and dated release notes, and the current `aicli` source. Live subscription probes, the pinned CLI output formats, and routing performance measurements remain open.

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
| **P0 — Codex** (`0.179.0` vs image `0.165.0`) | Direct exec (no shell), stdin EOF, `-C` on read-only `/run/aicli`, private `catalog.json` tool lockdown with `-m <model>`, `--output-schema`. Separate 2-turn Docker test of `exec resume` with `--session-dir`. | Scrubbed JSONL fixtures (success, auth error, quota error, truncated stream, 2-turn resume). Evidence for the maintainer's decision on removing `--full-auto` from `openai_codex` (proposal V19), and confirmation that bumping `docker/base/Dockerfile` `CODEX_VERSION` from `0.165.0` to `0.179.0` works. |
| **P0 — Claude** (`2.1.312` or new pin) | Test subscription login file, `--output-format json` (`is_error`) and `stream-json` (`type: "result"`), `--json-schema`. Run inside decoy workspace containing `.mcp.json`, `.claude/` settings/hooks/skills, and `CLAUDE.md`. | Exact `PinnedVersion` and argv for `claude_code_notools` with canary proof that zero tools, hooks, skills, or MCP servers load (not merely the model claiming it lacks tools). Scrubbed error & success fixtures. |
| **P0 — Antigravity** (`1.6.1` pin) | Split two independent checks in an isolated disposable `HOME`: (1) can login files be staged and reused across containers without `$HOME`? (2) does `agy -p` / `stream-json` have a flag set that truly blocks all tools and `.agents/mcp_config.json`? | If (1) passes: enable `antigravity` in `account.Store` / `aicli-run` for Docker agentic runs. If (1) fails: `antigravity` stays out of `account.Store` and keeps host-file login only. Unless (2) passes, `antigravity_notools` keeps `NoTools: false` (ineligible for `OneShot`). |
| **P0 — Runtimes** (`host` & `docker`) | Check on real Docker the platform behavior the design relies on: `0600` credential staging with matching and mismatched UIDs, custom `ENTRYPOINT` with direct exec, stdin EOF through attach, `ContainerStop` delivering `SIGTERM` before `SIGKILL`, Codex `-C` on a read-only directory. aicli's own kill and `1 MiB` logic is built and tested in Phase 3. | Recorded results for each check; decision whether `openai_codex_notools` needs an isolated writable temp state dir (`StateWritable`). |
| **P0 — OAuth lease contract** | Live: record whether and when each file-based OAuth CLI rewrites its login file during a run. Written contract (`account/storetest` scenarios): simultaneous `Acquire` on one OAuth account (`MaxConcurrent = 1`), lease expiry after a crashed holder, renewal failure, refresh rotation, stale-revision `AuthInvalidConfirmed`, simulated crash mid-write, write-back failure, all accounts in cooldown (fast fail with earliest `RetryAfter`). | Locked `account.Store` interface (`Acquire`/`Renew`/`SaveCredentials`/`Release`; outcomes are recorded by `Release`, there is no separate `RecordOutcome`) and single-file atomic `filestore` format. |

