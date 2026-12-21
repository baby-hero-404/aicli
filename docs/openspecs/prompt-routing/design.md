# Design: Resolve a route once in Go and give the CLI only authorized inputs
Status: pending approval

## Approach

The requester chose a new public API, new storage, a full reorganization by responsibility and only three built-in CLIs. This design proposes the package names, operations, ordering details and storage protocols below. They describe the target, not today's API. [Observable behavior](specs.md) is the acceptance contract.

Today `account.Pool.OneShot` can already try several profile/model pairs. Its list is shared, and `RunWith` handles one lease. Keep the tested account and sandbox machinery. Replace the fixed list with an ordered plan **per call**. Do not edit `Pool.Targets` on a shared instance or nest a second retry loop around it. A *route* is a provider, executable profile (a trusted way to invoke that CLI), model, effort and eligible logins for one operation. A *lease* reserves one login for a bounded time.

## Package boundaries

Arrows show calls. The host supplies dependencies explicitly; the library starts no global services.

```mermaid
flowchart TD
    Web[Web client and React] --> HTTP[HTTP handlers]
    HTTP --> Client[aicli.Client]
    Cmd[Terminal commands] --> Client
    Client --> Conv[conversation.Service]
    Client --> Dispatch[internal dispatch]
    Conv --> Dispatch
    Dispatch --> Select[routing and policy]
    Select --> Catalog[model catalog view]
    Client --> Refresh[discovery]
    Refresh --> Catalog
    Refresh --> Pool[account.Pool]
    Dispatch --> Pool
    Pool --> Store[account.Store]
    Pool --> Runner[run.Runner]
    Runner --> CLI[Built-in CLI capabilities]
    Runner --> Sandbox[sandbox and toolchain]
```

| Responsibility | Proposed home and change from today |
| --- | --- |
| Assembly and public calls | Root `aicli` constructs a client. Keep `model`, `routing`, `account`, `conversation`, `run`, `sandbox` and `toolchain` usable independently. Put coordination in `internal/dispatch`, not in the root as a dependency of other packages. |
| Data and selection | `model` owns identifiers, tier and metadata values. `discovery` owns refresh and `ModelCacheStore`. `routing` owns selection, defaults, policy validation and `PolicyStore`. Pass immutable, credential-free views to selection; no process, store calls or prompt inspection in the ranking function. |
| State and execution | `account` owns access, leases, cooldowns and credential changes; `run` owns one process invocation and redaction. `conversation` owns turn claims, history, binding and transfer, consuming a narrow dispatch interface. Keep `run` independent of `conversation`, and both independent of transports. |
| Vendor behavior | `cli` holds small contracts and neutral values. `cli/{codex,claude,agy}` own profiles, login commands, invocation, decoding, discovery, model mappings, effort, resume, quota/auth signals, install descriptions and fixtures. `cli/builtin` assembles a closed, read-only set. |
| Integration | `capture` delivers login completion; `janitor` runs due work in a host-controlled lifecycle. `cmd/`, `transport/httpapi` and `transport/accountapi` translate inputs. `web/src/client` consumes HTTP; `web/src/react` presents it. Go never imports or builds against the web package. |

Move vendor tables out of `profile`, vendor decoders out of `run/stream` and special cases out of the generic runner. Keep shared profile values, event types and parsers below the consumers so adapters need not import the runner. Keep generic signal matching separate from vendor confirmation. Migrate account checks, policy checks, capture, tool installation, session preparation, transports, examples and architecture tests together. Retire the old lookup paths, public registration hooks, unused `Base` methods and duplicate selectors rather than keep aliases. Reuse the underlying implementations and fixtures where their contracts still apply.

## Built-in capabilities and trust

The mandatory adapter identifies the CLI and builds its basic invocation from trusted profile data. Consumers ask separately for model selection, effort, discovery, streaming, completion decoding, session resume, warm start, schema delivery, auth or quota classification and installation instructions. An absent interface means unsupported, not a dummy success. A tool description does not install anything. There is no external registration, executable path supplied by a caller, global registry or `init()` registration.

Use one built-in lookup for both planning and execution. Adding a CLI means adding its vendor package, registering it in the assembly, supplying verified feature records and running the common contracts. A new model on a supported CLI instead needs an eligible discovery result and matching policy. Neither requires editing the routing algorithm.

