# Accounts: several logins, one pool

`account` keeps the logins of several accounts (OAuth login files or API keys) and lends them out
one run at a time. It has no user or tenant model and no database driver: an application plugs its
storage in behind `account.Store`; `account/filestore` is a plain local directory, and
`account/accountmock` is an in-memory store for tests.

```go
store, _ := filestore.New("/var/lib/myapp/accounts", nil)
pool := &account.Pool{
    Store:   store,
    Runner:  &run.Runner{Runtime: rt},
    Targets: []account.Target{{Profile: "openai_codex_notools"}, {Profile: "claude_code_notools"}},
}
res, err := pool.OneShot(ctx, account.OneShotRequest{Prompt: "Summarize: ..."})   // stateless, text only
res2, id, err := pool.Run(ctx, req, "")                                              // agentic or resumed: one account, no replay
```

## How a run uses an account

1. `Acquire` picks the best eligible account of the profile's `CredentialProvider` (`cli:codex`,
   `cli:claude`, `cli:antigravity`) and **leases** it. Eligible: matches the provider (and the model,
   if the run names one), not disabled, not quarantined, not cooling down, and under its
   `MaxConcurrent`. Ranking: `Priority` ascending, then least recently selected, so equal accounts
   take turns. All profiles of one vendor share a provider and therefore one login record.
2. `Pool` renews the lease every `LeaseTTL/4` while the CLI runs (`LeaseTTL` defaults to 2 minutes).
3. The CLI runs with the lent files and API-key variables.
4. If the CLI rewrote a login file, `Pool` stores it with `SaveCredentials`, checked against the
   revision the run started with. Then `Release` records the outcome.

**One lease per login file.** A refresh-token file must never be used by two processes: a refresh
redeems the old token. `Put` therefore makes `MaxConcurrent` 1 for an account that holds files and
refuses a larger value. API-key accounts keep the value given; 0 means unlimited.

