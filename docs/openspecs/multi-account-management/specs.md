# Specs: Multi-account management, model and effort choices

Requirement IDs are stable; tests name them in a comment. "MUST" lines are checked by a test.

## S1 Capabilities: model and effort (cli, run)

- S1.1 `cli.Adapter` has `Capabilities() cli.Capabilities` (`Model bool`, `Efforts []string`) and
  `WithEffort(args, effort)`. `cli.Base` returns no capabilities and `ErrUnsupported`.
- S1.2 claude and agy implement `WithModel` (`--model <m>`); codex keeps `exec -m <m>`.
  For agy every inserted flag MUST sit before `-p` (it consumes the next token as the prompt).
- S1.3 Effort: claude `--effort <e>`, agy `--effort <e>` (before `-p`), codex
  `exec -c model_reasoning_effort="<e>"`. Levels: agy `low, medium, high, xhigh, max`; claude and
  codex `low, medium, high`.
- S1.4 `run.Request.Effort` and `run.OneShotRequest.Effort`. A run with an effort MUST fail with
  `ErrInvalidRequest` when the profile's adapter has no effort or the level is not declared.
  The effort is applied after the model and before streaming/resume arguments.
- S1.5 `cli.Registry.Capabilities(ref)` returns the profile's capabilities (false for an unknown ref).

Scenarios:
- claude_code + model `sonnet` + effort `high` → args contain `--model sonnet --effort high`.
- antigravity + model `m` → `--model m` appears before `-p`; the token after `-p` is unchanged.
- openai_codex + effort `xhigh` → `ErrInvalidRequest` (not declared).

## S2 Account metadata and rights (account)

- S2.1 `Account` gains `Owner string`, `Scope` (`private|group|global`, empty = global),
  `Groups []string`, `Label string`. Old records load with these empty and behave as global.
- S2.2 `ValidateForPut` MUST refuse (`ErrInvalidAccount`): an unknown scope; `private` without
  owner; `group` without groups; groups on a non-group scope; a group name not matching the ID
  pattern; a label over 64 characters or with control characters; an owner over 256 bytes or with
  control characters.
- S2.3 `Subject{UserID, Groups, IsAdmin}`. `CanUse`: global always; group when the subject is in one
  of the groups; private when `Owner == UserID` (non-empty). `IsAdmin` does not widen use (D6).
  `CanManage`: admin, or `Owner == UserID` (non-empty).
- S2.4 `Policy{AllowUserPublish}`. `Policy.CheckChange(subject, current *Account, next Account)`:
  - admin: any scope, any owner;
  - user: MUST own `next` (owner = own UserID) and may not change the owner;
  - user: `group`/`global` only with `AllowUserPublish`; `group` only with groups the user is in.
  Violations return `ErrForbidden`.

## S3 Acquire with a subject, routing, preference (account, ledger, stores)

- S3.1 `AcquireRequest` gains `Subject *Subject`, `Routing` (`RoutingTiered` zero value,
  `RoutingFlat`) and `Prefer string`.
- S3.2 With `Subject == nil` eligibility and ranking are unchanged (backward compatible).
- S3.3 With a subject, an account the subject cannot use is invisible: not leased, not counted for
  `Busy`/`quota`, and pinning it (`AccountID`) returns `ErrNotFound`.
- S3.4 Ranking: `Prefer` first if eligible; then tier (own private 0, group 1, global 2) unless
  `RoutingFlat`; then `Priority`, `LastSelectedAt`, ID.
- S3.5 `storetest` covers S3.2–S3.4 and S2 round-trip; `filestore` and `accountmock` pass it.

Scenarios:
- A has private `a1` (priority 5) and global `g1` (priority 1): A gets `a1`; B gets `g1`; B pinning `a1` → not found.
- `a1` cooling down, `g1` busy → A's `NoAccountError` is Busy (a1 is still visible to A).
- `Prefer: g1` with `a1` healthy → `g1`.

## S4 Pool (account)

- S4.1 `Pool.RunWith(ctx, req, RunOptions{AccountID, Prefer, Subject})`; `Pool.Run` calls it.
  `Pool.Routing` is passed to every acquire. `OneShotRequest.Subject` and `.Effort` are honoured.
- S4.2 `account.Check(ctx, store, checker, CheckRequest)` leases the account (waits up to
  `BusyWait` while busy), runs the auth check, keeps a refreshed login, releases with the outcome
  and returns `ok | auth_invalid | error | busy | disabled`. `aicli-auth check` uses it with
  unchanged output and exit codes.

## S5 Conversation with accounts, model and effort (conversation)

- S5.1 `Conversation` gains `Model`, `Effort`; `Turn` gains `Model`, `Effort`, `AccountID`.
- S5.2 `CreateWith(ctx, p, CreateInput{Profile, Title, Model, Effort})`, `SendWith(ctx, p, id,
  SendInput{Message, ClientMessageID, Model, Effort})`. `Create` and `Send` keep their signatures.
  A turn uses its own model/effort when set, else the conversation's.
- S5.3 `Config.Models map[profile][]string` is the model allowlist; an empty model always means the
  CLI default. Effort is allowed when the profile's adapter declares the level. Anything else MUST
  return `ErrOptionNotAllowed` and start nothing.
