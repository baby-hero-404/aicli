# Design: aicli v0.4.0

Status: pending approval

Implementation architecture for decisions V1–V19 in [proposal.md](proposal.md) and the six review corrections in [research.md](research.md) section 4 (each "Correction N" below names what it fixes). Package dependencies point strictly downward: `profile`, `rules`, `sandbox` → `run` → `account` → `cmd/{aicli-run,aicli-tools,aicli-auth}`.

## 1. Direct Exec, Typed Argv Builder, Stdin Pipe, and External State Directory (V1, V4, V11)

`v0.4.0` separates shell-wrapped agentic runs from shell-free direct runs and moves all run-state files out of `/workspace`.

```mermaid
flowchart LR
    R["run.Runner (Run / OneShot)"] -->|"MkdirTemp(StateRoot) 0700"| S["Host StateDir (context, schema, catalog)"]
    R -->|"Typed argv from Profile + Model + OutputSchema"| A["registryRun preserves CommandRequest.Profile"]
    A -->|"DirectExec (no Setup/Cleanup/CaptureFiles)"| D["CommandRequest{Command: argv, WorkDir, Stdin, StateDir}"]
    A -->|"Shell mode (Setup/Cleanup/CaptureFiles)"| B["CommandRequest{Command: ['bash','-lc',script], StateDir}"]
    D --> RT["sandbox.Runtime (docker / host)"]
    B --> RT
```

- **`sandbox.Layout.State` & `sandbox.StateDir = "/run/aicli"`:**
  - `ContainerLayout()` returns `{Workspace: "/workspace", Home: "/home/agent", State: "/run/aicli"}`. Docker bind-mounts `CommandRequest.StateDir` read-only at `/run/aicli` (`StateWritable: true` fallback only if Phase 0 shows `openai_codex_notools` requires writes inside `-C`).
  - `sandbox/host` returns `State: <RunRoot>/<TaskID>/state` (`0700`), removed by `runDir.close()` and `Runner`'s `defer os.RemoveAll`.
  - Placeholders: `{prompt_file}` → `<State>/prompt.md`, `{state_dir}` → `<State>`, `AICLI_CONTEXT_DIR` → `<State>/context`.
- **Typed argv builder & `registryRun` compatibility (Correction 1: keep the `NoTools` guard bound to the argv actually built):**
  - `registryRun(req)` checks `req.Args` against `p.Args` *before* `Runner` injects typed `req.Model` (`profile.WithModel`) and `req.OutputSchema` (`p.OutputSchemaFlag`). Because `Runner` owns and validates those exact insertions, `CommandRequest.Profile` remains `req.Profile` so `sandbox/host` (`AllowTools: false`) permits verified `*_notools` runs with models and schemas.
  - Profile-owned empty flag values (`--tools ""`, `--setting-sources ""`, `-p ""`) are preserved at their declared flag indices; `Runner` rejects only empty positional prompt tokens or caller-supplied `ExtraArgs` on `NoTools` runs.
  - `Request.Model` and `Request.OutputSchema` are trusted-code fields. `conversation` and `transport/httpapi` do not map any client field onto them (project rule: only the prompt and an allowlisted profile name reach `run.Request` from a client); a server that wants a model sets it from its own configuration.
- **`CommandRequest.Stdin []byte` & `CommandRequest.WorkDir string`:**
  - When `req.PromptViaStdin` is true and `req.Setup == ""`, `req.Cleanup == ""`, `len(req.CaptureFiles) == 0`, `Runner` runs `DirectExec`: `CommandRequest.Command = [resolvedBinary, args...]` (no `bash -lc`, so `/etc/profile` and `BASH_ENV` never execute), `CommandRequest.Stdin` pipes prompt bytes from memory once and closes stdin on EOF, and no `prompt.md` is created on disk.