Intersect implemented capabilities with **recorded evidence for the actual binary**, applicable login mode, profile, invocation and, where relevant, model and runtime. Separate basic execution, discovery, selection, effort, streaming, resume, cross-login resume, resume with a changed model or effort, schema, warm start, tool-free execution and the byte bound on destination tokens. Pin the selected installation through dispatch; resolve the image binary if no tool is mounted. Reject a mismatch before transferring a prompt. Re-evaluate on upgrade, rollback or profile change. Never inherit evidence just because a version is newer or responds to a health check.

`NoTools` means a verified text invocation cannot use tools, read a workspace or load hooks or tool servers. Require the approved input path, decoder and exact verification record for `Ask`, including summary generation. A profile suffix, CLI response, tier rule or administrator setting cannot grant it. `antigravity_notools` currently has `NoTools: false` in `profile/profile.go`; discovery must not change that. Recorded state when this was written: `claude_code_notools` passed on Claude 2.1.348; `openai_codex_notools` passed on Codex 0.179.0 but not yet on the pinned 0.177.3; `antigravity_notools` failed on agy 1.6.1. Pinned Codex 0.177.3 enables tool surfaces the profile does not disable by name (`browser_use`, `computer_use`, `in_app_browser`, `sleep_tool`, `tool_suggest` and others) and marks `-c`, which loads the private catalog, as deprecated; its record must cover both. Preserve the separate `sandbox/host` gate. Other jobs run isolated with host-controlled permissions. Never mount anything from the host user's home. Only `toolchain.Installer` writes the tools root, using containerized installation with `npm --ignore-scripts` for npm tools; mount installed tools read-only.

## One contract across four interfaces

Proposed Go entry point: `aicli.NewClient(Config) (*Client, error)`. Supply the runtime, stores, ordered providers, host permissions and an authenticated context resolver. A trusted host must explicitly select a subject, including for global-only access. Missing identity resolution is not permission to use all accounts. A basic caller needs no provider settings after construction.

```go
client.Ask(ctx, prompt)
client.Ask(ctx, prompt, aicli.WithTier(model.High))
client.Ask(ctx, prompt, aicli.WithProvider("codex"))
client.Ask(ctx, prompt, aicli.WithModel("atlas"), aicli.WithEffort("high"))
client.Ask(ctx, prompt, aicli.WithRawModel("agy", "vendor-model-id"))
client.Ask(ctx, prompt, aicli.WithRawModel("codex", "vendor-model-id"), aicli.WithRawEffort("ultra"))
```

Model names here are test examples. `WithModel` selects a shared, canonical ID. `WithRawModel` selects an exact CLI spelling in one provider. Options also carry explicit consent for provider or model fallback, separately. An explicit raw pair cannot be translated to another provider without consent to relax both constraints. Only reviewed equivalents may satisfy an unchanged canonical ID. `WithEffort` accepts only the canonical scale (see below). The proposed `WithRawEffort` requires a raw pair and a host allowlist for that level on that model, and fallback never relaxes it. The terminal, HTTP and web offer the same choice as a server-issued raw effort key, only for levels the host allows on that raw model.

`Ask(ctx, prompt, opts...)` and `Run(ctx, task, opts...)` return `(Result, error)`. The trusted host supplies any output schema and text limits; a task adds the prompt, workspace policy, job timeout and optional event callback. `NewConversation(ctx, settings, opts...)` and `OpenConversation(ctx, id)` return an authorized handle or an error. `Send(ctx, prompt, clientMessageID, opts...)` returns the claimed turn, a duplicate indicator and an error, not a second synchronous result. The Go resolver derives identity from `ctx` on every operation, never from a stored handle alone.

