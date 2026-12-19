# Design: aicli v0.4.0

Status: implemented except the live Phase 0 items in [tasks.md](tasks.md)

Implementation architecture for decisions V1–V23 in [proposal.md](proposal.md) and the six review corrections in [research.md](research.md) section 4 (each "Correction N" below names what it fixes). Package dependencies point strictly downward: `profile`, `rules`, `sandbox`, `run/stream/*` → `toolchain` → `cli` → `cli/{codex,claude,agy}` → `cli/builtin` → `run` → `account` → `cmd/{aicli-run,aicli-tools,aicli-auth}`.

## As built

Where the code departs from the text below, the code is the reference:

- **`cli.Adapter`** has more methods than section 0 lists: `ResultLine`, `WaitsForReady` and `IsReadyLine` (warm sessions); `StdinPrompt` takes the profile ref; `StreamingArgs` and `WithOutputSchema` take the profile; `ExclusiveState` was removed. The interface is in [cli/cli.go](../../../cli/cli.go) and described in [docs/cli/adapters.md](../../cli/adapters.md).
- **`sandbox.BinaryResolver`** is `BinaryIdentity(ctx, req, command) (string, error)`: an opaque identity string (host: path, size and mtime; Docker: image ID; toolchain: the resolved version). `Runner.verifyPinned` caches the `--version` probe per identity. There is no `{Path, CacheKey}` pair.
- **Log streams** are writers, not paths: `CommandRequest.{LogWriter, StdoutLog, StderrLog}` and `run.Request` equivalents, so the caller scrubs before anything reaches disk. `Request.OnDecodedEvent` is the passive decoder hook (no argv change, strict classification whenever the selected format has a decoder); `OnEvent` is the one that switches the CLI to its event stream.
- **`Runner.Check`** returns the detail `Preflight` flattens into an error (confirmed vs suspected logout, refreshed files); `Preflight` is built on it.
- **`account.Pool.OnLease`** lets a caller register lent credentials for redaction before the CLI starts. `Pool.OneShot` stops after 16 accounts. `account/accountmock` is the in-memory reference store and `account/internal/ledger` holds the record rules both stores share.
- **Not done:** the typed argv builder (section 1) was not needed once the adapter owned the argument forms; `ReadonlyRootfs` (V23) waits for Phase 0 evidence that each CLI runs on a read-only root; `StructuredOutput` and `ReadCredentials` as profile fields (a `Profile.ReadCredentials` method exists instead); `claude` and `agy` profiles carry no `PinnedVersion` and no `LoginCommand` until Phase 0.

## 0. CLI Adapter Layer (V20)

Today the core still branches on profile refs and tool names in six places: `run/run.go` (`openai_codex_notools` catalog and version guard, `antigravity_notools` and `claude_code_notools` stdin handling), `run/events.go` (`decoderFor`), `run/session.go` (`encodeTurn` knows only `"agy"` and `"claude"`), `profile/profile.go` (`ResumeArgs` switch, `StreamingArgs` assuming `--output-format`), `rules/quota.go` / `rules/auth.go` (`ruleProfile` and `if ref == "antigravity"` reset-time parsing), and `toolchain/tool.go` (`Tools()` / `lookup()` hardcode `agy`, `claude`, `codex`). V20 moves every vendor-specific behavior behind one interface, so the core never names a CLI.

It does **not** force all CLIs into one formula. Each adapter implements its quirks in code: Codex puts `exec resume <id>` before the prompt and needs `catalog.json`; `agy -p` takes the very next token as the prompt; `claude auth status` exits 0 when logged out. What becomes generic is the boundary, not the behavior.