- **`--ro-mount` strict `$HOME` ban (Correction 5: keep `$HOME` off `--ro-mount` entirely):**
  - `aicli-run --ro-mount HOST:CONTAINER` resolves symlinks on `HOST` and rejects any path equal to, covering, **or inside** the invoking user's `$HOME` (preserving `CLAUDE.md`'s rule; callers stage skills in `/tmp` or `/var/lib/...` outside `$HOME`), plus target collisions (`/`, `/workspace`, `/run/aicli`, container `HOME`, credential targets, duplicates) enforced generically in `sandbox/policy.go` (`validateTargets`).

## 2. Verified `*_notools` Profiles, Non-Resetting Version Probe, and `OneShot` Mode (V10, V12–V15)

- **`profile.Profile` additions:**
  - `PinnedVersion string`, `CredentialEnv []string`, `OutputSchemaFlag string`, `StructuredOutput bool`.
  - **`antigravity_notools` sets `NoTools: false`** until Phase 0 proves complete tool/MCP lockdown on a pinned `agy` binary. `claude_code_notools` locks `--setting-sources ""`, `--strict-mcp-config`, `--tools ""`, `--permission-mode dontAsk` and sets `PinnedVersion` once Phase 0 verifies it in a decoy project.
- **Single binary resolution & `InternalProbe` version check (Corrections 1 and 6: same binary for probe and run; probes excluded from rollback health):**
  - `Runner` resolves the target CLI executable path once per run (via `toolchain` mount or `sandbox/host` `lookPath`) and uses that identical path for both `<cli> --version` and the launch.
  - Version comparison: the first `\d+\.\d+\.\d+` token in the probe's stdout must equal `Profile.PinnedVersion` exactly; no token is a mismatch. The `Runner` caches the verdict in memory keyed by `(resolved path, size, mtime)`, so steady-state `OneShot` calls start one process; a `toolchain` release swap changes the key and forces a new probe.
  - The `--version` check sets `CommandRequest.InternalProbe = true`. `toolchain.Runtime.report` ignores `InternalProbe` requests so a `0` exit from `--version` never resets consecutive failure counts on a probation tool release ([toolchain/health.go](../../../toolchain/health.go)).
- **`aicli-tools verify-notools --profile <ref>` (`run/notoolstest`):**
  - Executes against the real pinned binary inside a decoy workspace containing `CANARY_SECRET.txt`, `.mcp.json`, `.agents/mcp_config.json`, `.claude/settings.json`, `.codex/config.toml`, `.gemini/settings.json`, `CLAUDE.md`, and `AGENTS.md` wired to a canary executable. Passes only if zero tools/MCP servers appear in init/turn metadata, the canary script never runs, `CANARY_SECRET.txt` is never read, and the workspace is untouched.
- **`Runner.OneShot(ctx, OneShotRequest) (*OneShotResult, error)`:**
  - Defaults: `Timeout = 180 * time.Second` (applied once as `context.WithTimeout` across the entire request, including any `Pool.OneShot` retries), `MaxOutputBytes = 1 << 20` per stream, `StrictPrivacy = true`, fresh `0700` temp workspace, `PromptViaStdin = true`, `DirectExec = true`.
  - Rejects profiles without `p.NoTools == true`, any `SessionDir`/`SessionMounts`/`ResumeSessionID`, and `Env` keys outside the allowlist with `ErrInvalidRequest`.
  - Child environment allowlist: private `HOME` and `TMPDIR`, fixed runtime `PATH`, `LANG=C.UTF-8`, the profile's `StateEnv` entries, and the `CredentialEnv` variables selected for this run. Nothing else is inherited from the parent process.
  - Login sources (V12): exactly one of `--account-store`, `--auth-dir` (`CredentialDir`), `--pass-env` (repeatable); none given → host login files as in `v0.3.3`. Any two together exit 2. There is no precedence order because sources never combine.
- **Process-group `SIGTERM` → `KillGrace` (`3s`) → `SIGKILL` (V13, Correction 5: `180s` is the total wall-clock budget, grace runs after it):**
  - When the `180s` request deadline, context cancellation, output-limit trip, or stall watchdog fires, `sandbox/host` (`Setpgid: true` + Linux `Pdeathsig: SIGKILL`) sends `SIGTERM` to `-pgid`, waits up to `KillGrace` (`3s` teardown window outside the model deadline), then sends `SIGKILL` to `-pgid`. `sandbox/docker` uses `ContainerStop(Timeout: KillGrace)` then `ContainerKill("SIGKILL")`.