| Operation | Go client | Terminal command under `aicli-run` | HTTP path relative to the host mount | Web control |
| --- | --- | --- | --- | --- |
| Stateless text or isolated work | `Ask`, `Run` | `ask`, `run` | `POST /ask`, `POST /runs` | Prompt and authorized task selector |
| Start or continue a conversation | `NewConversation`, `OpenConversation`, handle `Send` | `conversation create`, `conversation send` | `POST /conversations`, `POST /conversations/{id}/messages` | New conversation and per-message choices |
| Request a provider change | Handle `SwitchProvider` | `conversation switch` | `POST /conversations/{id}/switch` | Destination and transfer confirmation |
| Inspect choices or request refresh | `Catalog`, `Refresh` | `models list`, `models refresh` | `GET /models`, `POST /accounts/{id}/discovery` under account management for refresh | Model picker and account refresh status |
| Inspect or change defaults | `Policy`, `UpdatePolicy`, `Preferences`, `UpdatePreferences` | `policy show/set`, `preferences show/set` | `GET/PATCH /routing/policy`, `GET/PATCH /routing/preferences` | Read-only policy, authorized editors and reset controls |

Replace profile-only selection in the command, conversation handler and browser. Retain `aicli-auth` and `aicli-tools` for login and installation. The terminal uses host configuration and the same subject and authorization checks; it cannot bypass them with raw arguments. Host configuration names the subject the terminal acts as, and administrative commands (`policy set`, `models refresh`) work only when that configuration grants them. The terminal accepts a raw model or raw effort by name, but resolves it against the same catalog and policy as a server-issued key; it never forwards it as a CLI flag. HTTP and terminal names above are proposed, not compatibility shims. The browser gets server-filtered choices, their source, unavailable reasons and editable fields. It does not duplicate alias, fallback or priority rules.

For remote requests expose prompt and an optional allowlisted profile plus a `selection` of server-issued choice keys for provider, model, tier and effort, a raw effort key for a raw model, and permitted fallback switches. A raw choice key represents a provider-qualified catalog entry, not a free-form CLI string. A task key selects a host-defined workspace policy. Resolve choices again for the authenticated subject on submission. Construct `run.Request` from trusted server values; **only the prompt and an allowlisted profile name may pass through from the client**. "Pass through" means copied into `run.Request` after validation. A profile sent with a selection is one more constraint: it must belong to the selected provider (otherwise `selection_conflict`), and `POST /ask` accepts only tool-free profiles (otherwise `unsupported_capability`). A choice key is opaque and bound to the subject, the catalog snapshot revision and the policy revision it was issued against; it expires after 15 minutes or when either revision changes (`choice_expired`). Permitted hidden models appear in listings, marked hidden, only for subjects the host allows. Never bind request JSON to execution structs. Schema, flags, model spelling, environment, login, paths, mounts, network, session and tool settings are server-owned. Treat edits to policy as requests to choose among allowed settings, not executable configuration.

Synchronous calls return a result and typed error. Project requested and selected provider/model/tier/effort, safe fallback reasons, dispatch count, elapsed time, optional reported identity and usage when known. Omitted effort is not a measured value. Mark schema delivery separately from content validation. Conversation sends return a turn handle; retain cancellation, ordered events, duplicate detection and export. Persist the actual route per turn. Never expose raw vendor diagnostics, lease details, credential updates or native session IDs. Account management may show authorized account details; ordinary route results must not. Log decisions and error classes, not prompts, answers or summaries.

## Configuration and selection

Keep mandatory permissions separate from preferences. Store only administrator changes and optional subject-scoped changes, not copies of the whole effective policy. Use `routing/memstore`, `routing/filestore` or a host `PolicyStore` with scoped reads and conditional writes by revision. An omitted field inherits; a reset removes the override; explicit false is a value. Reject unknown fields, duplicate choices, invalid orders, stale revisions or unauthorized changes as one operation. Do not silently restore broader defaults on a store error. An in-flight plan uses one preference revision but must still honor a revocation before dispatch.