**A crash.** A crashed worker never releases its lease. For an API key the lease simply stops
counting when it expires. For login files it does not: the CLI may still be running, or may have
redeemed the stored token without the new one being saved. The account then becomes `Uncertain`
(state `uncertain`) and is not lent again until it is [recovered](#recovery-after-a-crash) or someone
signs in again (`aicli-auth login --replace`).
`check`, `enable` and `set` do not clear it, and storing the same files again is refused. Only the
worker that holds the lease can still end it, by releasing it late, for example after the machine
was suspended. Every new sign-in gets a new `Generation`; a run on the old login cannot change the
new one.

## Outcomes

| What the run showed | What the account gets |
|---|---|
| Success | nothing |
| Quota / rate limit | a cooldown until the reset time the CLI reported, else `DefaultCooldown` (5 minutes). It is recorded for the model the run named, otherwise for the whole account. When the CLI says that several models share the limit, as agy does, the whole group rests (`Account.GroupCooldowns`) and the login's other models go on. `Account.RestsUntil` answers for one model: the latest end of the rest of the login, of the model and of its group. A later, shorter limit shortens none of them |
| A login the CLI said is dead, in a way specific to that vendor (`AuthInvalidConfirmed`) | `AuthInvalid`: the account is skipped until it is replaced (`aicli-auth login --replace`, `import-dir --replace`, `add-key --replace`). A generic `401`, or a model-access error, never does this |
| The refreshed login could not be stored | `Uncertain` (login files only), and the result is returned with an error wrapping `account.ErrCredentialWriteBack`: the stored token may already have been redeemed |
| The lease could not be released | the run's result and the store's error; login files become `Uncertain` when the lease expires |
| The lease was lost, or the runtime could not confirm that the CLI stopped or could not read its login files back (`sandbox.ErrNotStopped`) | `Uncertain` (login files only) |

A cancelled or timed-out run still returns the login files the CLI rewrote, and `Pool` stores them.

When the CLI reports its limits during a turn (Claude Code's `rate_limit_event`), `Pool` also records them in
`Account.Quota`. A report may name only some windows; the others keep their last state, so read each window's own
`ObservedAt` and `ResetsAt`. A new login clears it, and nothing is routed on it yet.

A failure is attributed to a login only if the run used the revision that is still current: a
release against an old revision frees the lease and records cooldowns, and skips the quarantine, so
a failure seen with an old login cannot disable one that has since been refreshed. The revision changes only when the
credentials or their trust change, not on leases, renewals or cooldowns, so concurrent runs of an
API-key account all release against the revision they acquired.

The runtime keeps the login files a CLI changed, and those of a CLI that may still be running, until they
are accounted for: `Pool` and `UseLease` call `Runner.Discard` after the store has the files and the lease
is released. If the worker dies in between, or the store fails, recovery finds them. This includes files in
a session directory. A `Runner` of your own that sets `LeaseID` must do the same.

## Recovery after a crash

`account.Recoverer`, run by `janitor` (`Config.Logins`, every 5 minutes) in the host application, works
on accounts that are `Uncertain`. It waits a minute first, so a worker that was only suspended can
report back. Then, for one account at a time and with the exclusive right to do so:

1. It stops every container started for the crashed run and confirms that they are gone.
2. It reads the login files that run last used, stores them if they changed, and deletes that copy.
3. It runs the profile's login check. If the check passes, the account is usable again. If the CLI
   confirms that the login is dead, the account is quarantined.

The store refuses to end the state if a step was skipped, and there is no administrator override.

| Situation | Result |
|---|---|
| The profile's check is not proven to detect a spent token (`Profile.AuthCheckDetectsSpentLogin`). **This is every built-in profile today** | Steps 1 and 2 are done, then the account waits for a new sign-in |
| The run was on another machine or Docker daemon | Left to a `Recoverer` there |
| The files are gone, for example `/tmp` was cleared by a reboot | A new sign-in is needed |
| The container cannot be stopped, or the check could not run | Tried again at the next pass |
| Another recovery is running, or one died | One at a time; a dead one is taken over after 10 minutes |
| The run used `sandbox/host` | Not recoverable: a new sign-in is needed |

`aicli-run` and `aicli-auth` record what a recovery needs but do not run one. Give the host application
the same `TMPDIR` as the workers, because that is where the login copies are.

## Failover

- **`Pool.OneShot`** (stateless, no-tools profiles): on quota or a confirmed dead login it records the
  outcome and tries the next healthy account of the same target, then the next `Target`, all inside
  one deadline (`Timeout`, default 180 s). It does not retry a timeout, a cancel, a lost lease, an
  unconfirmed auth error or any other failure, and it tries at most 16 accounts. Running out of
  accounts is a result, not an error: `quota` (with the earliest `RetryAfter`) beats `auth`, and no
  matching account at all, or only uncertain ones, is `auth`.
- **`Pool.Run`** (agentic or resumed): leases once. It never replays a started turn on another
  account or model, because what the CLI did on the first one is not undone. `accountID` pins one
  account (a session's owner, or an explicit choice).
- **Waiting belongs to `Pool`.** `Acquire` never blocks. `Pool` tries every target in order and takes
  the first lease it gets, so an idle account of a later target runs while an earlier one is busy.
  When every target is busy it waits (100 ms, doubling to 2 s, with jitter) until a lease frees or
  `ctx` ends (`timeout` for `OneShot`, the context error for `Run`). When nothing is busy it fails at once.
- **A lost lease** (`Renew` says the lease is gone, or keeps failing for a whole `LeaseTTL`) cancels the
  run and returns `ErrLeaseLost`, with no failover. Login files become `Uncertain`; a token the CLI
  had refreshed is still offered to the store, which takes it only if the lease can still be used.

## Who may use an account

aicli keeps no users. The host authenticates a request and describes the caller as an
`account.Subject{UserID, Groups, IsAdmin}`; aicli only compares those strings with the account's
access fields:

| Field | Meaning |
|---|---|
| `Owner` | user ID of the owner; required for `ScopePrivate` |
| `Scope` | `private` (the owner only), `group` (members of any of `Groups`), `global` (everyone). Empty is `global`, so accounts stored before these fields existed stay shared |
| `Groups` | the groups of a `group` account (at most 32, each like an account ID) |
| `Label` | display name (at most 64 printable characters) |

- `Subject.CanUse(a)`: may lease it. `IsAdmin` does **not** widen this: an administrator manages
  every account but does not spend another user's private quota.
- `Subject.CanManage(a)`: may change, re-login, check or remove it: the owner, or an administrator.
  It does not include using the account, so the account list reports `canUse` beside `canManage`.
- `Policy{AllowUserPublish}`: when false (the default) only an administrator moves an account to
  `group` or `global`; when true a user may publish their own account, to groups they belong to.
  `Policy.CheckChange` enforces it, and a user's account always stays owned by that user.

A run that passes a subject (`AcquireRequest.Subject`, `RunOptions.Subject`,
`OneShotRequest.Subject`) only sees accounts it may use; an account pinned by ID that it may not use
is `ErrNotFound`, so the API does not reveal that it exists. Without a subject every account is
eligible, as before. With a subject, `Pool.Routing` orders the candidates:

- `RoutingTiered` (the default): the subject's own private accounts, then group, then global;
  `Priority` and least-recently-used order each tier.
- `RoutingFlat`: `Priority` alone.

`RunOptions.Prefer` (or `AcquireRequest.Prefer`) puts one account first when it is eligible, and
otherwise falls through to the normal order. Conversations use it to stay on one account (below).

`account.Check(ctx, store, runner, CheckRequest{...})` is the auth check `aicli-auth check` and the
HTTP API both use.

## Managing accounts over HTTP: `transport/accountapi`

`accountapi.New(Config)` serves a JSON API to manage a store from a browser. The host supplies
`Authenticate func(*http.Request) (account.Subject, error)`, the `Policy`, the `Profiles` offered for
new accounts and the per-profile `Models` (the same map as `conversation.Config.Models`).

| Route | Does |
|---|---|
| `GET /providers` | providers with their display name, profiles, login methods, models and efforts; with `PTYLogin` also the hosts of the sign-in page (`signInHosts`), the only ones a page may link to from the terminal's output |
| `GET /accounts` | accounts the caller may use or manage, the subject and the policy |
| `POST /accounts` | create from imported files or an API key (`id` optional: `<vendor>-<8 hex>`) |
| `PATCH /accounts/{id}` | label, priority, models, enabled, scope, groups, owner (admin) |
| `PUT /accounts/{id}/credentials` | replace the login (files or key) |
| `POST /accounts/reorder` | set priorities 10, 20, … in the given order |
| `POST /accounts/{id}/check` | run the auth check (needs `Checker` and `CheckBase`) |
| `POST /accounts/{id}/clear-cooldown` | drop cooldowns |
| `DELETE /accounts/{id}` | remove (refused while leased) |
| `POST /login/ticket` | a ticket for a login terminal (needs `PTYLogin`) |

- An account the caller may neither use nor manage is `404`; one they may use but not manage is `403`
  for every change. A user only sees full details (models, cooldowns, errors) of accounts they manage.
- Credentials are write-only: no response carries a login file or a key. Imported files are limited
  to the profile's `CredentialFiles`; an API key must be printable ASCII, at most 4096 bytes.
- The handler checks `Origin` like `transport/httpapi` (`AllowedOrigins`, `AllowNoOrigin`) and caps
  request bodies (`MaxBodyBytes`, 1 MiB). Its answers and log records have
  [request IDs](conversation.md#request-ids) in the same way.
- A browser login is two pieces: `POST /login/ticket` here, and a `capture/wsgorilla.Handler` the
  host mounts with `Options: api.LoginSession`, `OnComplete: api.CompleteLogin`, `Banner: api.LoginBanner`
  and the scope `accountapi.TicketScope`. `examples/go-server` mounts both under `/api/pool/`.
- The server runs the login command, with the environment of the ticket's profile, and the terminal closes when
  the login is saved. The page sends only what the user types: a one-time code, say. If the command ends without
  a login, the terminal prints `accountapi.LoginFailed` and starts it again at the next line. Without `Options`
  the terminal is a shell in which the user runs the command.
- Give the terminal handler a `Logger` too. A login that fails gives one record, `login: failed`, with the
  `request_id`, the cause and the `stage`: `ticket` (its store), `seed`, `collect` (the shell), `validate` (no
  login in it, or no longer allowed), `store` or `acknowledge` (saved, but the client could not be told). A
  failure to validate or store also names the `account_id`. The browser gets a fixed sentence and the
  `requestId`, never the cause. A closed tab is `login: abandoned`.

The React component `AccountManager` in `@aicli/ui/react` is a ready UI for this API (tabs for my,
group and global accounts, plus other users' for an administrator; reorder, check, re-login, clear
cooldown, access and models). Create its client with `createAccountsClient` from `@aicli/ui/client`.
Use `hide={["login", "check", "catalog"]}` to omit credential entry, login checks or the inline
model catalog when those features are unavailable or shown separately. This only changes the UI;
the server still enforces access.

## Records of a login's state

`Pool.Logger`, which `aicli.Config.Logger` sets, gets one record `account: state` per change, with
`account_id`, `provider`, `lease_id` and the IDs of the call. `CheckRequest.Logger` does the same for a check.
Without a logger nothing is written.

| `state` | Level | Says |
|---|---|---|
| `cooldown` | warn | `scope` (`model` with the `model`, `group` with the `model` and the `group`, or `login`) and `until` |
| `quarantined` | warn | `reason`: `auth_invalid` |
| `uncertain` | warn | `reason`: `lease_lost`, or `not_stopped` (the CLI may still run) |
| `uncertain` | error | `reason`: `refresh_not_stored`, with the store's `err`: the login was refreshed and the new one is lost |
| `unknown` | error | `reason`: `not_released`, with the store's `err`: the outcome of the run was not recorded |
| `refreshed` | info | the CLI renewed the login and it was stored |

`account: waited` (info) says how long a call of `Pool.OneShot` or `Pool.Run` waited for a login that was
busy (`lease_wait_ms`), and whether it got one (`leased`).

## Writing a `Store`

Implement `account.Store`, then run the scenarios every store must pass:

```go
func TestStore(t *testing.T) {
    storetest.Run(t, func(t *testing.T, now func() time.Time) account.Store { return mystore.New(now) })
}
```

`storetest` drives time through the `now` function it passes, so lease expiry and cooldowns are
tested without sleeping. The behavior to keep: each method atomic per account; `Acquire` decides
eligibility, stamps `LastSelectedAt` and stores the lease, with the login's `Generation`, in one step
before the credentials are returned; an expired lease on login files is kept and makes the account
`Uncertain`; a `Release` of a lease that ended returns `ErrLeaseLost` and changes nothing; `List` shows a record it cannot parse as
`Corrupt` and `Acquire` skips it; returned credentials are copies.

A store must also persist `Owner`, `Scope`, `Groups`, `Label`, and the `Quota` and `GroupCooldowns` that `Release` records
(`Outcome.QuotaGroup`). `Acquire` checks the group in `AcquireRequest.QuotaGroup` beside the model. It must honor `AcquireRequest`'s
`Subject` (skip what `Subject.CanUse` refuses; a pinned account it refuses is `ErrNotFound`),
`Routing` (`Subject.Tier` before `Priority` when tiered) and `Prefer` (first when eligible).
`storetest` covers all three.

`Among` limits a lease to the logins it lists, an account together with its `Generation`. `Inspect` takes a
lease only to ask the CLI about the login, so a cooldown does not stand in the way and none is cleared.

For recovery a store persists `AcquireRequest.Holder` with the lease and implements `ClaimRecovery`
and `SaveRecovered`; `account/store.go` has the rules and `storetest` checks them.

## `account/filestore`

A directory (mode `0700`; a symbolic link or a directory open to other users is refused). Each
account is `<id>.account` (mode `0600`) holding its metadata, credentials and leases, replaced
atomically (temporary file, `fsync`, one rename). Changing a record holds `flock` on `<id>.lock` for
that change only: never across a run and never one lock for the whole store, so several processes
share a directory. A leftover `<id>.account.tmp` from a crash is removed on the next access; a record
that cannot be parsed, or that names another ID, is listed as `corrupt` and never leased.

The marker file `.aicli-format` names the directory's format. `New` creates it in an empty directory
and otherwise requires it: a directory with other content, another format version, or records of an
older aicli beside the marker gives `ErrUnsupportedFormat` and is not touched.

**Encryption is opt-in.** Without a passphrase the files are protected by operating-system permissions only (below). With `AICLI_ACCOUNT_PASSPHRASE_FILE` set, every record is encrypted (see [Encryption at rest](#encryption-at-rest)). Without it: Another process of
the same user, a backup, a disk snapshot or an administrator reads them exactly as they read
`~/.codex`. If that matters, use a `Store` backed by something that encrypts. An account ID is a file
name: `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`.

**Where a login sits at rest, by vendor** (what the vendors document; the file cases were also seen
on Linux with agy 1.6.1, claude 2.1.353 and codex 0.179.0 — mode `0600`, readable text):

| Login | Protection at rest |
| --- | --- |
| Codex CLI | The OS keyring if the CLI is set to use it; in file mode `auth.json` is plaintext. aicli reads the file. |
| Claude Code | macOS: Keychain (encrypted). Linux, and macOS fallback: `.credentials.json`, mode `0600`. Windows: the user directory's access rights. aicli reads the file, so on macOS a keychain-only login has no file to import. |
| Antigravity CLI | A login held in the OS store (for example Linux Secret Service) is protected by it. Where the keyring is unreachable (a container, a confined snap) agy falls back to the file `antigravity-oauth-token` (`antigravity-oauth-token-unified` for a login since agy 1.6.1), which aicli imports. |
| aicli account store | The same as a login file: permissions only. Importing a login moves it out of a keyring and into this store, which lowers its protection. |

Every copy of a login is another place to protect. Keep the store on an encrypted disk, keep
`--auth-dir`, `-credentials` and capture directories under `0700` and delete them after use, and do
not back the store up to an unencrypted location. 
## Encryption at rest

Set `AICLI_ACCOUNT_PASSPHRASE_FILE` to a file holding the passphrase (a regular file, not a symbolic link, mode `0600`, at most 1 KiB; one trailing newline is ignored) for `aicli-auth`, `aicli-run --account-store` and `examples/go-server -account-store`. Then every record is written as `AICLIENC1` + nonce + AES-256-GCM ciphertext. The key comes from the passphrase with PBKDF2-HMAC-SHA256 (600 000 iterations) and a random salt kept in `<store>/.aicli-store`; the account ID is authenticated, so a record copied to another name does not open.

- **Existing store:** plaintext records stay readable and are encrypted when they next change. `aicli-auth encrypt` encrypts all of them now (exit 2 if the variable is not set).
- **Wrong or missing passphrase:** the command fails (`passphrase required` / `does not open this record`) and no record is changed, marked corrupt or quarantined.
- **Not protected:** the passphrase file, process memory, `--auth-dir` and `-credentials` directories, the vendor's own login files, and run output. A lost passphrase cannot be recovered: log in again.
- Spec: [docs/openspecs/account-encryption/spec.md](openspecs/account-encryption/spec.md).

## `aicli-auth`

```bash
aicli-auth login      --profile openai_codex --id work           # codex login in a private temporary HOME
aicli-auth add-key    --profile openai_codex --id ci < keyfile   # an API key, read from stdin only
aicli-auth import-dir --profile openai_codex --id old --dir /abs/dir
aicli-auth list                                                  # with SCOPE, OWNER and LABEL columns
aicli-auth set        --id work --scope group --groups team --label "Team key" --priority 5
aicli-auth check      --id work                                  # run the profile's auth check
aicli-auth disable|enable|clear-cooldown --id work
aicli-auth remove     --id work [--force]
aicli-auth encrypt                                         # encrypt every record (needs the passphrase file)
```

- `--models DIR` (or `AICLI_MODEL_CACHE`) names the model lists that go with the store, so that they learn
  of a sign-in or removal. See [models.md](models.md).
- The store is `--store DIR`, else `AICLI_ACCOUNT_STORE`, else `$HOME/.aicli/v2/accounts`. An older store
  (`$HOME/.aicli/accounts`, records named `<id>.json`) is not read or converted: sign in again. Any
  directory that is not empty and has no `.aicli-format` marker is refused and left unchanged.
- `login` creates an empty `0700` temporary HOME, runs the profile's `LoginCommand` there attached to
  your terminal with a minimal environment (none of your API keys), reads the profile's login files
  from it, stores them and removes the HOME on every way out. Your own `$HOME` is neither read nor
  written. It needs a profile with a `LoginCommand` and known `CredentialFiles` (today: Codex and Claude; the interactive Claude flow is not recorded live, and agy needs `import-dir`);
  others exit 2 before anything is created.
- `add-key` takes the key from standard input only, never from an argument or the terminal.
- `login`, `add-key` and `import-dir` take `--owner`, `--scope private|group|global`, `--groups a,b`
  and `--label`; `--replace` keeps the stored values of those not given. `set` changes them (and
  `--priority`) without touching the login. `--scope private` needs `--owner`; `--scope group` needs
  `--groups`. The CLI is an operator tool: it applies no `Policy`.
- `check` leases the account (a check can refresh an OAuth token, so it must not run beside a real
  run; it waits up to 30 s for a busy account), runs the profile's auth check in a container, keeps a
  refreshed login, and prints `ok` (exit 0), `auth_invalid`, `uncertain`, `error`, `busy`, `disabled` (exit 1).
  Only a vendor-confirmed logout quarantines the account, and `check` never clears a quarantine.
- `remove` refuses an account with a live lease unless `--force`.
- Exit status: 0 success, 1 the command ran and failed, 2 a usage error or unknown account.
- `list` prints state, never credentials.

`aicli-run --account-store DIR [--account ID]` takes its login from a store: the pool picks an
account, or `--account` pins one. A session directory remembers its account in `.aicli-account`, so
`--resume` keeps using it; a different `--account`, or no store at all, is a usage error, and a
session whose account is disabled or gone fails instead of moving to another login.