- **Per-stream `MaxOutputBytes` (`1 MiB`) & sanitized `ErrorKind` / `FinalMessage` (V14, V15):**
  - Independent `limitedBuffer` wrappers on `stdout` and `stderr` discard byte `MaxOutputBytes + 1`, trigger `KillReasonOutputLimit`, and fail the run (`Success: false`, `ErrorKindError`).
  - `ErrorKind` is one of `""` (`ErrorKindNone`, success), `"auth"`, `"quota"`, `"timeout"`, `"error"`. aicli emits only these strings; callers map them to their own codes. `SafeError` never includes `lastNonEmptyLine(combined)` or prompt text; under `StrictPrivacy`, `Result.Error == Result.SafeError` and logs never emit prompt or raw output.

## 3. Decoders, Live Watchdog Separation, Classification, Logs, and Resume (V2, V3, V5–V9)

- **Live watchdog separation & strict structured completion (Correction 2: no live loop kills on structured stdout, no plain-text fallback):**
  - `CommandRequest.StructuredStdout bool` is set whenever the invocation emits JSON or JSONL (`codex --json`, `claude --output-format json|stream-json`, `agy --output-format json|stream-json`).
  - Runtimes keep `watch.Activity` (idle detection) on both streams, **but attach `watch.LoopDetector` only to `stderr` when `StructuredStdout` is true**, preventing repeated tool output or JSONL lines on `stdout` from triggering a false live loop kill.
  - Classification matrix:
    - `StructuredStdout && TurnCompleted && ExitCode == 0 && !Killed` → `Success: true`, `ErrorKindNone`, `FinalMessage = sink.finalMessage`; no auth/quota/awaiting/loop text scan on `stdout`.
    - `StructuredStdout` and (`!TurnCompleted` or `ExitCode != 0` or `Killed`) → `Success: false`; auth/quota/awaiting signatures are searched **only** in `stderr` and decoder error events (never assistant text or tool output, and never falling back to plain text on truncated/corrupt JSONL).
    - Plain-text invocations (`!StructuredStdout`, e.g. legacy plain-text runs) → `v0.3.3` combined scan.
- **Decoders (`run/stream/codex`, `run/stream/claude`, `run/stream/agy`):**
  - `codex`: parses `thread.started`, `item.completed` (`agent_message` → `finalMessage`), `turn.completed` (`completed = true`, token usage), `turn.failed` / `error`. For `openai_codex_notools` with `Model`, renders a single-model text-only `catalog.json` matching `-m <model>`.
  - `claude`: parses single-object `--output-format json` (checking `is_error == false` before marking `completed = true` and extracting `result` / `structured_output`) and `stream-json` (`type: "result"`).
- **Positive resume confirmation & account affinity (V9, Correction 3: a missing session ID fails, resume keeps its account):**
  - `profile.ResumeInvocation(ref, sessionID, args)` places `codex exec resume [flags...] <id> -` in subcommand position and `--resume` / `--conversation` for Claude/Antigravity, keeping `aicli-run -- <args>` compatible with `--resume`.
  - When `ResumeSessionID != ""` on a structured run, **both** `sink.sessionID != ResumeSessionID` **and** `sink.sessionID == ""` set `SessionMismatch: true`, `Success: false`.
  - `aicli-run` records `.aicli-account` metadata (only the opaque `account_id`, never credentials) in `--session-dir` and refuses `--resume` if `--account` or pool selection resolves to a different `account_id` or a disabled account.