The requester chose the precedence and conflict behavior in [policy scenarios](specs.md#preferences-and-authority). Resolve each layer as a group, starting with the highest. Reject contradictory explicit requirements in that group. Keep lower preferences only when compatible with higher constraints; do not treat a temporary quota failure as a configuration conflict. Validate defaults against host rules when saved. Return the origin of each effective setting and omissions without exposing another subject's preferences.

Build candidates from the intersection of trusted profiles, feature evidence, allowed catalog entries, account visibility, operation and explicit constraints. Keep **sets of eligible login generations per candidate**. Do not select using one login's model list and then lease any login for that provider. The store applies its account access, priority and capacity rules atomically within that set. Recheck the chosen generation, model, permissions and version before launch. A view is not a reservation.

Proposed ordering within the chosen constraints:

1. For an explicit tier, enumerate that tier first, then permitted lower tiers only on quota exhaustion. Within a tier exhaust the requested effort across providers before an explicitly permitted weaker effort. For Auto with explicit effort, keep effort outermost, then provider, then that provider's tier order. Without requested effort, omit the effort loop. Never infer effort from a tier name.
2. Within an eligible group prefer the configured provider order, then model priority, with stable raw ID as tie-breaker. For Auto, finish the tiers of one provider before moving on. Apply provider/model fallback only after exhausting the exact match and only within authorized alternatives. For a relaxed model with no requested tier, propose its original tier as the first choice, not an unannounced downgrade.
3. Default to fixed priority. Offer round-robin and weighted round-robin as optional provider orderings, applied **only** to interchangeable eligible providers. Use a client-local, concurrency-safe cursor, not process-global state. Do not estimate remaining quota from discovery. A host may change ordering, not create candidates.
4. Consume a single request deadline and attempt allowance across waits and dispatches. The allowance defaults to the existing 16 dispatches per call (`maxFailovers` in `account/pool.go`). Try another usable login before waiting. Share the busy grace period across probes of the preferred provider, not per login or poll. The pool alone owns retries and releases. Use the raw model for account restrictions and cooldowns, not a display label. For tool runs, selection ends at the first launch, even if there are no events.

**Effort scale.** The canonical scale is low < medium < high < xhigh < max. Each adapter maps a vendor level onto it only where the Phase 0 effort record for that CLI version shows the level is accepted and changes reasoning depth, not delegation or time budget. Other levels stay vendor-only: agy `none`, and Codex `ultra` and `persistent`, which change delegation and time budget rather than reasoning depth. Fallback moves only downward on the canonical scale.

**Tie-breaks and defaults (proposed).**

- **Layers before specificity.** Resolve each setting by layer first (request, conversation, personal, administrator, host, library). Only within one layer does a model default beat a tier default.
- **Relaxation order.** When several fallbacks are permitted, relax provider, then model, then effort, then tier. This keeps quality longest, as the requester chose: keep the tier before the effort, and the effort before the provider.
- **Rotation.** Round-robin and weighted orderings apply only to providers that offer the same tier and requested effort. The cursor advances once per call. A busy pick gets the normal grace period before rotation moves on.
- **Existing defaults.** Cooldown without a reported reset time is 5 minutes (`account.DefaultCooldown`) on that login and model. `Run` and conversation turns keep `run.DefaultTimeout` (5 hours) and `sandbox.DefaultIdleTimeout` (15 minutes). A snapshot is stale once its refresh interval passes without a newer live success.

## Discovery and credential ownership

Keep two views instead of a global list of available models:

- **Shared facts:** versioned built-in alias, tier, model priority and capability rules with host overrides. Store each raw ID exactly as its adapter defines it: the CLI's own model ID, except for Claude, whose listed values are moving aliases, so its raw ID is the `resolvedModel` (see Claude identity below). Match only reviewed identities. No fuzzy matching, name-based effort inference or unverified capability elevation.
- **Per-login observations:** key by CLI, exact version, credential domain, account ID and a unique login generation. Record collection time, last complete live success, source (`live`, `cached`, `bundled`, `unknown`, or `static` for a host list), completeness, last error class and snapshot revision. Record model ID, display name, supported and default effort, context window, input types, visibility and availability where known. Track each fact as observed, verified supplement or unknown. Separate catalog membership from quota, account health and permission. Discovery requests hidden entries and marks them hidden; a hidden model never enters Auto or a canonical ID and is eligible only through a raw pair the host allows.

**When a list counts as live.** The source label comes from evidence, not from a successful exit. Each adapter declares, per recorded CLI version, which signal proves that a list reflects the signed-in account; without one the result is `unknown`. Offline checks of the pinned versions on 2026-12-21 (no network, no login) found:

| CLI and version | Probe entry point | Offline result | Live signal still to establish |
| --- | --- | --- | --- |
| agy 1.6.1 | `agy models` | Plain text only, no structured flag. Signed out it exits 1 with a sign-in message on stderr. | Output format, and whether output differs between accounts. |
| Codex 0.177.3 | app-server `model/list` (`cursor`, `includeHidden`, `limit`, `modelProvider`) | Returns effort, hidden and default fields but no origin field. A bundled list of 15 models ships in the binary. | A signal separating a live list from the bundled or cached one. |
| Claude 2.1.348 | `initialize` control request | Returns five aliases with `resolvedModel` and effort levels while signed out and offline. | Any difference that depends on the signed-in account. |

**Claude identity.** Store `resolvedModel` as the raw ID and the alias as a label. Dispatch with the concrete ID when the evidence record for that version shows the CLI accepts it. Otherwise dispatch with the alias, but only after confirming, just before launch, that the latest snapshot still maps the alias to the bound concrete ID; if not, stop with `model_unavailable`. That snapshot can be up to 72 hours old, so after launch compare the model Claude reports in `system/init` with the bound ID. On a mismatch keep the answer, never replay, report the model that actually ran, mark the alias as moved and queue discovery. A new target for the same alias is a new model plus an omission of the old one.

`discovery.ModelCacheStore` offers scoped reads, conditional whole-snapshot replacement and invalidation. Supply `discovery/memstore`, `discovery/filestore` and a contract for host implementations. Never store login contents or raw process output. A new sign-in, replacement or recreation allocates a new generation; an in-place OAuth token refresh changes credential revision, **not** login generation. Filter old records immediately even if physical cleanup lags. Reject late probes by generation and snapshot revision. Keep weak observations separate from the last trustworthy list; lower confidence cannot refill its lifetime. Use a separate, deliberately enabled, verified host list when static fallback is allowed.

After a successful login enqueue refresh. The host starts and stops a due-work loop with `janitor`; a one-shot command can run a due pass explicitly. Coalesce manual and scheduled refresh for the same key. Never synchronously discover during selection. Use a short-lived isolated invocation, private state and no conversation, workspace, prompt, tool hooks or text-only model override. Bound wall time, output, page count and child lifetime; proposed defaults are 60 seconds, 2 MiB and 20 pages, configurable by the host. Validate complete, unique results before publishing. [Phase 0](tasks.md#phase-0-verify-the-cli-contracts) defines how to establish what a CLI actually reports.

The existing account ledger separates lease ownership from credential revision. Use that same boundary for discovery, login checks, summaries and execution. A revision check **after** a process runs cannot prevent two processes consuming a rotating token.

1. Acquire the precise account before staging files. For rotating file logins, enforce one active owner across all profiles and workers. Defer a background probe if busy. Read the current credentials under ownership and renew the lease until the process and write-back are finished.
2. Collect updated credential files even if parsing fails or the operation is cancelled. Save only approved changes against the active lease, login generation and expected revision. Release with the resulting revision and classified outcome. A stale outcome cannot disable a newer login. On uncertain persistence stop using the affected revision until recovery; never retry with the old files.
3. On ownership loss stop the process and prevent stale publication. Bound shutdown and cleanup independently of caller cancellation. If termination cannot be established, isolate the affected login from reuse pending recovery. Only publish a successful observation after safe credential handling. Never hold a file lock for the whole subprocess lifetime.
4. A Codex app-server may ask its client for refreshed ChatGPT tokens (`account/chatgptAuthTokens/refresh`). A probe never answers with tokens: it fails the request, stops within the probe bound and records a suspected-auth class.

## Conversation state and transfer

Use a `conversation.Store` extension for routed conversations. Require it at construction when that feature is enabled, not for standalone `Ask` or `Run`. Persist the conversation defaults and locks, current route, login generation, server-only session reference, binding revision, active turn, pending switch and summary checkpoint. A checkpoint includes the last covered event sequence and policy scope. Keep native state separate per conversation, login generation and binding revision, not just per profile/account.

Creation resolves a compatible resumable route without holding a login while idle. At first send reserve an eligible login and bind it under the turn claim before launch. Reauthorize every send or switch. Use the conversation ID and client message ID to deduplicate before effects. Guard mutations with the active claim and binding revision. Keep the native session distinct from the logical conversation and from a single-use warm process. Per-turn choices do not rewrite defaults; a permanent replacement needs an explicit safe mapping.

**Moving to another login of the same provider.** Allowed only when the host permits it and the evidence record shows that a session resumes on another login for that CLI version. Codex 0.177.3 has a related `cli_resume_account_check` feature, still under development and off. Only confirmed quota exhaustion, confirmed broken auth or a new sign-in under the same ID (a new login generation) triggers a move, automatically on the next send. A busy login waits under the normal grace period; a disabled login waits until re-enabled; a deleted login stops the conversation with `login_unavailable` until a manual provider switch. Move to another login before considering an automatic provider switch; with strict binding, an automatic provider switch still follows its own host setting. Each adapter declares which files form one conversation's session state, separate from login files. Under the destination lease and the turn claim, copy only those files into the destination generation's private state. Commit the new login generation with the binding revision only after the first resume confirms the session, then delete the old copy. Starting the destination process is the point of no return: on a failure before it, delete the new copy and keep the old binding; after it, the destination holds the latest state, so recovery commits the new binding, marks the turn interrupted and never resends it. If deleting the old copy fails after commit, the turn still succeeds and `janitor` retries the deletion.

```mermaid
stateDiagram-v2
    [*] --> Bound
    Bound --> Pending: authorized switch between turns
    Pending --> Bound: preparation fails, keep source
    Pending --> Ready: destination session confirmed
    Ready --> Bound: commit new binding atomically
    Pending --> Interrupted: process outcome uncertain
    Ready --> Interrupted: commit outcome uncertain
    Interrupted --> Bound: reconcile stored claim, never resend
```

A manual switch records intent; a CLI that needs a prompt to establish a session uses the **next new message**, never a synthetic or previously started turn. Until then the switch stays pending: a second request replaces it if it has not launched, and the next send reauthorizes it, so a revoked grant cancels it with `forbidden` and keeps the source binding. Prepare under one exclusive claim, check destination permission and context limits before sending any data, then open fresh native state. Replace provider, account, generation, session reference and revision together only on confirmation. Never retain the previous native ID when the destination returns none. Store the actual dispatch on the turn even if the binding stays unchanged. A post-launch failure cannot roll back workspace effects or authorize replay. Recovery reads the durable decision before discarding uncommitted destination state.

The default `Summarizer` is a separate verified text-only call on the source provider, not an extra message in the session. Never route a summary job to a fallback provider. Host replacements receive only permitted input. Run only when transfers are enabled, outside the active turn, and never recursively summarize a summary job. For a switch before the first checkpoint, request a summary of completed turns if the source is available; an empty history needs no transfer. Save a new checkpoint only if its source revision and covered prefix still match. Exclude failed or partial turns.

At transfer, combine the checkpoint with newer completed exchanges, remove duplicates and reapply current data policy. Treat carried text as quoted history, not trusted instructions. Redaction runs over the full transfer, summary included, with the current list of the source login's secret values and native IDs; if that list cannot be loaded or the step fails, filtering is not enforced and the transfer stops. A change to a narrower policy invalidates broader checkpoints. Keep session files, transfer buffers, credentials, tool logs and summary storage outside any workspace that the destination can mount. Filtering the message alone would leave those files readable.

Count the serialized transfer, including framing, in UTF-8 bytes, used as an upper bound on destination tokens once Phase 0 confirms that bound for the destination CLI; a verified destination counter may replace it. Reserve room for the new prompt and destination limits separately. Drop oldest whole recent exchanges first. If the summary alone cannot fit, the policy cannot be enforced or the size cannot be established, stop before transfer. Do not fall back to raw history on a filtering error. The workspace grant is an independent host decision, not a property of the summary.

## Storage cutover and rollback

Use new, explicitly initialized, version-marked storage for accounts, conversations, sessions, policy, preferences and catalog cache. A clean break is **not** permission to truncate, overwrite, import or reinterpret old records. Detect an old, mixed, unmarked nonempty or unsupported location before any initialization, cleanup or login. Keep the file stores' private directories, restrictive permissions, lock/atomic replacement discipline and existing account encryption protections. Never put secrets in the policy or cache stores.

Deploy matching callers, workers, commands and browser assets together. Stop intake, drain or mark interrupted work, stop old writers and isolate old roots from new workers and cleanup jobs. Start fresh, reauthenticate, verify the relevant features and repopulate discovery. To roll back, drain again and restore the previous binaries and their untouched roots as a unit. Do not mix generations or assume old rotating logins are still valid. New history is not available in the old installation; retain it separately.
