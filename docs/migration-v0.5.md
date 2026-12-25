# Migrating from v0.4 to v0.5

What changes for code that calls aicli (a Go service, an evaluation harness), for stores a host implements, and
for people who run its commands. Coming from v0.3.x, read [the v0.4 page](migration-v0.4.md) first.

v0.5 is a breaking release. Plan for these before the upgrade:

1. **Everybody signs in again.** Accounts are kept in a new format in a new place ([below](#accounts-and-logins)).
2. **CLIs have to be upgraded.** Only Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3 have a record.
3. **Stores of your own need new columns and methods** ([below](#stores-you-implement)); rerun `storetest`.
4. **Imports change** for profiles, decoders and adapters ([below](#removed-or-moved)).

How to put the new version beside the old one, and go back, is in
[Moving an installation](routing.md#moving-an-installation).

## Removed or moved

| v0.4 | v0.5 |
|---|---|
| `profile.Lookup`, `profile.List` | `cli/profileset.Lookup` and `List` |
| `run/stream/codex`, `run/stream/claude`, `run/stream/agy` | `cli/codex/codexstream`, `cli/claude/claudestream`, `cli/agy/agystream` |
| `cli.Base`, `cli.NewRegistry` for adapters of your own | gone: adapters are built in only, and `NewRegistry` cannot be called from another module. Capabilities are optional interfaces. See [cli/adapters.md](cli/adapters.md) |
| `toolchain.ToolSpec.Manifest` (a bool) | a `toolchain.Manifest`: `URL` (with `{arch}`), `DownloadPrefix` and `File`. Only a `ToolSpec` of your own with `Manifest: true` must change |
| `toolchain.DefaultManifestBase`, `Installer.ManifestBase` | gone; the address is in the spec |

## Accounts and logins

- **Sign in again.** `account/filestore` uses a new format in a new default place, `$HOME/.aicli/v2/accounts`. The
  old directory is neither read, converted nor deleted, and pointing `--store` or `AICLI_ACCOUNT_STORE` at it fails
  with `ErrUnsupportedFormat`. Keep it to roll back.
- **A crash can require a new sign-in.** When a run ends without accounting for the login files it was lent, the
  account becomes `uncertain` and is not used until someone signs in again. See [accounts.md](accounts.md). A failed
  write-back now gives `Account.Uncertain`, not `AuthInvalid`. Clients should add the status `uncertain`.
- **`account.Pool.Logger`** is new. Set it to get the warning about login files that were not deleted.
- **`aicli-auth`** gained `--owner`, `--scope`, `--groups`, `--label` and the `set` command. `list` has three more
  columns, so scripts that parse it by position need updating.

## Stores you implement

Rerun `storetest` for each. New columns can be nullable; records without them keep working.

- **`account.Store`**
  - Persist `Account.Owner`, `Scope`, `Groups` and `Label`, and honor `AcquireRequest.Subject`, `Routing` and
    `Prefer`. Records without these fields read as `global`, so nothing becomes private by accident.
  - Persist `Account.Generation` and a generation per lease, set `Account.Uncertain`, return `KindUncertain` and
    persist `AcquireRequest.Holder`.
  - Add `ClaimRecovery` and `SaveRecovered`, for `account.Recoverer`, which `janitor` runs.
- **`conversation.Store`**
  - Persist `Conversation.Model`, `Effort` and `Task`, and `Turn.Model`, `Effort`, `AccountID`, `Reason` and `Route`.
    An empty model or effort means the default of the CLI.
  - Add `ClaimStaleTurn` and a column for `Turn.Recovering`. `RenewLease` and `FinishTurn` return `ErrTurnNotRunning`
    for a finished turn and for a worker whose turn was claimed.
- **`conversation.RoutingStore`** is new and optional: only routed conversations need it.

## Runs

- **Results beside an error.** `run.Runner.Run`, `OneShot`, `Check` and `sandbox.Runtime.Run` can now return a non-nil
  result with an error. Store its `UpdatedCredentialFiles`: a cancelled run may have refreshed the login.
- **`sandbox.ErrNotStopped`**, wrapped in an error, means the CLI may still be running. It is also returned when a
  login file cannot be read back after a run, which was taken for unchanged before.
- **`Result.ErrorKind`** can be `out_of_memory`.
- **`Result.SessionMismatch`** is also set when the CLI says that it no longer has the session to resume, with an empty
  `SessionID`. It is not set for a run that failed before that for a reason of its own (a dead login, a quota, a kill).
- **`run.Result`** gained `UndecodableLines` and `OverlongLines` (`SkippedLines` is still their sum) and
  `LogIncomplete`. `run.json` has the same three and `run_id`.
- **`openai_codex`** also passes `--disable apps --disable plugins`: jobs no longer load the apps connected to a ChatGPT
  account, nor the plugins that Codex downloads by itself.
- **Output printed on SIGTERM is kept** in `sandbox/docker` when a run hits its time limit or is cancelled.
- **`docker.Config.ReadonlyRootfs`** and `aicli-run --readonly-rootfs` are new and off by default: the image's file system
  is read-only, and `HOME` and `/tmp` are in memory.
- **Pinned versions.** The base image has Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3, and the no-tools profiles
  accept only that version of Claude Code and Codex. A host that runs `aicli.Client` on an older CLI has to upgrade it
  or set `AllowUnverifiedJobs`.
- **`sandbox.CommandRequest.StdinStream`** is new: stdin as a stream, for a command that must be answered while it runs.
  A runtime of your own must support it or refuse a request that sets it.
- **`aicli-run`**: a first argument that is not a flag is a command. The form with `--profile` is unchanged. A full disk
  under its logs no longer makes it exit 1 without a `run.json`: it warns and sets `log_incomplete`.

## HTTP

- **`transport/httpapi.Config`** can take a `Client` and `Subject` instead of `Service` and `Authenticate`; its errors
  then use the kinds of package `routing`. The profile-based service and handler still work. See [routing.md](routing.md).
- **New codes**: `no_account` (only with `Config.Accounts`), and `400 option_not_allowed` for a model or effort that is
  not allowlisted. Clients that switch on the codes should add them.
- **Logs.** `httpapi.Config.Logger` used to get errors only. It now also gets one info record per request. Error bodies
  gained `requestId`; see [conversation.md](conversation.md#request-ids).
- **The login terminal** (`capture/wsgorilla`) no longer sends the text of a failed session to the browser, because it
  could name paths of the host. The client gets a fixed sentence and a `requestId`; set `Handler.Logger` to see the
  cause. The error of a `Seed` hook is still sent.
- **The server can run the login command.** Set `Options: api.LoginSession` on the `wsgorilla.Handler`: the ticket's
  profile then decides the command and its environment, and the terminal closes when the login is saved. A page that
  typed the command itself must stop doing so. Without `Options` it is a shell, as before.

## Conversations

- **`user.message` events** carry `meta.request_id` when the message came with a request ID. JSON exports include it.
- **Tokens of a resumed Codex turn** are those of the turn, not of the whole session. A conversation that was started
  before the upgrade has no count for its next Codex turn. Stored events are not changed.

## `@aicli/ui` 0.3.0

- `Conversation.profile` is optional, because a routed conversation has a `route` instead.
- New: components for prompts, routing, models and accounts (see [routing.md](routing.md#web) and
  [accounts.md](accounts.md)), `ApiError.attempts`, `TurnView.requestId` and `TurnView.history`.
- `TurnStatus` has `silent`. `Conversation` sets it, and the status line then says after 15 seconds that the CLI has
  shown no output yet.

## New

- **`transport/accountapi`**: accounts, sign-in, model lists and quota over HTTP. See [accounts.md](accounts.md).
- **`aicli.Client`** (root package) and `routing`: prompts, jobs and conversations without naming a CLI. See
  [routing.md](routing.md). `aicli.BuiltinProviders()` gives every CLI that aicli ships, for `aicli.Config.Providers`,
  and `aicli.Result.Attempts` and `aicli.Config.Logger` show [what was tried](routing.md#what-was-tried).
- **`routing.Operation`**: `OpAsk`, `OpJob` and `OpChat`, with what each needs from a CLI. `Client.ChoiceList` takes one,
  `GET /models` accepts `for=chat`, and `aicli-run models list` has `--for`. Ask for the choices of a conversation with
  `chat`: some models can do a job and not continue a session.
- **`conversation.Transfer`** hands a conversation to another provider. It sends the messages themselves while they fit
  in `MaxBytes` (64 KiB by default) and summarizes only the older part of what does not. Without a summary the latest
  messages go alone, with a note; set `NeedSummary` to fail with `summary_unavailable` instead. See
  [routing.md](routing.md#what-a-new-session-is-told).
- **Going on under another login**, off unless `Transfer.Logins` is set: `(*aicli.Conversation).SwitchLogin`,
  `POST /conversations/{id}/switch` with `{"anotherLogin": true}` and `aicli-run conversation switch --login`.
- **`meta.history`** (`complete`, `summary` or `partial`) in the last event of a turn whose new session was told the history.
- **Effort** can be chosen, and changed in an open conversation, on Claude Code 2.1.357 and Codex 0.180.0.
- **`profile.Profile.Role`**: `profile.RoleAgent` or `profile.RoleText`. The name of a profile no longer says what it is
  for. All built-in profiles have a role.