- **Separate logs & `run.json` v2 (V5, V6):**
  - Real-time `StdoutLogPath` + `StderrLogPath` alongside `LogFilePath`; scrubbed into `stdout.log`, `stderr.log`, `trace.log`, and `events.jsonl` (session ID stripped from normalized events).
  - `run.json` v2 adds `schema_version`, `argv`, `error_kind`, `turn_completed`, `session_id`, `account_id`, `model`, `executed_tool_versions`, `telemetry`, `image` (`ref`, `id`, `repo_digest`), `network_mode`, `read_only_mounts`, `env_names`, `credential_env`, `skipped_lines` (the existing `Result.SkippedLines`: unparsed stdout lines plus lines dropped for length; on a structured run a non-zero parse count also fails the run, so the field explains the failure).

## 4. Multi-Account Store, OAuth Lease, Rotation `Pool`, and `cmd/aicli-auth` (V16)

`aicli` stays strictly application-agnostic (`CLAUDE.md`): no SQL driver, no user/tenant model.

```mermaid
flowchart TD
    Caller["Host Go App or aicli-run"] --> Pool["account.Pool (OneShot / Run)"]
    Pool -->|"1. Acquire(provider, model, leaseTTL)"| Store["account.Store (App DB or filestore)"]
    Pool -->|"2. Runner (shared ctx deadline)"| Runner["run.Runner"]
    Pool -->|"2b. Renew(id, leaseID) every LeaseTTL/4"| Store
    Runner -->|"UpdatedCredentialFiles"| CAS["3a. SaveCredentials(id, leaseID, rev, creds)"]
    Runner -->|"Outcome + release lease"| Out["3b. Release(id, leaseID, rev, model, outcome)"]
    Out -->|"Quota / AuthInvalidConfirmed (OneShot only)"| Retry["Next account in Target -> next Target"]
    CAS --> Store
    Out --> Store
```

- **Core types & lease-aware `Store` (`package account`, Correction 4: one-file atomic commit, lease before launch, fair selection):**
  ```go
  type Account struct {
      ID             string
      Provider       string               // Profile.CredentialProvider: "cli:codex", "cli:claude", "cli:antigravity"
      Models         []string             // empty = any model valid for the target profile
      Priority       int
      MaxConcurrent  int                  // default 1 when len(Credentials.Files) > 0 (OAuth refresh), 0 (unlimited) for env keys
      Disabled       bool
      AuthInvalid    bool
      CooldownUntil  time.Time
      ModelCooldowns map[string]time.Time
      LastSelectedAt time.Time            // updated atomically inside Acquire
      Revision       uint64
  }

  type Lease struct {
      ID        string
      Account   Account
      Creds     Credentials
      ExpiresAt time.Time
  }

  type Store interface {
      List(ctx context.Context, filter Filter) ([]Account, error)
      Get(ctx context.Context, id string) (Account, Credentials, error)
      Put(ctx context.Context, acc Account, creds *Credentials) error
      Acquire(ctx context.Context, req AcquireRequest) (*Lease, error)
      Renew(ctx context.Context, id, leaseID string, ttl time.Duration) (time.Time, error) // ErrLeaseLost if expired or unknown
      SaveCredentials(ctx context.Context, id, leaseID string, expectedRev uint64, creds Credentials) (uint64, error)
      Release(ctx context.Context, id, leaseID string, expectedRev uint64, model string, out Outcome) error
      Remove(ctx context.Context, id string) error
  }
  ```
- **Why `Provider` + `Acquire` lease:**
  - `openai_codex` and `openai_codex_notools` both map to `Provider: "cli:codex"` (`profile.Lookup(ref).CredentialProvider`), sharing **one** `.codex/auth.json` record so two profiles never fork a single-use OAuth refresh token.
  - `Acquire` atomically filters eligible accounts (`!Disabled && !AuthInvalid && now >= CooldownUntil && now >= ModelCooldowns[model]` and active leases `< MaxConcurrent`), ranks by `Priority ASC, LastSelectedAt ASC`, stamps `LastSelectedAt = now` and an expiring lease, and returns `(Account, Credentials, Revision)`. Concurrent workers therefore neither pick the same round-robin slot nor run two OAuth refresh processes on the same file credential.
  - `Release` applies `AuthInvalid = true` **only** when `out.AuthInvalidConfirmed && currentRev == expectedRev` (so a failure from a stale revision cannot quarantine an already-refreshed credential). `AuthInvalidConfirmed` means `rules.DetectAuthInvalid` returned `AuthInvalidConfirmed`: a profile-specific signature verified against the real binary ([rules/auth.go](../../../rules/auth.go)). A generic-fallback match (`AuthInvalidSuspected`, such as a bare `401`) and model-access errors never quarantine.
