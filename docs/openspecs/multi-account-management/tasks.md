# Tasks: Multi-account management, model and effort choices

Gate after each phase: `make lint test` (Go) and, for phases touching `web/`, `make verify`.

## Phase 0: capabilities (S1)
- [x] T0.1 `cli.Capabilities`, `Adapter.Capabilities`, `Adapter.WithEffort`, `Base` defaults, `Registry.Capabilities`.
- [x] T0.2 claude: `WithModel`, `WithEffort`, capabilities; tests.
- [x] T0.3 agy: `WithModel`, `WithEffort` before `-p`; capabilities; tests.
- [x] T0.4 codex: `WithEffort`, capabilities; tests.
- [x] T0.5 `run.Request.Effort`, `OneShotRequest.Effort`, validation and application; tests.

## Phase 1: account core (S2, S3)
- [x] T1.1 `Account` fields, `Scope`, validation; tests.
- [x] T1.2 `Subject`, `Policy`, `Routing`; table tests.
- [x] T1.3 `AcquireRequest` fields; `ledger` visibility, tiered ranking, preference.
- [x] T1.4 `filestore` and `accountmock` visibility for pinned IDs.
- [x] T1.5 `storetest` scenarios (S3 examples, metadata round trip, old record = global).

## Phase 2: pool and conversation (S4, S5, S6)
- [x] T2.1 `Pool.RunWith`, `RunOptions`, `Pool.Routing`, `OneShotRequest.Subject/Effort`; tests.
- [x] T2.2 `account.Check`; `aicli-auth check` uses it; existing tests unchanged.
- [x] T2.3 conversation: model/effort fields, `CreateWith`, `SendWith`, allowlist, `Options()`; memstore/storetest.
- [x] T2.4 conversation: `Accounts` execution path, sticky preference, failure mapping, `no_account`.
- [x] T2.5 conversation: `RetryBeforeOutput`; tests (retry, no retry after output, cap).
- [x] T2.6 httpapi: model/effort in create/send/DTO, `GET /profiles`, `option_not_allowed`; security tests.
- [x] T2.7 `transport/internal/httpx` (origin check, JSON decode) shared by httpapi and accountapi.

## Phase 3: account API (S7, S9)
- [x] T3.1 `transport/accountapi`: config, routing, auth, views, providers.
- [x] T3.2 create, patch, credentials, reorder, delete, clear-cooldown, check.
- [x] T3.3 login ticket and `CompleteLogin`.
- [x] T3.4 tests: rights matrix (owner, other user, group member, admin), policy, write-only credentials.
- [x] T3.5 aicli-auth: `--owner/--scope/--groups/--label`, `set`, list columns; tests.

## Phase 4: UI and example (S8)
- [x] T4.1 web client: accounts client, profiles, model/effort in create/send; tests.
- [x] T4.2 `ConversationList` model/effort selectors; tests.
- [x] T4.3 `AccountManager`; tests incl. axe.
- [x] T4.4 go-server: pool-backed resolver, accountapi mount, PTY login to store, demo store + identities; tests.
- [x] T4.5 examples/web: role switcher, Accounts view, login modal endpoints.
- [x] T4.6 rebuild `web/dist`.

## Phase 5: docs
- [x] T5.1 docs/accounts.md (scopes, subject, policy, routing, API), docs/conversation.md (model/effort, accounts), docs/cli/README.md (capabilities), docs/migration note for host stores.
- [x] T5.2 llms.txt / README pointers if they list packages.
- [x] *(2026-12-25, at the owner's request)* T6.4 Owner action: widen the CLAUDE.md rule about what a client may send (see proposal Non-goals).
