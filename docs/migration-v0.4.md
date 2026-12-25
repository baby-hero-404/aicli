# Migrating from v0.3.x to v0.4

What changes for code that calls aicli (an evaluation harness wrapper, a Go service adapter) and
for people who run its commands. Only the multi-account and model/effort additions (last section)
add fields a host store must persist.

## Build

- `go.mod` requires Go 1.27.5.

## Removed or moved

| v0.3.x | v0.4 |
|---|---|
| `profile.ResumeArgs(ref, id)`, `profile.StreamingArgs(ref, args)` | `cli.Registry.ResumeInvocation` and `cli.Adapter.StreamingArgs` (get the registry from `cli/builtin.New()`, or `run.Runner.CLIs`) |
| `profile.ErrStreamingUnsupported` | `cli.ErrUnsupported` |
| `rules.DetectAuthInvalid(ref, out)`, `rules.DetectQuotaExceeded(ref, out, code)` | `cli.Registry.DetectAuthInvalid` and `DetectQuotaExceeded`; the signatures live in `cli/<vendor>` |
| `toolchain.WrapDefault(inner)`, `toolchain.Open(root)`, `toolchain.OpenDefault()`, `toolchain.Tools()`, `ContainerRoot`, `ProfileTarget` | `toolchain.WrapDefault(inner, specs...)`, `Open(root, specs...)`, `OpenDefault(specs...)`; get the specs from `reg.Tools()` |
| the Codex version guard in `run` | `profile.Profile.PinnedVersion` plus `Adapter.ParseVersion`, checked by `Runner` through `sandbox.BinaryResolver` |

## Behavior that changes

- **`Result.Error` is sanitized.** It is now a fixed sentence per `Result.ErrorKind` and never carries
  CLI output (`Result.SafeError` is the same string). `Result.Output` still holds the redacted
  output for callers that handle it deliberately. Pre-flight errors no longer include CLI output
  either. `ErrorKind` is one of `output_limit`, `idle_timeout`, `loop`, `out_of_memory`, `auth`, `quota`,
  `awaiting_input`, `exit`, `incomplete_stream`, `turn_failed`, `session_mismatch`; empty on success.
- **The selected output format determines classification.** Codex `--json`, Claude
  `--output-format json` or `stream-json`, and agy `--output-format stream-json` require a completed
  turn with no dropped or undecodable lines, even without a callback. Only stderr and decoder
  diagnostics contribute auth or quota signatures on these runs. Plain text and agy JSON retain
  the combined text scan. `Request.OnDecodedEvent` observes the selected format without changing argv.
- **A prompt on stdin starts the CLI directly**, with no `bash -lc` and no `prompt.md`. Runs with
  `Setup`, `Cleanup` or `CaptureFiles` keep the shell. The run's own files (prompt for `{prompt_file}`,
  context files, a CLI's private catalog) are in a state directory outside the workspace, mounted
  read-only at `/run/aicli`; `{state_dir}` is a new placeholder. Nothing is written to the workspace.
- **Protected environment names.** `Request.Env` can no longer set `HOME`, `PATH`, `USER`, `TMPDIR`, `PWD`, `BASH_ENV`, `ENV`,
  `CODEX_HOME`, `SHELL`, `IFS`, `AICLI_*`, `LD_*` or the profile's state variables (`sandbox.ProtectedEnvName`); such a run fails with `ErrInvalidRequest`. API keys go
  through `Request.CredentialEnv` (names the profile lists), which is allowed with network access,
  unlike `SecretEnv`.
- **`$HOME` mounts are tighter.** A mount of the host user's HOME, anything above it, or anything
  inside it is rejected, and so is a mount over the sandbox HOME itself. Session directories must sit
  outside the host HOME. A `--ro-mount`/`ReadOnlyMounts` source must not be, cover or lie inside it.
- **Docker is hardened by default.** All capabilities dropped, `no-new-privileges`, 512 processes. An empty
  (non-nil) `CapDrop` or `SecurityOpt`, or a negative `PidsLimit`, relaxes them. `aicli-run` also sets
  `--memory 4g` and `--cpus 2` (0 means no limit). A stop sends SIGTERM and waits (`KillGrace`, default 3 s)
  before SIGKILL, so the exit status of a killed run is 143 as often as 137.