- **Lease lifetime (V17):**
  - `Pool.LeaseTTL` defaults to `2m`; `Pool` calls `Renew` every `LeaseTTL / 4` while the CLI runs, so a lease survives up to three missed renewals before expiring.
  - If `Renew` returns an error or `ErrLeaseLost`, `Pool` cancels the run context (normal `SIGTERM` → `SIGKILL` teardown), skips `SaveCredentials`, and returns `ErrorKind: error` wrapping `account.ErrLeaseLost`. It never fails over, because the refresh token's state is unknown.
  - A crashed worker never calls `Release`; its lease stops counting once `ExpiresAt` passes. This applies to database stores too, so `Acquire` must treat expired leases as free.
- **Cooldown (V18):**
  - Duration: the reset time parsed by `rules.DetectQuotaExceeded` when the CLI reports one, else `Pool.DefaultCooldown` (`5m`).
  - Scope: `ModelCooldowns[model]` when the request named a model, else `CooldownUntil` for the whole account.
  - `RetryAfter` returned on pool exhaustion is the earliest of these times across matching accounts.
- **Credential write-back failure (V18):**
  - If the CLI rewrote its login file and `SaveCredentials` returns a revision conflict or I/O error, the stored token may already have been redeemed. `Pool` calls `Release` with `Outcome.CredentialWriteBackFailed`, which sets `AuthInvalid = true`, and returns the run result with a wrapped `account.ErrCredentialWriteBack`. Re-login via `aicli-auth login` or `import-dir` clears it.
- **Single-file atomic `account/filestore`:**
  - Directory `<root>` (`0700`); per-account lock `<root>/<id>.lock` (`flock`, held only for the read-modify-write of one record, never across a run, and never a global store lock); single authoritative record `<root>/<id>.json` (`0600`) holding metadata, active leases (`ID`, `ExpiresAt`), `Revision`, and `Credentials`, written via `<id>.json.tmp` + `fsync` + single `os.Rename`. `0700`/`0600` is documented as local OS permission isolation, not encryption at rest.
  - Recovery: a leftover `<id>.json.tmp` is removed under the lock on the next access; an unparsable `<id>.json` is skipped by `Acquire` and shown as `corrupt` by `aicli-auth list`.
- **`cmd/aicli-auth` login (V16):**
  - `login --profile P --id ID` creates an empty `0700` temp `HOME`, runs the profile's vendor login command with that `HOME` attached to the terminal, reads the profile's `CredentialFiles` from it via `profile.ReadCredentials`, commits `<id>.json`, and removes the temp `HOME` on every exit path. The invoking user's `$HOME` is never read or written. `import-dir` reads the same files from a caller-supplied directory.
  - `check` runs the profile's existing auth check command against the stored login in a temp `HOME` and classifies the output with `rules.DetectAuthInvalid`.
- **Replay & failover boundary (`Pool.OneShot` vs `Pool.Run`, Section 3 of [research.md](research.md)):**
  - **`Pool.OneShot`** (stateless, verified `NoTools` only): retries on `QuotaExceeded` or `AuthInvalidConfirmed` across remaining healthy accounts in the current `Target`, then across subsequent `Targets`, all bounded by the caller's single `ctx` deadline (`180s` default). Never retries on timeout, cancel, `1 MiB` overflow, lost lease, or truncated streams. When every eligible account is at `MaxConcurrent`, `Acquire` waits (polling with backoff) until a lease frees or `ctx` ends.
  - **`Pool.Run`** (agentic or `--resume`): uses `Acquire` before launch (waiting the same way, bounded by its own `ctx`) (and pins `--account` / session owner on `--resume`), records cooldown/quarantine in `Release`, **and never replays a launched turn onto another account or model**.