- S5.4 `Config.Accounts *Accounts{Pool, Subject, RetryBeforeOutput}`. When set:
  - `Resolver.Resolve` MUST NOT return credentials (the turn fails `run_failed`, logged);
    `Resolver.SaveCredentials` is not called; the pool keeps refreshed logins;
  - the turn runs through `Pool.RunWith` with the subject, the turn's model and
    `Prefer = previous turn's account` (sticky, D2);
  - no account: `quota` → `quota_exceeded` with `retry_after_seconds`; otherwise `no_account`;
  - `ErrCredentialWriteBack` → the turn result is classified normally and `credentials_not_saved` is set;
  - the terminal event carries `meta.account_id`.
- S5.5 `RetryBeforeOutput`: on `QuotaExceeded` or `AuthInvalidConfirmed` with no `assistant.text`
  and no `tool.use` emitted, the turn reruns on another account (at most 3 extra attempts), dropping
  the preference. Any emitted output disables the retry.
- S5.6 `Service.Options()` returns, per allowlisted profile, its models and effort levels.

## S6 Conversation HTTP API (transport/httpapi)

- S6.1 `POST /conversations` accepts `model`, `effort`; `POST .../messages` accepts `model`,
  `effort`; conversation JSON includes `model`, `effort`. Unknown values → 400 `option_not_allowed`.
- S6.2 `GET /profiles` → `{items: [{profile, models, efforts}]}` for the allowlist.
- S6.3 `no_account` is a documented failure code.

## S7 Account HTTP API (transport/accountapi)

All routes: origin policy, then `Authenticate(r) (account.Subject, error)` (401 on error or empty
UserID), JSON bodies capped, error envelope `{error:{code,message}}` like httpapi. Credentials are
write-only: no response contains a file content or key.

- S7.1 `GET /providers` → per provider: profiles, label, `methods {pty, import, apiKey}`
  (pty: `Config.PTYLogin` and the profile has credential files; import: has credential files;
  apiKey: has credential env), credential file paths, models (from `Config.Models`), efforts, and
  with pty `signInHosts` (from the profile; empty without pty).
- S7.2 `GET /accounts` → `{items, subject:{userId,isAdmin,groups}, policy:{allowUserPublish}}`.
  Items: every account the subject manages (full view) plus those it can use (summary: no owner,
  no models, no revision). Corrupt records only for admins. `state` is one of
  `ok, busy, cooldown, auth_invalid, disabled, corrupt`.
- S7.3 `POST /accounts` `{id?, profile, label?, scope?, groups?, priority?, models?, apiKey? | files?}`
  creates an account owned by the subject. Exactly one of `apiKey`/`files`. `files` keys MUST be the
  profile's `CredentialFiles`. `apiKey` goes to the profile's first `CredentialEnv`. Default scope
  `private`. An empty id is generated `<vendor>-<8 hex>`. Policy applies. 201 with the view.
- S7.4 `PATCH /accounts/{id}` `{label?, priority?, models?, disabled?, scope?, groups?}`; manage
  right required (else 404); policy on scope/groups; retries revision conflicts 3 times.
- S7.5 `PUT /accounts/{id}/credentials` `{apiKey | files}` replaces the login (clears auth_invalid).
- S7.6 `POST /accounts/reorder` `{ids:[...]}`: every ID manageable and of one provider, else 400/404
  and nothing changes; priorities become 10, 20, 30... in order.
- S7.7 `DELETE /accounts/{id}[?force=1]`: 409 `lease_active` without force while leased.
- S7.8 `POST /accounts/{id}/check` → `{status}`; 501 when no `Checker` is configured.
- S7.9 `POST /accounts/{id}/clear-cooldown`.
- S7.10 `POST /login/ticket` `{profile, accountId?, id?, label?, scope?, groups?}` → `{ticket}`;
  501 without `PTYLogin`. `CompleteLogin(ticket, capture.Result)` (for `wsgorilla.Handler.OnComplete`)
  keeps only the profile's credential files, re-checks the subject's right, and creates or replaces
  the account. No credential file captured → error, nothing stored.
- S7.11 A user cannot read, change, check, delete or re-login an account they do not manage: the
  API answers 404 for accounts they cannot see and 403 for ones they can use but not manage.

## S8 UI (@aicli/ui, examples/web)

- S8.1 `createAccountsClient(options)` in `@aicli/ui/client` with typed calls for S7.
- S8.2 `client.profiles.list()`; `conversations.create` and `messages.send` accept `model`, `effort`.
- S8.3 `ConversationList` renders model and effort selectors from `/profiles` for the chosen
  profile; effort is hidden when the list is empty, model when only the default exists.
- S8.4 `<AccountManager client onStartLogin?>`: tabs My accounts / Groups / Global pool; grouped by
  provider; up/down reorder (manageable only); state badges with cooldown countdown; actions Check,
  Re-login, Clear cooldown, Enable/Disable, Delete, Publish/Unpublish (shown only when allowed);
  add dialog with the methods the provider offers; model checkboxes from the provider's models.
  Accessible: labelled controls, `role="tablist"`, no axe violations in tests.
- S8.5 `examples/go-server` uses `account.Pool` for every store-backed turn; `-demo` seeds an
  in-memory store and identities `alice`, `bob`, `admin` (admin by name; alice and bob
  are in the group `team`, fixed in the server, so a client cannot claim a group). `examples/web` adds a role switcher and an Accounts view.

## S9 aicli-auth

- S9.1 `login`, `add-key`, `import-dir` accept `--owner`, `--scope`, `--groups`, `--label`.
- S9.2 New `set --id X [--label] [--scope] [--groups] [--owner] [--priority]`.
- S9.3 `list` shows `SCOPE`, `OWNER`, `LABEL`.