- **Package layout** (follows the project rule "vendor adapters in sub-packages named after what they adapt"; no global state, no `init()`):
  - `cli`: the `Adapter` interface, `Base` (defaults), `Registry`, and shared helpers such as `ReplaceFlagPair(args, flag, with)` (today's `StreamingArgs` replacement logic, no longer tied to `--output-format`).
  - `cli/codex`, `cli/claude`, `cli/agy`: one adapter each. They own their decoder wiring (`run/stream/<vendor>`), signature tables and argv rules.
  - `cli/builtin`: `New() (*cli.Registry, error)` registers the three built-in adapters. It is a constructor, not a package variable.
- **Interface:**
  ```go
  // package cli
  type Format int // FormatText, FormatJSON (one object), FormatJSONL

  type Adapter interface {
      Name() string                                        // "codex", "claude", "agy": Profile.CLI and the toolchain tool name
      OutputFormat(args []string) Format                   // what these args make the CLI print
      Decoder(f Format) (stream.Decoder, bool)             // false = no decoder; StructuredStdout stays false
      StreamingArgs(args []string) ([]string, error)       // switch to the event stream; ErrUnsupported if none
      WithModel(args []string, model string) ([]string, error)
      WithOutputSchema(args []string, value string) ([]string, error)
      ResumeInvocation(args []string, sessionID string) ([]string, error)
      StdinPrompt(p profile.Profile, args []string, prompt string) (argv []string, stdin []byte, err error)
      EncodeTurn(prompt string) ([]byte, error)             // one warm-session turn (replaces Profile.SessionInput)
      PrepareState(p profile.Profile, req StateRequest, hostStateDir string) error // e.g. Codex catalog.json
      ParseVersion(out []byte) (string, bool)
      DetectQuota(combined string, exitCode int) (exceeded bool, resetAfter time.Duration)
      DetectAuthInvalid(combined string) bool               // vendor signature only = AuthInvalidConfirmed
      Tool() (toolchain.ToolSpec, bool)                     // false = not installable through toolchain
  }
  type StateRequest struct{ Model string }
  ```
  `cli.Base` gives every method a safe default, so a new adapter overrides only what differs: `FormatText`, no decoder, `ErrUnsupported` for `StreamingArgs` / `WithModel` / `WithOutputSchema` / `ResumeInvocation` / `StdinPrompt` / `EncodeTurn`, no-op `PrepareState`, the generic first-`\d+\.\d+\.\d+` `ParseVersion`, no vendor signatures, no tool.
- **What moves where (behavior-preserving):**

  | Today | After V20 |
  | --- | --- |
  | `run/run.go` `codexText := registered == "openai_codex_notools"`, `catalog.json` write | `cli/codex.PrepareState` writes `catalog.json` when `p.NoTools`. The rejections at `run/run.go:325` become generic rules for every `NoTools` profile: no `ResumeSessionID` / `SessionDir` / `SessionMounts`, and `PromptViaStdin` is required when the profile's `Args` contain no `{prompt_file}`. |
  | `run/run.go` `antigravity_notools` + `PromptViaStdin` → `SessionArgs` + `encodeTurn` | `cli/agy.StdinPrompt` |
  | `run/run.go` `claude_code_notools` + `PromptViaStdin` drops the `{prompt_file}` arg | `cli/claude.StdinPrompt` |
  | `run/run.go` `codexVersionGuard` (shell) | Removed in Phase 4 by the `InternalProbe` version check, which uses `Profile.PinnedVersion` + `Adapter.ParseVersion`. Until then it is the one allowlisted exception in the architecture test. |
  | `run/events.go` `decoderFor(ref)` | `Adapter.Decoder(Adapter.OutputFormat(args))` |
  | `run/session.go` `encodeTurn(kind, …)`, `Profile.SessionInput` | `Adapter.EncodeTurn`; `Profile.SessionInput` is removed |
  | `profile.StreamingArgs` (assumes `--output-format`) | `Adapter.StreamingArgs`: `agy` / `claude` use `cli.ReplaceFlagPair(args, "--output-format", p.StreamArgs)`; `codex` adds `--json` if missing. `Profile.StreamArgs` stays as data. |
  | `profile.ResumeArgs` switch | `Adapter.ResumeInvocation`, reached through `Registry.ResumeInvocation` |
  | `rules.ruleProfile` + per-ref branches in `rules/quota.go` / `rules/auth.go` | Vendor tables and reset-time formats move to `cli/<vendor>`; `rules` keeps only the generic `*` patterns, reset-time helpers and the `AuthInvalidConfidence` type. `*_notools` and base profiles share signatures because they share `Profile.CLI`, so `ruleProfile` is no longer needed. |
  | `toolchain.Tools()` / `lookup()` | `toolchain.Config.Tools []toolchain.ToolSpec` (exported spec: `Name`, `Binary`, `NPMPackage`, `Postinstall`, `Manifest`, `Env`); `cli/builtin` supplies the list from `Adapter.Tool()`. |

- **`profile.Profile` gains `CLI string`** (`json:"cli"`) naming its adapter: `codex` for `openai_codex` / `openai_codex_notools`, `claude` for both Claude profiles, `agy` for both Antigravity profiles. Profile data (argv, state dirs, credential files, `NoTools`, `PinnedVersion`, ...) stays declarative in `profile`, so `profile.Lookup` keeps working for `sandbox/host`, `sandbox.ValidateRequest` and the `conversation` allowlist.
- **`cli.Registry`:**
  ```go
  func NewRegistry(adapters []Adapter, extra map[string]profile.Profile) (*Registry, error)
  func (r *Registry) Lookup(ref string) (profile.Profile, Adapter, bool)  // built-in refs, then extra
  func (r *Registry) Refs() []string
  func (r *Registry) Tools() []toolchain.ToolSpec
  func (r *Registry) ResumeInvocation(ref, sessionID string, args []string) ([]string, error) // rejects NoTools generically
  func (r *Registry) DetectQuotaExceeded(ref, combined string, exitCode int) (bool, time.Duration)
  func (r *Registry) DetectAuthInvalid(ref, combined string) rules.AuthInvalidConfidence // adapter → Confirmed; rules generic → Suspected; else None
  ```
  `NewRegistry` fails on: two adapters with the same `Name`; an `extra` ref equal to a built-in ref; a profile whose `CLI` names no adapter; a profile with `SessionArgs` whose adapter's `EncodeTurn` returns `ErrUnsupported`; a profile with `OutputSchemaFlag` whose adapter's `WithOutputSchema` returns `ErrUnsupported`.
- **`run.Runner.CLIs *cli.Registry`:** nil means `cli/builtin.New()`. `Runner` reaches vendor behavior only through it.
- **Out-of-tree CLIs (for example a fourth CLI a caller wants today):** the caller writes an `Adapter` (embedding `cli.Base`) and a `profile.Profile`, builds `cli.NewRegistry(append(builtinAdapters, mine), map[string]profile.Profile{"mycli": p})`, and sets `Runner.CLIs`. No aicli file changes. Safety defaults stay closed: `sandbox/host` and `sandbox.ValidateRequest` resolve only built-in refs through `profile.Lookup`, so `sandbox/host` with `AllowTools: false` refuses an extra profile even if it claims `NoTools: true`, and `OneShot` accepts an extra profile whose `NoTools` is true, but aicli cannot prove a CLI it does not ship: that claim is the caller's responsibility, and `docs/cli/adapters.md` says so. `run/notoolstest` is exported so a caller can run the same canary checks against its own CLI. A built-in fourth CLI takes profile entries in `profile/profile.go`, one `cli/<name>` package and one line in `cli/builtin`.
- **`toolchain` stays the only writer of the tools root** (project rule): every `ToolSpec`, built-in or supplied, installs inside a container with `npm --ignore-scripts`; `NPMPackage` must be a valid npm name installed at an exact version; `Postinstall`, when set, must be a clean relative path inside the installed package (no `..`, not absolute) and runs with `node` inside the install container. A spec that breaks these rules is rejected by `toolchain.New`.
- **Architecture guard:** a test in `cli/archtest` parses every non-test `.go` file in `run`, `rules`, `account` and `toolchain` and fails on a string literal equal to a built-in profile ref, a built-in tool name or `"--output-format"`. Its allowlist holds exactly one entry (`codexVersionGuard`), deleted in Phase 4.
- **Not done: dynamic plugins** (Go `plugin` `.so` files or an external adapter process protocol). Loading code nobody reviewed into the process that holds account credentials skips the dependency vetting the project requires (it cannot happen at runtime), Go plugins must be built with the exact same toolchain and module versions, and no caller needs it yet: a compiled-in `Adapter` already lets a caller add a CLI without editing aicli.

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
  - **One owner for the state directory:** `Runner` always creates the host-side state directory itself with `os.MkdirTemp(Runner.StateRoot, "aicli-state-*")` (`0700`; `StateRoot` defaults to `os.TempDir()`), writes context, schema and catalog files into it, passes it as `CommandRequest.StateDir`, and removes it with `defer os.RemoveAll` on every exit path. `Runner` never writes under a runtime's `RunRoot`.
  - `sandbox/host` reports `Layout(req).State = <RunRoot>/<TaskID>/state`. In `prepare`, after `os.Mkdir(<RunRoot>/<TaskID>, 0700)` succeeds, it creates `state` as a symlink to `CommandRequest.StateDir` (the same link mechanism as session mounts). `runDir.close()` removes the link, never its target. An empty or relative `CommandRequest.StateDir` makes `Run` return an error before any directory is created.
  - Placeholders: `{prompt_file}` → `<State>/prompt.md`, `{state_dir}` → `<State>`, `AICLI_CONTEXT_DIR` → `<State>/context`. Placeholders are substituted **after** `registryRun` compares `req.Args` with `p.Args`, as `{prompt_file}` is today, so a profile that contains `{state_dir}` still matches its own registry entry.
  - **`openai_codex_notools` moves off `.aicli`:** its `Args` change from `-C .aicli` to `-C {state_dir}`. `catalog.json` is written to the root of `Layout.State`, so the relative `model_catalog_json="catalog.json"` and `project_root_markers=["catalog.json"]` values still resolve inside `-C`. This lands in Phase 1 together with the state-directory move; otherwise the profile points at a directory that no longer exists. Phase 0 gate 2 confirms Codex accepts a read-only `-C`.
- **Typed argv builder & `registryRun` compatibility (Correction 1: keep the `NoTools` guard bound to the argv actually built):**
  - `registryRun(req)` checks `req.Args` against `p.Args` *before* `Runner` injects typed `req.Model` (`Adapter.WithModel`) and `req.OutputSchema` (`Adapter.WithOutputSchema` with `p.OutputSchemaFlag`). Because `Runner` owns and validates those exact insertions, `CommandRequest.Profile` remains `req.Profile` so `sandbox/host` (`AllowTools: false`) permits verified `*_notools` runs with models and schemas.
  - Profile-owned empty flag values (`--tools ""`, `--setting-sources ""`, `-p ""`) are preserved at their declared flag indices; `Runner` rejects only empty positional prompt tokens or caller-supplied `ExtraArgs` on `NoTools` runs.
  - `Request.Model` and `Request.OutputSchema` are trusted-code fields. `conversation` and `transport/httpapi` do not map any client field onto them (project rule: only the prompt and an allowlisted profile name reach `run.Request` from a client); a server that wants a model sets it from its own configuration.
- **`CommandRequest.Stdin []byte` & `CommandRequest.WorkDir string`:**
  - When `req.PromptViaStdin` is true and `req.Setup == ""`, `req.Cleanup == ""`, `len(req.CaptureFiles) == 0`, `Runner` runs `DirectExec`: `CommandRequest.Command = [resolvedBinary, args...]` (no `bash -lc`, so `/etc/profile` and `BASH_ENV` never execute), `CommandRequest.Stdin` pipes prompt bytes from memory once and closes stdin on EOF, and no `prompt.md` is created on disk.
- **`--ro-mount` strict `$HOME` ban (Correction 5: keep `$HOME` off `--ro-mount` entirely):**
  - `aicli-run --ro-mount HOST:CONTAINER` splits on the first `:` and rejects a `HOST` that itself contains `:`. It resolves symlinks on `HOST` and rejects any path equal to, covering, **or inside** the invoking user's `$HOME` (preserving `CLAUDE.md`'s rule; callers stage skills in `/tmp` or `/var/lib/...` outside `$HOME`).
  - Target checks are enforced generically in `sandbox/policy.go` (`validateTargets`): the target must be a clean absolute path (the existing `cleanAbs` rule) and must not equal, cover or sit inside `/`, `/workspace`, `/run/aicli` (`sandbox.StateDir`), `/var/log/aicli` (`sandbox.LogsContainerDir`), container `HOME`, `/opt/aicli/tools` (`toolchain.ContainerRoot`), `/etc/profile.d/aicli-tools.sh` (`toolchain.ProfileTarget`), any `SessionMounts` target, any credential file target, or another `--ro-mount` target.