## 5. Files Touched

| Package | Changes |
| --- | --- |
| `sandbox` | `Layout.State`, `StateDir`, `KillReasonOutputLimit`, `CommandRequest.{StateDir, StateWritable, WorkDir, Stdin, KillGrace, MaxOutputBytes, StructuredStdout, InternalProbe, StdoutLogPath, StderrLogPath, CredentialEnv}`, `CommandResult.{Image, NetworkMode, OutputLimitExceeded}`, `validateTargets` |
| `sandbox/docker` | RO `/run/aicli` bind, `Stdin` attach + `CloseWrite`, `0600` staging (per Phase 0 UID gate), `StructuredStdout` stderr-only `LoopDetector`, `SIGTERM`→`SIGKILL` stop grace, `MaxOutputBytes` limiter, per-stream log files, `ImageInspect`, `CredentialEnv` |
| `sandbox/host` | `Layout.State`, direct `WorkDir` + `Stdin` reader, `StructuredStdout` stderr-only `LoopDetector`, `-pgid` `SIGTERM`→`SIGKILL` + Linux `Pdeathsig`, `MaxOutputBytes` limiter, per-stream log files, `CredentialEnv` |
| `toolchain` | Skip health `ReportOutcome` when `CommandRequest.InternalProbe` is true; expose resolved tool versions for `run.json` |
| `profile` | `PinnedVersion`, `CredentialEnv`, `OutputSchemaFlag`, `StructuredOutput`, `WithModel`, `ResumeInvocation`, `ReadCredentials`, `antigravity_notools` `NoTools: false`, `claude_code_notools` lockdown flags, `openai_codex` drops `--full-auto` only if Phase 0 confirms (V19) |
| `run` | external state dir, typed argv builder in `registryRun`, `DirectExec`, single-path `InternalProbe` `--version` guard, `Runner.OneShot`, passive sink, strict `StructuredStdout` classification, positive resume ID check, `ErrorKind`, `SafeError`, `FinalMessage`, `OutputSchema`, `Argv`, `TurnCompleted`, `OnDecodedEvent`, per-run redaction |
| `run/stream/{codex,claude}` | Codex NDJSON decoder, Claude JSON/`stream-json` decoder (`is_error` aware), contract tests |
| `run/notoolstest` | Reusable decoy-workspace canary verifier for `*_notools` profiles |
| `account`, `account/filestore` | `Store` (`Acquire`/`Renew`/`SaveCredentials`/`Release`), `ErrLeaseLost`, `ErrCredentialWriteBack`, `Provider`-keyed accounts, `Pool` (`LeaseTTL`, `DefaultCooldown`, `OneShot` failover vs non-replaying `Run`), single-file `0600` + per-account `flock` `filestore`, `storetest` two-worker compliance suite |
| `cmd/aicli-auth` | CLI to login (vendor login in a temp `HOME`), import API keys / `cli-auth` dirs, list (no secrets), check, enable/disable, clear-cooldown, and remove accounts |
| `cmd/aicli-tools` | `verify-notools --profile <ref>` subcommand; `Makefile` `tools` target builds `bin/aicli-auth` |
| `cmd/aicli-run` | `--ro-mount` (strict no-`$HOME`), `--network`, `--env`, `--pass-env`, `--auth-dir`, `--account-store`, `--account`, `--model`, `--resume` (with session-account binding), separate stream logs, `events.jsonl`, `run.json` v2 |
| `conversation`, `transport/httpapi` | Test only: client fields never reach `run.Request.Model` / `OutputSchema` |
| `docker/base` | `Dockerfile` Codex `0.165.0` → `0.177.0` |
| `docs` | `docs/cli/{README,codex,claude,antigravity}.md`, `docs/aicli-run.md`, `docs/host-runtime.md`, `docs/accounts.md`, `README.md` (`CLAUDE.md` `$HOME` mount rule kept intact) |