- **Output is bounded.** `Result.Output` keeps the head and tail of each stream up to 8 MiB
  (`OutputTruncated`); `Request.MaxOutputBytes` kills a run that writes more (`OutputLimitExceeded`).
- **The host runtime needs a pin.** `sandbox/host` with `AllowTools: false` runs only a no-tools profile that
  has a `PinnedVersion`, and checks the binary's version itself: `openai_codex_notools` (codex 0.180.0) and
  `claude_code_notools` (claude 2.1.357). `antigravity_notools` is not host-eligible.
- **`aicli-run` output.** `trace.log` is scrubbed while it is written, and `.trace.raw` is gone (a stale
  one is deleted at the start). New: `stdout.log`, `stderr.log`, `events.jsonl`, and `run.json`
  schema version 2 (every v0.3.3 field keeps its name and meaning). New flags: `--ro-mount`,
  `--memory`, `--cpus`, `--network`, `--env`, `--pass-env`, `--auth-dir`, `--model`, `--resume`,
  `--account-store`, `--account`. The profile's arguments after `--` are still replaced as before.
- **Codex.** The base image moves from Codex 0.165.0 to 0.180.0. `--full-auto` is gone from
  `openai_codex` (proposal V19): Codex 0.179.0 rejects it in `exec` and in `exec resume`. The profile now
  passes `--dangerously-bypass-approvals-and-sandbox`; the hardened container is the sandbox. Without it
  a container run cannot write (recorded 2026-12-19: Codex's own sandbox fails in the container).
  It also passes `--disable apps --disable plugins`: jobs no longer load the apps connected to a ChatGPT
  account, nor the plugins that Codex downloads by itself.
- **Only the versions of the base image have a record**: Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3. A
  host that runs `aicli.Client` on an older CLI has to upgrade it or set `AllowUnverifiedJobs`.
- **`Result.SessionMismatch`** is also set when the CLI says that it no longer has the session to resume, with
  an empty `SessionID`. It is not set for a run that failed before that for a reason of its own (a dead
  login, a quota, a kill).

## New

`cli` (adapters), `account` (+ `filestore`, `accountmock`, `storetest`), `cmd/aicli-auth`,
`Runner.OneShot` (stateless text calls on no-tools profiles), `Runner.Check`, `run/notoolstest` and
`aicli-tools verify-notools`, `Request.{Model, OutputSchema, CredentialEnv, ReadOnlyMounts, LogWriter,
StdoutLog, StderrLog}`, `Result.{ErrorKind, TurnCompleted, FinalMessage, ToolsDenied, ToolVersions,
SchemaApplied, Image, NetworkMode}`. See [accounts.md](accounts.md) and [cli/adapters.md](cli/adapters.md).

## Risk that stays

An agentic run has open network egress when the host or container allows it: aicli does not filter
destinations (non-goal N1), so a prompt-injected agent can send what it can read to any host. Give
a run only the workspace and the login it needs, use `--network none` where the task allows it, and
do not rely on redaction as a barrier: it removes known secret values and shapes from what aicli
writes, nothing more. Credentials in `account/filestore` are not encrypted (N3).

The host runtime's version gate checks the binary it resolves at start-up. It does not defend
against the same OS user replacing that file between the check and the run; run the host runtime
only where nobody else controls your `PATH` directories.

`examples/go-server` now allows only the `antigravity` profile by default. Pass `--profiles` to
enable tool-running profiles such as `openai_codex` or `claude_code`, and only behind your own
authentication.

## Multi-account access, model and effort (additive)

Existing code keeps working; these are new fields and options. See the
[spec set](openspecs/multi-account-management/proposal.md).

- **`cli.Adapter` gained `WithEffort` and `Capabilities()`.** An adapter that embeds `cli.Base` gets
  "unsupported" and no levels; one that does not must add both methods.
- **`account.Store` implementations** persist `Account.Owner`, `Scope`, `Groups`, `Label` and honor
  `AcquireRequest.Subject`, `Routing` and `Prefer`; rerun `storetest`. Stored records without the
  new fields read as `global`, so nothing becomes private by accident.
- **`conversation.Store` implementations** persist `Conversation.Model`, `Conversation.Effort`,
  `Turn.Model`, `Turn.Effort` and `Turn.AccountID` (add nullable columns; empty means the CLI
  default); rerun `storetest`.
- **New failure code** `no_account` (only with `Config.Accounts`), and `400 option_not_allowed`
  for a model or effort that is not allowlisted. Clients that switch on these codes should add them.
- `aicli-auth` gained `--owner`, `--scope`, `--groups`, `--label` and the `set` command; `list` has
  three more columns, so scripts that parse it by position need updating.

## Closed CLI set, new account storage (breaking)

See the [spec set](openspecs/prompt-routing/proposal.md).

- **Sign in again.** `account/filestore` uses a new format in a new default place,
  `$HOME/.aicli/v2/accounts`. The old directory is neither read, converted nor deleted, and pointing
  `--store` or `AICLI_ACCOUNT_STORE` at it fails with `ErrUnsupportedFormat`. Keep it to roll back.
- **A crash can require a new sign-in.** When a run ends without accounting for the login files it
  was lent, the account becomes `uncertain` and is not used until someone signs in again. See
  [accounts.md](accounts.md). A failed write-back now gives `Account.Uncertain`, not `AuthInvalid`.
- **`account.Store` implementations** persist `Account.Generation` and a generation per lease, set
  `Account.Uncertain`, return `KindUncertain`, persist `AcquireRequest.Holder` and add
  `ClaimRecovery` and `SaveRecovered` (for `account.Recoverer`, run by `janitor`); rerun `storetest`. Clients should add the account
  state and check status `uncertain`.
- **Results beside an error.** `run.Runner.Run`, `OneShot`, `Check` and `sandbox.Runtime.Run` can now
  return a non-nil result with an error. Store its `UpdatedCredentialFiles`: a cancelled run may have
  refreshed the login. An error that wraps `sandbox.ErrNotStopped` means the CLI may still be running.
- **Profiles** are looked up with `cli/profileset.Lookup` and `List` instead of `profile.Lookup` and
  `List`. The decoders moved from `run/stream/<cli>` to `cli/<cli>/<cli>stream`.
- **Adapters are built in only.** `cli.NewRegistry` can no longer be called from another module,
  `cli.Base` is gone, and capabilities are optional interfaces. See [cli/adapters.md](cli/adapters.md).
- **`aicli.Client`** (root package) and `routing` are new. `transport/httpapi.Config` takes a `Client` and
  `Subject` instead of `Service` and `Authenticate`; its errors then use the kinds of package `routing`. The
  profile-based service and handler still work. See [routing.md](routing.md).
- **`conversation.Store` implementations** persist `Conversation.Task`, `Turn.Reason` and `Turn.Route`.
  Routed conversations also need `conversation.RoutingStore`; rerun `storetest`.
- **`conversation.Store`**: add `ClaimStaleTurn` and a column for `Turn.Recovering`. `RenewLease` and
  `FinishTurn` return `ErrTurnNotRunning` for a finished turn and for a worker whose turn was claimed;
  rerun `storetest`.
- **`sandbox.ErrNotStopped`** is also returned when a login file cannot be read back after a run. It was
  taken for unchanged before.
- **`@aicli/ui`**: `Conversation.profile` is optional, because a routed conversation has a `route` instead.
- **`aicli-run`**: a first argument that is not a flag is a command. The form with `--profile` is unchanged.
- **`sandbox.CommandRequest.StdinStream`** is new: stdin as a stream, for a command that must be
  answered while it runs. A runtime of your own must support it or refuse a request that sets it.
- **HTTP logs.** `httpapi.Config.Logger` and `accountapi.Config.Logger` used to get errors only. They now also
  get one info record per request. Error bodies gained `requestId`; see [conversation.md](conversation.md#request-ids).
- **`aicli.Result.Attempts`** and `aicli.Config.Logger` are new; see [routing.md](routing.md#what-was-tried).
  `Dispatches` no longer counts a job that failed before its CLI was started.
- **The login terminal** (`capture/wsgorilla`) no longer sends the text of a failed session to the browser,
  because it could name paths of the host. The client gets a fixed sentence and a `requestId`; set
  `Handler.Logger` to see the cause. The error of a `Seed` hook is still sent.
- **`account.Pool.Logger`** and `CheckRequest.Logger` are new. The pool no longer writes to `slog.Default()`:
  set a logger to keep its warning about login files that were not deleted.
- **`run.Result`** gained `UndecodableLines` and `OverlongLines` (`SkippedLines` is still their sum) and
  `LogIncomplete`. `run.json` has the same three and `run_id`. A full disk under the logs of `aicli-run` no longer
  makes it exit 1 without a `run.json`: it warns and sets `log_incomplete`.
- **The audit record of a turn's end** has `stored` and `failure`. A turn that another instance recovered
  meanwhile used to have the outcome `lost`; it now has the outcome of its run and `stored=false`.
- **`user.message` events** carry `meta.request_id` when the message came with a request ID. JSON exports
  include it. `@aicli/ui` has `ApiError.attempts` and `TurnView.requestId`.
- **Tokens of a resumed Codex turn** in a conversation are those of the turn, not of the whole session. A conversation
  that was started before the upgrade has no count for its next Codex turn. Stored events are not changed.
- **`toolchain.ToolSpec.Manifest`** is a `toolchain.Manifest` instead of a bool: `URL` (with `{arch}`),
  `DownloadPrefix` and `File`. Only a `ToolSpec` of your own with `Manifest: true` must change. The constant
  `toolchain.DefaultManifestBase` and the field `Installer.ManifestBase` are gone; the address is in the spec.
- **`aicli.BuiltinProviders()`** is new: every CLI that aicli ships, for `aicli.Config.Providers`.
- **`GET /providers`** of `accountapi` returns the CLI's display name as `label` (`Claude Code`, not `claude`), and adds
  `signInHosts`. In `@aicli/ui`, `readLoginOutput` takes those hosts as its second argument, and
  `onStartLogin` of `AccountManager` also gets the `provider`.
- **The server runs the login command.** Set `Options: api.LoginSession` on the `wsgorilla.Handler`: the ticket's profile
  then decides the command and its environment, and the terminal closes when the login is saved. A page that typed the
  command itself must stop doing so. When the command fails the terminal prints `accountapi.LoginFailed` and waits for
  a line (`RETRY_LOGIN` in `@aicli/ui`). Without `Options` it is a shell, as before. `capture.RunOptions` has `Profile`
  and `Command` for it, and the text of `LoginBanner` changed.
- **`profile.Profile.Role`** is new: `profile.RoleAgent` or `profile.RoleText`. The name of a profile no longer says
  what it is for. All built-in profiles have a role.
- **`routing.Operation`** is new: `OpAsk`, `OpJob` and `OpChat`, with what each needs from a CLI.
  `Client.ChoiceList` takes one, `GET /models` also accepts `for=chat`, and `aicli-run models list` has `--for`. Ask for
  the choices of a conversation with `chat`: some models can do a job and not continue a session.
- **`conversation.Transfer`** sends the messages themselves while they fit, and summarizes only the older part of
  what does not. See [routing.md](routing.md#what-a-new-session-is-told).
  - `Every` is gone: a summary is made ahead only when the messages no longer fit. Remove it.
  - `RecentOnly` is gone: sending the latest messages alone, with a note, is the default now. Remove it. A host that
    relied on the failure `summary_unavailable` sets the new `NeedSummary`.
  - `MaxBytes` is 64 KiB by default instead of 8,000 bytes, and `MaxTurns` has no limit instead of 5. Set both to keep
    the old amounts; more text reaches the other provider otherwise.
  - `Logins` is new and off: it allows `Service.SwitchLogin`. With it `Grant` may be nil, and then no provider may
    take a conversation.
  - `IncludeTools` adds one short line for each use of a tool, no longer up to 4 KiB of its result.
  - `Summarize` can get turns that failed or were cancelled (`Exchange.Unfinished`).
- **Going on under another login**: `(*aicli.Conversation).SwitchLogin`, `POST /conversations/{id}/switch` with
  `{"anotherLogin": true}`, `aicli-run conversation switch --login`, and a button in `Conversation` of `@aicli/ui`.
  `conversation.RouteView` has `AnotherLogin` and `CanSwitchLogin`, and `conversation.Switch` has `Login` and
  `AccountID`: a `RoutingStore` that keeps its fields in columns needs two more. Rerun `storetest`.
- **The last event of a turn** has `meta.history` (`complete`, `summary` or `partial`) when a new session was told the
  history. `TurnView.history` in `@aicli/ui`.
- **Effort** can be chosen, and changed in an open conversation, on Claude Code 2.1.357 and Codex 0.180.0.
- **The built-in adapters implement `cli.SecretDescriber`**, so a conversation can leave a login whose token was
  refreshed. Logins that a conversation used before the upgrade stay recorded as unknown: if one of them is refreshed or
  deleted later, a switch still fails with `transfer_refused`.