## 2. Verified `*_notools` Profiles, Non-Resetting Version Probe, and `OneShot` Mode (V10, V12–V15)

- **`profile.Profile` additions:**
  - `PinnedVersion string`, `CredentialEnv []string`, `OutputSchemaFlag string`, `OutputSchemaMode string` (`"file"`: the schema is written to `<State>/schema.json` and the flag's value is that path; `"inline"`: the flag's value is the compact JSON; Phase 0 gate 1 records which mode each CLI needs), `StructuredOutput bool`, `LoginCommand string` (the vendor's interactive login, for example `codex login`; exact values recorded in Phase 0 gate 1; empty means `aicli-auth login` refuses the profile).
  - Phase 0 gate 1 also fills `CredentialFiles` for `claude_code` / `claude_code_notools` (and `antigravity` if gate 1 check (1) passes). A profile with empty `CredentialFiles` supports only `add-key` / `--pass-env`, never `login` or `import-dir`.
  - **`antigravity_notools` sets `NoTools: false`** until Phase 0 proves complete tool/MCP lockdown on a pinned `agy` binary. `claude_code_notools` locks `--setting-sources ""`, `--strict-mcp-config`, `--tools ""`, `--permission-mode dontAsk` and sets `PinnedVersion` once Phase 0 verifies it in a decoy project.
- **Single binary resolution & `InternalProbe` version check (Corrections 1 and 6: same binary for probe and run; probes excluded from rollback health):**
  - `Runner` holds only a `sandbox.Runtime`, so binary resolution is an **optional runtime capability**:
    ```go
    // package sandbox
    type ResolvedBinary struct {
        Path     string // what CommandRequest.Command[0] must be for both the probe and the run
        CacheKey string // changes whenever the binary behind Path can have changed
    }
    type BinaryResolver interface {
        ResolveBinary(ctx context.Context, req CommandRequest) (ResolvedBinary, error)
    }
    ```
    - `sandbox/host`: `exec.LookPath` against the run's `PATH`, then `os.Stat`; `CacheKey = "host:<path>:<size>:<mtime-ns>"`.
    - `toolchain.Runtime`: the binary inside the mounted release; `CacheKey = "toolchain:<tool>@<release-id>"`, so a release swap changes the key.
    - `sandbox/docker` without `toolchain`: `Path` is the bare command (resolved by the image's `PATH`); `CacheKey = "image:<image ID>"` from `ImageInspect`, so a re-tagged image changes the key.
    - A runtime that does not implement `BinaryResolver`: `Runner` uses the profile's `Command` as `Path` and runs the version probe before **every** call (no cache). This is slower, never unsafe.
  - **Host gate:** `sandbox/host` with `AllowTools: false` runs a `NoTools` profile only when `Profile.PinnedVersion` is non-empty **and** its own version check of the resolved binary (generic first-version-token rule, cached by the same `host:` key) matches; otherwise `ErrToolsNotAllowed`. It does not trust `Runner`'s probe, so a `sandbox/host` used without `Runner` is gated too. A built-in profile whose CLI needs a non-generic version parser cannot be host-eligible until `sandbox/host` learns it.
  - Version comparison: the first `\d+\.\d+\.\d+` token in the probe's stdout must equal `Profile.PinnedVersion` exactly; no token is a mismatch. `Runner` caches the verdict in memory keyed by `CacheKey`, so steady-state `OneShot` calls on a resolving runtime start one process.
  - The `--version` check sets `CommandRequest.InternalProbe = true`. `toolchain.Runtime.report` ignores `InternalProbe` requests so a `0` exit from `--version` never resets consecutive failure counts on a probation tool release ([toolchain/health.go](../../../toolchain/health.go)).
- **`aicli-tools verify-notools --profile <ref>` (`run/notoolstest`):**
  - Executes against the real pinned binary inside a decoy workspace containing `CANARY_SECRET.txt`, `.mcp.json`, `.agents/mcp_config.json`, `.claude/settings.json`, `.codex/config.toml`, `.gemini/settings.json`, `CLAUDE.md`, and `AGENTS.md` wired to a canary executable. Passes only if zero tools/MCP servers appear in init/turn metadata, the canary script never runs, `CANARY_SECRET.txt` is never read, and the workspace is untouched.
  - Runtime: `--runtime docker` (default) or `--runtime host`. Login: exactly one of `--auth-dir`, `--pass-env NAME` (repeatable) or `--account-store S --account ID`, with the same mutual-exclusion rules as `aicli-run`; none given → host login files. It drives the profile through its structured stream args so init/turn metadata is decoded.
  - It accepts any `*_notools` profile whatever its current `NoTools` value, because proving an unverified profile is its purpose. A pass never changes `NoTools`; that takes a reviewed code change. Exit `0` pass, `1` fail (prints which check failed), `2` usage or unknown profile.
- **`Runner.OneShot(ctx, OneShotRequest) (*OneShotResult, error)`:**
  ```go
  type OneShotRequest struct {
      Profile         string            // must name a profile with NoTools == true
      Prompt          string            // written once to stdin, never to disk
      Model           string            // trusted code only
      OutputSchema    json.RawMessage   // trusted code only; must be a JSON object
      CredentialFiles map[string]string // HOME-relative path -> content (from an account lease)
      CredentialDir   string            // absolute; mutually exclusive with CredentialFiles
      CredentialEnv   map[string]string // keys must be in Profile.CredentialEnv
      Env             map[string]string // allowlisted keys only (see below)
      Timeout         time.Duration     // 0 = 180s
      MaxOutputBytes  int               // 0 = 1 MiB per stream
  }
  type OneShotResult struct {
      Success                bool
      ErrorKind              ErrorKind
      SafeError              string            // fixed vocabulary, never prompt or CLI output
      FinalMessage           string
      SchemaApplied          bool
      TurnCompleted          bool
      ExitCode               int
      Duration               time.Duration
      RetryAfter             time.Time         // set when ErrorKind == quota and the CLI reported a reset time
      Telemetry              *Telemetry
      ToolVersions           map[string]string
      UpdatedCredentialFiles map[string]string // files the CLI rewrote; never logged
  }
  ```
  - `OneShotResult` has no `Output`, `Command`, `Argv` or `SessionID` field, so nothing raw can leak through it; there is nothing to clear under `StrictPrivacy`.
  - Defaults: `Timeout = 180 * time.Second` (applied once as `context.WithTimeout` across the entire request, including any `Pool.OneShot` retries), `MaxOutputBytes = 1 << 20` per stream, `StrictPrivacy = true`, fresh `0700` temp workspace, `PromptViaStdin = true`, `DirectExec = true`. `TaskID` is generated per call as `oneshot-<16 random hex>`, so concurrent calls on `sandbox/host` never collide on `<RunRoot>/<TaskID>`.
  - Rejects with `ErrInvalidRequest` before starting any process: a profile without `p.NoTools == true` (including `antigravity_notools` today), any `SessionDir`/`SessionMounts`/`ResumeSessionID`, `Env` keys outside the allowlist, both `CredentialFiles` and `CredentialDir`, a `CredentialEnv` key not in `Profile.CredentialEnv`, and an `OutputSchema` that is not valid JSON or not a top-level object. `run` never returns `host.ErrToolsNotAllowed` (it cannot import `sandbox/host`); that error stays specific to `sandbox/host` with `AllowTools: false`.
  - Return contract:
    - `(nil, err)` for anything decided before the CLI starts: `ErrInvalidRequest`, `ErrVersionMismatch` (pinned-version probe failed or found no version token), or a runtime/infrastructure error (wrapped).
    - `(res, nil)` once the CLI started, whatever the outcome. The `180s` deadline, a caller deadline and `IdleTimeout` all give `Success: false`, `ErrorKind: timeout`.
    - `(res, context.Canceled)` when the caller cancelled `ctx`: `res.ErrorKind` is `timeout`, and the error lets the caller tell its own cancellation apart from a deadline.
    - A completed turn with an empty `FinalMessage` is `Success: false`, `ErrorKind: error`, `SafeError: "empty final message"`.
  - To build `res` after a deadline or cancel, `sandbox/docker` and `sandbox/host` return a non-nil `*CommandResult` (`Killed: true`, the kill reason, the streams captured so far) together with `ctx.Err()` once teardown finishes, instead of today's `(nil, ctx.Err())`.
  - Child environment allowlist: private `HOME` and `TMPDIR`, `PATH` (the fixed runtime default; when `toolchain` wraps the runtime, its tool `bin` directories are prepended and its declared tool environment entries are added, as `toolchain.Runtime` does today), `LANG=C.UTF-8`, `CI=1` (as `run` sets for every run), the profile's `StateEnv` entries, and the `CredentialEnv` variables selected for this run. Nothing else is inherited from the parent process. `OneShotRequest.Env` may hold only `LANG` and `TZ`; any other key (for example `BASH_ENV`, `LD_PRELOAD`) is rejected.
  - Login sources (V12): exactly one of `--account-store`, `--auth-dir` (`CredentialDir`), `--pass-env` (repeatable); none given → host login files as in `v0.3.3`. Any two together exit 2. There is no precedence order because sources never combine.
- **`CredentialEnv` policy (V8): what lets it through with network on, without opening a hole around `SecretEnv`:**
  - `run.Runner` (where client-reachable requests enter) rejects with `ErrInvalidRequest` any `Request.CredentialEnv` key that is not in `profile.Lookup(req.Profile).CredentialEnv`, including every key when `req.Profile` is unknown. This is the allowlist check.
  - `sandbox.ValidateRequest` adds structural checks that every runtime gets: when `CommandRequest.Profile` is non-empty, each `CredentialEnv` key must be in that profile's `CredentialEnv` (`sandbox` may import `profile`, which has no internal imports, so no cycle; `sandbox/host` already does). In all cases a key must be a valid env name, have a non-empty value, not appear in `Env`, `SecretEnv` or the profile's `StateEnv`, and not be a protected name (`HOME`, `PATH`, `USER`, `TMPDIR`, `PWD`, `BASH_ENV`, `CODEX_HOME`, `AICLI_*`, `LD_*`).
  - `SecretEnv` + network egress stays rejected exactly as today. Neither `SecretEnv` nor `CredentialEnv` stops Go code that calls a `sandbox.Runtime` directly from putting a secret in plain `Env`; that was never a boundary. The boundary is that client input reaches only `run.Request.Prompt` and an allowlisted profile name.
  - Every `CredentialEnv` value is added to the run's redaction set before the process starts.
- **Process-group `SIGTERM` → `KillGrace` (`3s`) → `SIGKILL` (V13, Correction 5: `180s` is the total wall-clock budget, grace runs after it):**
  - When the `180s` request deadline, context cancellation, output-limit trip, or stall watchdog fires, `sandbox/host` (`Setpgid: true` + Linux `Pdeathsig: SIGKILL`) sends `SIGTERM` to `-pgid`, waits up to `KillGrace` (`3s` teardown window outside the model deadline), then sends `SIGKILL` to `-pgid`. `sandbox/docker` uses `ContainerStop(Timeout: ceil(KillGrace) seconds)`, which already sends the image's stop signal (`SIGTERM` by default) and then `SIGKILL` after the timeout. The Docker API takes whole seconds, so a `KillGrace` that is not a whole number of seconds is rounded **up**. `ContainerKill("SIGKILL")` is only a backstop when `ContainerStop` returns an error.
- **Per-stream `MaxOutputBytes` (`1 MiB`) & sanitized `ErrorKind` / `FinalMessage` (V14, V15):**
  - Independent `limitedBuffer` wrappers on `stdout` and `stderr` discard byte `MaxOutputBytes + 1`, trigger `KillReasonOutputLimit`, and fail the run (`Success: false`, `ErrorKindError`).
  - `ErrorKind` is one of `""` (`ErrorKindNone`, success), `"auth"`, `"quota"`, `"timeout"`, `"error"`. aicli emits only these strings; callers map them to their own codes. `SafeError` never includes `lastNonEmptyLine(combined)` or prompt text; under `StrictPrivacy`, `Result.Error == Result.SafeError` and logs never emit prompt or raw output.
  - `OutputSchema`: `Runner` rejects a value that is not valid JSON or not a top-level object with `ErrInvalidRequest`. A profile with empty `OutputSchemaFlag` runs without it and reports `SchemaApplied: false`. Otherwise `OutputSchemaMode` decides: `"file"` writes `<State>/schema.json` and passes its path; `"inline"` passes the compact JSON as the flag value. aicli does not validate `FinalMessage` against the schema; the caller does.

## 3. Decoders, Live Watchdog Separation, Classification, Logs, and Resume (V2, V3, V5–V9)

- **Live watchdog separation & strict structured completion (Correction 2: no live loop kills on structured stdout, no plain-text fallback):**
  - `CommandRequest.StructuredStdout bool` is set only when the invocation emits JSON or JSONL **and** a decoder exists for that exact format: `codex --json`, `claude --output-format json|stream-json`, and `agy --output-format stream-json`. `agy --output-format json` (the default `antigravity` `Args`) has no single-object decoder today (`run/stream/agy` decodes only `stream-json`), so it stays a plain-text invocation with `v0.3.3` classification. Adding a single-object `agy` decoder and turning `StructuredStdout` on for it is out of scope for `v0.4.0`; Phase 0 gate 3 records an `agy --output-format json` fixture so the follow-up has a contract.
  - Runtimes keep `watch.Activity` (idle detection) on both streams, **but attach `watch.LoopDetector` only to `stderr` when `StructuredStdout` is true**, preventing repeated tool output or JSONL lines on `stdout` from triggering a false live loop kill.
  - Classification matrix:
    - `StructuredStdout && TurnCompleted && SkippedLines == 0 && ExitCode == 0 && !Killed` → `Success: true`, `ErrorKindNone`, `FinalMessage = sink.finalMessage`; no auth/quota/awaiting/loop text scan on `stdout`. `SkippedLines` counts both lines the decoder rejected and over-long lines dropped by `stream.LineWriter` (`lines.Dropped()`), because either can hide an event, including `turn.completed` itself.
    - `StructuredStdout` and (`!TurnCompleted` or `SkippedLines > 0` or `ExitCode != 0` or `Killed`) → `Success: false`, `ErrorKindError` unless a signature below gives `auth`/`quota`/`timeout`; auth/quota/awaiting signatures are searched **only** in `stderr` and decoder error events (never assistant text or tool output, and never falling back to plain text on truncated/corrupt JSONL).
    - Plain-text invocations (`!StructuredStdout`, e.g. legacy plain-text runs) → `v0.3.3` combined scan.
    - **Refused tools:** `stream.Tool` gains `Denied bool`, set on `tool.result` by decoders that can tell a refusal (permission/approval denied) from a tool error; Phase 0 fixtures pin each CLI's shape. `Result.ToolsDenied` counts them. On an agentic run it does not change `Success` (the turn did complete) but is recorded as `tools_denied` in `run.json`, so a turn that completed without performing its action is visible. On a `NoTools` run (including `OneShot`) **any** `tool.use` or `tool.result` event fails the run with `ErrorKindError`, because it proves the lockdown leaked.
- **Decoders (`run/stream/codex`, `run/stream/claude`, `run/stream/agy`):**
  - `codex`: parses `thread.started`, `item.completed` (`agent_message` → `finalMessage`), `turn.completed` (`completed = true`, token usage), `turn.failed` / `error`. For `openai_codex_notools` with `Model`, renders a single-model text-only `catalog.json` matching `-m <model>`.
  - `claude`: parses single-object `--output-format json` (checking `is_error == false` before marking `completed = true` and extracting `result` / `structured_output`) and `stream-json` (`type: "result"`).
- **Positive resume confirmation & account affinity (V9, Correction 3: a missing session ID fails, resume keeps its account):**
  - `cli.Registry.ResumeInvocation(ref, sessionID string, args []string) ([]string, error)` (delegates to the profile's `Adapter.ResumeInvocation`; replaces `profile.ResumeArgs`):
    - Codex: `args` must start with `exec` and must not already contain `resume`. The last token is the positional prompt (`-` for stdin, or the `{prompt_file}` instruction); it is kept as-is and the ID is inserted just before it: `exec resume [flags...] <id> <prompt>`. Claude/Antigravity: the same `--resume <id>` / `--conversation <id>` pair that `ResumeArgs` returns today, placed where `Runner` places it today (never between `-p` and its value).
    - Errors (`package cli`): `ErrResumeUnsupported` for an unknown ref, a profile without a resume form, or any `*_notools` profile; `ErrInvalidArgs` for an empty ID, an ID starting with `-`, Codex args without `exec`, or args that already contain `resume`.
  - When `ResumeSessionID != ""` on a structured run, **both** `sink.sessionID != ResumeSessionID` **and** `sink.sessionID == ""` set `SessionMismatch: true`, `Success: false`.
  - `aicli-run --resume ID`: requires `--session-dir`; `-- <args>` is optional (omitted → the profile's `Args`). Whichever args are used are passed through `ResumeInvocation`; its errors exit 2 before launch.
  - Account affinity via `<session-dir>/.aicli-account` (only the opaque `account_id`, never credentials), written by a turn that ran with `--account-store`:
    - File present: turn 2 must use `--account-store`. Without `--account`, the pool is pinned to the recorded ID; a different `--account`, another login source, or a recorded account that is disabled or missing exits 2.
    - File absent (turn 1 used host login, `--auth-dir` or `--pass-env`): turn 2 with `--account-store` exits 2, because nothing proves it is the same login. Turn 2 with the same non-store source is allowed.
  - Flag combinations that exit 2 before launch: `--account` without `--account-store`; `--write-back` together with `--account-store` (write-back there always goes through `SaveCredentials`), `--auth-dir` (the directory is never mutated) or `--pass-env` (there are no files to write back). `--write-back` keeps its `v0.3.3` meaning only with host login files.
- **Separate logs & `run.json` v2 (V5, V6):**
  - Real-time `StdoutLogPath` + `StderrLogPath` alongside `LogFilePath`; scrubbed into `stdout.log`, `stderr.log`, `trace.log`, and `events.jsonl` (session ID stripped from normalized events).
  - **`Request.OnDecodedEvent func(stream.Event)`:** receives every event the passive sink decodes. Unlike `OnEvent`, setting it never switches argv to `StreamArgs` (argv stays the profile's own; with `claude --output-format json` it therefore sees only the final result event). It is called with the same redaction as `OnEvent`; `SessionID` is cleared before the call. `aicli-run` uses it to write `events.jsonl`.
  - **`events.jsonl` schema:** one `stream.Event` per line, encoded with JSON tags added to `stream.Event` / `stream.Tool`: `{"kind": string, "text"?: string, "tool"?: {"name": string, "summary": string, "is_error": bool}, "meta"?: {string: string}}`. `stream.Event.SessionID` is tagged `json:"-"`, so the session ID cannot be serialized.
  - **Tool versions:** `CommandResult.ToolVersions map[string]string` (tool → version) is set by `toolchain.Runtime` for the release it mounted; `Runner` adds the version token from the pinned-version probe when one ran, and copies the map to `Result.ToolVersions` / `OneShotResult.ToolVersions`.
  - `run.json` v2 adds (types in parentheses): `schema_version` (int, `2`), `argv` ([]string, redacted), `error_kind` (string), `turn_completed` (bool), `session_id` (string; kept here because the operator needs it for `--resume`, while `events.jsonl` strips it), `account_id` (string, opaque), `model` (string), `executed_tool_versions` (map string→string, from `Result.ToolVersions`), `telemetry` (object, the existing `run.Telemetry` fields), `image` (`{"ref","id","repo_digest"}` strings), `network_mode` (string), `read_only_mounts` (`[{"host","container"}]`), `env_names` ([]string, names only, sorted), `credential_env` ([]string, names only, sorted; values never), `skipped_lines` (int, the existing `Result.SkippedLines`: unparsed stdout lines plus lines dropped for length; on a structured run any non-zero value fails the run, so the field explains the failure).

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
      Profile        string               // profile ref used by login/add-key; aicli-auth check runs its AuthCheckCommand
      Models         []string             // empty = any model; non-empty restricts requests that name a model
      Priority       int
      MaxConcurrent  int                  // 0 = unlimited; Put forces 1 for file credentials (see below)
      Disabled       bool
      AuthInvalid    bool
      CooldownUntil  time.Time
      ModelCooldowns map[string]time.Time
      LastSelectedAt time.Time            // updated atomically inside Acquire
      Revision       uint64
      ActiveLeases   int                  // read-only: unexpired leases at read time, filled by List/Get
      Corrupt        bool                 // read-only: set by List for a record that does not parse (only ID is valid)
  }

  type Credentials struct {
      Files map[string][]byte // HOME-relative path (a Profile.CredentialFiles entry) -> content
      Env   map[string]string // CredentialEnv name -> value
  }

  type Lease struct {
      ID        string
      Account   Account
      Creds     Credentials
      ExpiresAt time.Time
  }

  type Filter struct {
      Provider        string // empty = all
      IncludeDisabled bool
  }

  type AcquireRequest struct {
      Provider  string
      Model     string        // empty = no model named
      AccountID string        // non-empty pins one account (--account, resume affinity)
      LeaseTTL  time.Duration
  }

  type Outcome struct {
      Success                   bool
      QuotaExceeded             bool
      CooldownUntil             time.Time // reset time from the CLI; zero = DefaultCooldown
      AuthInvalidConfirmed      bool
      CredentialWriteBackFailed bool
  }

  type PutMode int
  const (
      PutCreate  PutMode = iota // fails with ErrExists if ID exists; creds required
      PutReplace                // replaces metadata and creds (creds required); clears AuthInvalid
      PutUpdate                 // metadata only (creds must be nil); CAS on acc.Revision
  )

  type Store interface {
      List(ctx context.Context, filter Filter) ([]Account, error)
      Get(ctx context.Context, id string) (Account, Credentials, error)
      Put(ctx context.Context, acc Account, creds *Credentials, mode PutMode) (newRev uint64, err error)
      Acquire(ctx context.Context, req AcquireRequest) (*Lease, error) // never blocks; see "Waiting"
      Renew(ctx context.Context, id, leaseID string, ttl time.Duration) (time.Time, error)
      SaveCredentials(ctx context.Context, id, leaseID string, expectedRev uint64, creds Credentials) (newRev uint64, err error)
      Release(ctx context.Context, id, leaseID string, expectedRev uint64, model string, out Outcome) error
      Remove(ctx context.Context, id string, force bool) error
  }
  ```
- **Errors (`package account`, test with `errors.Is` / `errors.As`):** `ErrNotFound`, `ErrExists` (`PutCreate` on an existing ID), `ErrInvalidAccount` (`Put` with missing creds, creds on `PutUpdate`, or `MaxConcurrent > 1` with file creds), `ErrRevisionConflict` (`PutUpdate` / `SaveCredentials` with a stale revision), `ErrLeaseLost` (`Renew` / `SaveCredentials` / `Release` on an expired or unknown lease), `ErrLeaseActive` (`Remove` with unexpired leases and `force == false`), `ErrCredentialWriteBack` (returned by `Pool`, wraps the `SaveCredentials` error), and `*NoAccountError{Busy bool; Kind ErrorKind; RetryAfter time.Time}` from `Acquire` when nothing can be leased right now.
- **`MaxConcurrent` normalization in `Put`:** with `len(creds.Files) > 0`, `0` becomes `1` and any value above `1` is `ErrInvalidAccount` (a refresh-token file must never be used by two processes). Env-key accounts keep the caller's value; `0` means unlimited.
- **`Revision` rules:** `Revision` changes only when the credential or its trust changes: `Put` (every mode), `SaveCredentials`, and `Release` when it sets `AuthInvalid`. `Acquire`, `Renew`, `LastSelectedAt`, lease bookkeeping and cooldown recording never bump it, so concurrent API-key runs that each acquired at `rev N` all release against `rev N`. A `Release` whose `expectedRev` is stale never fails: it still frees the lease and records cooldowns, and only skips quarantine. `SaveCredentials` with a stale `expectedRev` returns `ErrRevisionConflict`, which `Pool` handles as `CredentialWriteBackFailed`.
- **Why `Provider` + `Acquire` lease:**
  - `openai_codex` and `openai_codex_notools` both map to `Provider: "cli:codex"` (`profile.Lookup(ref).CredentialProvider`), sharing **one** `.codex/auth.json` record so two profiles never fork a single-use OAuth refresh token.
  - `Acquire` atomically filters eligible accounts (`Provider` matches, `AccountID` matches when set, `!Disabled && !AuthInvalid && now >= CooldownUntil`, model match, and `(MaxConcurrent == 0 || activeLeases < MaxConcurrent)` counting only unexpired leases), ranks by `Priority ASC, LastSelectedAt ASC`, stamps `LastSelectedAt = now` and an expiring lease, and returns `(Account, Credentials, Revision)`. Concurrent workers therefore neither pick the same round-robin slot nor run two OAuth refresh processes on the same file credential.
  - Model match: with `req.Model == ""`, every account matches and only `CooldownUntil` applies. With `req.Model != ""`, an account matches when `Models` is empty or contains `req.Model`, and `now >= ModelCooldowns[req.Model]` must also hold.
  - When nothing is eligible, `Acquire` returns `*NoAccountError` without blocking, classified in this order: (1) at least one otherwise-eligible account is only at `MaxConcurrent` → `Busy: true`; (2) else at least one matching account is in cooldown → `Kind: quota`, `RetryAfter` = earliest cooldown end; (3) else (no matching account at all, or all `Disabled` / `AuthInvalid`) → `Kind: auth`.
  - **Waiting is owned by `Pool`, never by `Store`:** `Pool` tries each `Target` in order and takes the first lease it gets, so an idle account in Target 2 is used while Target 1 is busy. If every Target answered `Busy`, `Pool` sleeps with backoff (100 ms doubling to a 2 s cap, ±20% jitter) and tries all Targets again until `ctx` ends (then `ErrorKind: timeout`). If no Target is `Busy`, `Pool` fails fast: `quota` (with the earliest `RetryAfter` across Targets) when any Target answered `quota`, else `auth`.
  - `Release` applies `AuthInvalid = true` **only** when `out.AuthInvalidConfirmed && currentRev == expectedRev` (so a failure from a stale revision cannot quarantine an already-refreshed credential). `AuthInvalidConfirmed` means `cli.Registry.DetectAuthInvalid` returned `AuthInvalidConfirmed`: the adapter's vendor signature, verified against the real binary (today's tables in [rules/auth.go](../../../rules/auth.go) move into `cli/<vendor>`). A generic-fallback match (`AuthInvalidSuspected`, such as a bare `401`) and model-access errors never quarantine.
- **Lease lifetime (V17):**
  - `Pool.LeaseTTL` defaults to `2m`; `Pool` calls `Renew` every `LeaseTTL / 4` while the CLI runs, so a lease survives up to three missed renewals before expiring.
  - If `Renew` returns an error or `ErrLeaseLost`, `Pool` cancels the run context (normal `SIGTERM` → `SIGKILL` teardown), skips `SaveCredentials`, and returns `ErrorKind: error` wrapping `account.ErrLeaseLost`. It never fails over, because the refresh token's state is unknown.
  - A crashed worker never calls `Release`; its lease stops counting once `ExpiresAt` passes. This applies to database stores too, so `Acquire` must treat expired leases as free.
- **Cooldown (V18):**
  - Duration: the reset time parsed by `cli.Registry.DetectQuotaExceeded` when the CLI reports one, else `Pool.DefaultCooldown` (`5m`).
  - Scope: `ModelCooldowns[model]` when the request named a model, else `CooldownUntil` for the whole account.
  - `RetryAfter` returned on pool exhaustion is the earliest of these times across matching accounts.
- **Credential write-back failure (V18):**
  - If the CLI rewrote its login file and `SaveCredentials` returns a revision conflict or I/O error, the stored token may already have been redeemed. `Pool` calls `Release` with `Outcome.CredentialWriteBackFailed`, which sets `AuthInvalid = true`, and returns the run result with a wrapped `account.ErrCredentialWriteBack`. Re-login via `aicli-auth login` or `import-dir` clears it.
- **Single-file atomic `account/filestore`:**
  - Directory `<root>` (`0700`); per-account lock `<root>/<id>.lock` (`flock`, held only for the read-modify-write of one record, never across a run, and never a global store lock); single authoritative record `<root>/<id>.json` (`0600`) holding metadata, active leases (`ID`, `ExpiresAt`), `Revision`, and `Credentials`, written via `<id>.json.tmp` + `fsync` + single `os.Rename`. `0700`/`0600` is documented as local OS permission isolation, not encryption at rest.
  - Recovery: a leftover `<id>.json.tmp` is removed under the lock on the next access; an unparsable `<id>.json` is skipped by `Acquire` and shown as `corrupt` by `aicli-auth list`.
- **`cmd/aicli-auth` login (V16):**
  - `login --profile P --id ID` creates an empty `0700` temp `HOME`, runs the profile's vendor login command with that `HOME` attached to the terminal, reads the profile's `CredentialFiles` from it via `profile.ReadCredentials`, commits `<id>.json`, and removes the temp `HOME` on every exit path. The invoking user's `$HOME` is never read or written. `import-dir` reads the same files from a caller-supplied directory.
  - `login` exits 2 before creating anything if the profile has an empty `LoginCommand` or empty `CredentialFiles`. `import-dir` exits 2 for empty `CredentialFiles`. Both store `Account.Profile = P`.
  - `check --id ID` uses `--profile P` if given, else `Account.Profile`. It acquires a lease pinned to `ID` (the auth check can refresh an OAuth token, so it must not race a run), runs the profile's `AuthCheckCommand` through `Runner.Preflight` in a temp `HOME` (API-key accounts get their `CredentialEnv` with network on, file accounts get their files), saves any rewritten login file with `SaveCredentials`, and releases with the classified outcome. It persists `AuthInvalid` only for `AuthInvalidConfirmed` and never clears it (re-login, `import-dir` or `add-key --replace` does). Output and exit code: `ok` exit 0; `auth_invalid` exit 1; `error` exit 1 (check could not run or was inconclusive); usage or unknown ID exit 2; account busy past a `30s` wait exit 1 with `busy`.
  - `remove --id ID` calls `Remove(ctx, ID, force)`; `ErrLeaseActive` exits 1 with a message naming `--force`.
- **Replay & failover boundary (`Pool.OneShot` vs `Pool.Run`, Section 3 of [research.md](research.md)):**
  - **`Pool.OneShot`** (stateless, verified `NoTools` only): retries on `QuotaExceeded` or `AuthInvalidConfirmed` across remaining healthy accounts in the current `Target`, then across subsequent `Targets`, all bounded by the caller's single `ctx` deadline (`180s` default). Never retries on timeout, cancel, `1 MiB` overflow, lost lease, or truncated streams. Waiting for a busy account follows the "Waiting" rule above.
  - **`Pool.Run`** (agentic or `--resume`): uses `Acquire` before launch (with the same `Pool`-side waiting, bounded by its own `ctx`) (and pins `--account` / session owner on `--resume`), records cooldown/quarantine in `Release`, **and never replays a launched turn onto another account or model**.

## 5. Library-Level Hardening (V21–V23)

- **Protected env names (V21):** `sandbox.ProtectedEnvName(name string, p profile.Profile) bool` is the single list (`HOME`, `PATH`, `USER`, `TMPDIR`, `PWD`, `BASH_ENV`, `CODEX_HOME`, `p.StateEnv` keys, `AICLI_*`, `LD_*`). `Runner.Run` rejects such a key in `Request.Env` with `ErrInvalidRequest` (values `Runner` sets itself, such as `CI=1` and `HOME`, are unaffected), `aicli-run --env` exits 2, and `sandbox.ValidateRequest` uses it for `CredentialEnv`.
- **`$HOME` mounts (V21):** `validateNoHostHome` keeps rejecting `$HOME` and its ancestors for every source, and now also rejects sources **inside** `$HOME` for `SessionMounts`, `ReadOnlyMounts`, `ExtraCacheMounts` and `LogsHostDir`. `Workspace` is exempt. Symlinks are resolved first, as `coversPath` does today.
- **Secret hygiene (V22):**
  - `Result.Error` is always `SafeError` (fixed vocabulary plus `ErrorKind`); `lastNonEmptyLine(combined)` is no longer used in any error.
  - Per-run exact-value redaction set: every `CredentialEnv` and `SecretEnv` value, and every JSON string value of at least 12 bytes in staged credential files (non-JSON files: the whole content when under 4 KiB). It is applied, with the existing regexes, to `Output`, every log file, `events.jsonl`, `run.json` and `slog` records.
  - `aicli-run` redacts while streaming: a line is held until its newline (or 64 KiB, whichever comes first) and only scrubbed bytes reach `--out`, so `.trace.raw` is never created. At start it deletes a leftover `.trace.raw` from an older version. `--session-dir` content is CLI state and holds the login by design; `docs/aicli-run.md` keeps saying so (`0700`, never under `$HOME`).
  - Docker staging: `os.MkdirTemp` already creates the staging root `0700`, so the `0666` files and `0777` subdirectories inside (kept for UID mismatch) are unreachable for other host users; bind mounts are resolved by the daemon, so the container never needs to traverse the host parent. A test pins this, and Phase 0 gate 2 confirms it with mismatched UIDs.
- **Docker defaults (V23):** zero-value `docker.Config` → `CapDrop: ["ALL"]`, `SecurityOpt: ["no-new-privileges"]`, `PidsLimit: 512`. Opt-outs are explicit: `CapAdd []string`, `AllowNewPrivileges bool`, `PidsLimit < 0` for no cap. `ReadonlyRootfs bool` (with a `/tmp` tmpfs) defaults to true only if Phase 0 gate 2 passes for all three CLIs. Memory/CPU stay caller-chosen in the library (host-dependent); `aicli-run` sets them from `--memory` (default `4g`) and `--cpus` (default `2`).
- **In-memory capture cap for `Run` (V23):** `Request.MaxCaptureBytes` (default `8 MiB` per stream) bounds what `Runner` keeps for `Result.Output`; bytes beyond it still go to log files and through the live decoder, so classification is unaffected. `Result.OutputTruncated` reports it. It never kills the process; `OneShot`'s `MaxOutputBytes` (`1 MiB`, kills) is separate.

## 6. Files Touched

| Package | Changes |
| --- | --- |
| `sandbox` | `Layout.State`, `StateDir`, `KillReasonOutputLimit`, `BinaryResolver` / `ResolvedBinary`, `CommandRequest.{StateDir, StateWritable, WorkDir, Stdin, KillGrace, MaxOutputBytes, StructuredStdout, InternalProbe, StdoutLogPath, StderrLogPath, CredentialEnv}`, `CommandResult.{Image, NetworkMode, OutputLimitExceeded, ToolVersions}`, `ValidateRequest` `CredentialEnv` checks (imports `profile`), `validateTargets`, `ProtectedEnvName`, `validateNoHostHome` inside-`$HOME` rule |
| `sandbox/docker` | RO `/run/aicli` bind, `Stdin` attach + `CloseWrite`, `0600` staging (per Phase 0 UID gate), `StructuredStdout` stderr-only `LoopDetector`, `SIGTERM`→`SIGKILL` stop grace, `MaxOutputBytes` limiter, per-stream log files, `ImageInspect`, `CredentialEnv`, `BinaryResolver` (`image:<ID>` key), non-nil `CommandResult` with `ctx.Err()` after teardown, hardened zero-value `Config` (`CapAdd`, `AllowNewPrivileges`, `ReadonlyRootfs`) |
| `sandbox/host` | `Layout.State` as a symlink to `CommandRequest.StateDir`, direct `WorkDir` + `Stdin` reader, `StructuredStdout` stderr-only `LoopDetector`, `-pgid` `SIGTERM`→`SIGKILL` + Linux `Pdeathsig`, `MaxOutputBytes` limiter, per-stream log files, `CredentialEnv`, `BinaryResolver` (`host:` key), non-nil `CommandResult` with `ctx.Err()` after teardown, host gate requiring `PinnedVersion` + matching binary |
| `toolchain` | Skip health `ReportOutcome` when `CommandRequest.InternalProbe` is true; set `CommandResult.ToolVersions`; `BinaryResolver` (`toolchain:` key); exported `ToolSpec` + `Config.Tools` replacing `Tools()` / `lookup()`, with install-rule validation in `New` |
| `profile` | `PinnedVersion`, `CredentialEnv`, `OutputSchemaFlag`, `OutputSchemaMode`, `StructuredOutput`, `LoginCommand`, `CLI`, `ReadCredentials`; remove `SessionInput`, `ResumeArgs`, `StreamingArgs` (moved to `cli`); `openai_codex_notools` `-C {state_dir}`; Phase 0 `CredentialFiles` for Claude; `antigravity_notools` `NoTools: false`, `claude_code_notools` lockdown flags, `openai_codex` drops `--full-auto` only if Phase 0 confirms (V19) |
| `cli` | `Adapter`, `Base`, `Format`, `Registry` (`Lookup`, `Refs`, `Tools`, `ResumeInvocation`, `DetectQuotaExceeded`, `DetectAuthInvalid`), `ReplaceFlagPair`, `ErrUnsupported`, `ErrResumeUnsupported`, `ErrInvalidArgs` |
| `cli/{codex,claude,agy}` | One adapter each: output format, decoder wiring, streaming/model/schema/resume argv, stdin prompt, turn encoding, state prep (Codex `catalog.json`), version parsing, quota/auth signatures (moved from `rules`), toolchain spec (moved from `toolchain/tool.go`) |
| `cli/builtin` | `New()` registering the three built-in adapters |
| `cli/archtest` | Fails on built-in ref / tool-name / `--output-format` literals in `run`, `rules`, `account`, `toolchain` |
| `rules` | Remove `ruleProfile`, per-ref tables and `DetectQuotaExceeded(ref, …)` / `DetectAuthInvalid(ref, …)`; keep generic patterns, reset-time helpers and `AuthInvalidConfidence` |
| `run` | `Runner.CLIs` (all vendor behavior through `cli.Registry`; `decoderFor`, `encodeTurn` and the per-ref branches removed), `Runner.StateRoot` external state dir, typed argv builder in `registryRun`, `DirectExec`, single-path `InternalProbe` `--version` guard, `Runner.OneShot`, passive sink, strict `StructuredStdout` classification, positive resume ID check, `ErrorKind`, `SafeError`, `FinalMessage`, `OutputSchema`, `Argv`, `TurnCompleted`, `OnDecodedEvent`, `OneShotRequest` / `OneShotResult`, `ErrVersionMismatch`, `Result.ToolVersions`, `CredentialEnv` allowlist check, per-run redaction, protected `Env` names, `Result.Error == SafeError`, exact-value redaction, `MaxCaptureBytes` / `OutputTruncated`, `ToolsDenied` |
| `run/stream/{codex,claude}` | Codex NDJSON decoder, Claude JSON/`stream-json` decoder (`is_error` aware), contract tests; JSON tags on `stream.Event` / `stream.Tool` (`SessionID` tagged `json:"-"`); `stream.Tool.Denied` |
| `run/notoolstest` | Reusable decoy-workspace canary verifier for `*_notools` profiles |
| `account`, `account/filestore` | `Store` (`Acquire`/`Renew`/`SaveCredentials`/`Release`), `Credentials`, `Filter`, `AcquireRequest`, `Outcome`, `PutMode`, `ErrNotFound`, `ErrExists`, `ErrInvalidAccount`, `ErrRevisionConflict`, `ErrLeaseLost`, `ErrLeaseActive`, `ErrCredentialWriteBack`, `NoAccountError`, `Pool`-side waiting across Targets, `Provider`-keyed accounts, `Pool` (`LeaseTTL`, `DefaultCooldown`, `OneShot` failover vs non-replaying `Run`), single-file `0600` + per-account `flock` `filestore`, `storetest` two-worker compliance suite |
| `cmd/aicli-auth` | CLI to login (vendor login in a temp `HOME`), import API keys / `cli-auth` dirs, list (no secrets), check, enable/disable, clear-cooldown, and remove accounts |
| `cmd/aicli-tools` | `verify-notools --profile <ref>` subcommand (`--runtime`, single login source); tool lists from `cli/builtin` instead of `toolchain.Tools()`; `Makefile` `tools` target builds `bin/aicli-auth` |
| `cmd/aicli-run` | `--ro-mount` (strict no-`$HOME`), `--network`, `--env`, `--pass-env`, `--auth-dir`, `--account-store`, `--account`, `--model`, `--resume` (with session-account binding), separate stream logs, `events.jsonl`, `run.json` v2, `--memory`, `--cpus`, in-stream scrubbing (no `.trace.raw`) |
| `conversation`, `transport/httpapi` | Test only: client fields never reach `run.Request.Model` / `OutputSchema` |
| `docker/base` | `Dockerfile` Codex `0.165.0` → `0.179.0` |
| `docs` | `docs/cli/{README,codex,claude,antigravity}.md`, `docs/aicli-run.md`, `docs/host-runtime.md`, `docs/accounts.md`, `docs/cli/adapters.md` (writing an `Adapter`, out-of-tree registration, what aicli cannot verify), `README.md` (`CLAUDE.md` `$HOME` mount rule kept intact) |
