# Design: Resolve a route once in Go and give the CLI only authorized inputs
Status: approved (maintainer, 2026-12-22). Live Phase 0 checks still need separate permission.

> **Changed later:** [conversation-handover](../conversation-handover/proposal.md) replaces three choices of this set: the limit of 8,000 bytes and five exchanges, the summary after every five turns, and failing without a summary. Where the two differ, that set describes what the code does.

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

Intersect implemented capabilities with **recorded evidence for the actual binary**, applicable login mode, profile, invocation and, where relevant, model and runtime. Separate basic execution, discovery, selection, effort, streaming, resume, cross-login resume, resume with a changed model or effort, schema, warm start, quota reading and tool-free execution. Pin the selected installation through dispatch; resolve the image binary if no tool is mounted. Reject a mismatch before transferring a prompt. Re-evaluate on upgrade, rollback or profile change. Never inherit evidence just because a version is newer or responds to a health check.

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
| View one login's quota on demand | `Quota` | None in this release | None in this release | None in this release |

Replace profile-only selection in the command, conversation handler and browser. Retain `aicli-auth` and `aicli-tools` for login and installation. The terminal uses host configuration and the same subject and authorization checks; it cannot bypass them with raw arguments. Host configuration names the subject the terminal acts as, and administrative commands (`policy set`, `models refresh`) work only when that configuration grants them. The terminal accepts a raw model or raw effort by name, but resolves it against the same catalog and policy as a server-issued key; it never forwards it as a CLI flag. HTTP and terminal names above are proposed, not compatibility shims. The browser gets server-filtered choices, their source, unavailable reasons and editable fields. It does not duplicate alias, fallback or priority rules.

For remote requests expose prompt and an optional allowlisted profile plus a `selection` of server-issued choice keys for provider, model, tier and effort, a raw effort key for a raw model, and permitted fallback switches. A raw choice key represents a provider-qualified catalog entry, not a free-form CLI string. A task key selects a host-defined workspace policy. Resolve choices again for the authenticated subject on submission. Construct `run.Request` from trusted server values; **only the prompt and an allowlisted profile name may pass through from the client**. "Pass through" means copied into `run.Request` after validation. A profile sent with a selection is one more constraint: it must belong to the selected provider (otherwise `selection_conflict`), and `POST /ask` accepts only tool-free profiles (otherwise `unsupported_capability`). A choice key is opaque and bound to the subject, the catalog snapshot revision and the policy revision it was issued against; it expires after 15 minutes or when either revision changes (`choice_expired`). A repeated client message ID is answered before its key is checked (see [conversation state](#conversation-state-and-transfer)). Permitted hidden models appear in listings, marked hidden, only for subjects the host allows. Never bind request JSON to execution structs. Schema, flags, model spelling, environment, login, paths, mounts, network, session and tool settings are server-owned. Treat edits to policy as requests to choose among allowed settings, not executable configuration.

Synchronous calls return a result and typed error. Project requested and selected provider/model/tier/effort, safe fallback reasons, dispatch count, elapsed time, optional reported identity and usage when known. Omitted effort is not a measured value. Mark schema delivery separately from content validation. Conversation sends return a turn handle; retain cancellation, ordered events, duplicate detection and export. Persist the actual route per turn. Never expose raw vendor diagnostics, lease details, credential updates or native session IDs. Account management may show authorized account details; ordinary route results must not. Log decisions and error classes, not prompts, answers or summaries.

## Configuration and selection

Keep mandatory permissions separate from preferences. Store only administrator changes and optional subject-scoped changes, not copies of the whole effective policy. Use `routing/memstore`, `routing/filestore` or a host `PolicyStore` with scoped reads and conditional writes by revision. An omitted field inherits; a reset removes the override; explicit false is a value. Reject unknown fields, duplicate choices, invalid orders, stale revisions or unauthorized changes as one operation. Do not silently restore broader defaults on a store error. An in-flight plan uses one preference revision but must still honor a revocation before dispatch.

The requester chose the precedence and conflict behavior in [policy scenarios](specs.md#preferences-and-authority). Resolve each layer as a group, starting with the highest. Reject contradictory explicit requirements in that group. Keep lower preferences only when compatible with higher constraints; do not treat a temporary quota failure as a configuration conflict. Validate defaults against host rules when saved. Return the origin of each effective setting and omissions without exposing another subject's preferences.

Build candidates from the intersection of trusted profiles, feature evidence, allowed catalog entries, account visibility, operation and explicit constraints. Keep **sets of eligible login generations per candidate**. Do not select using one login's model list and then lease any login for that provider. The store applies its account access, priority and capacity rules atomically within that set. Recheck the chosen generation, model, permissions and version before launch. A view is not a reservation.

Proposed ordering within the chosen constraints:

1. For an explicit tier, enumerate that tier first, then permitted lower tiers only on quota exhaustion. Within a tier exhaust the requested effort across providers before an explicitly permitted weaker effort. For Auto with explicit effort, keep effort outermost, then provider, then that provider's tier order. Without requested effort, omit the effort loop. Never infer effort from a tier name.
2. Within an eligible group prefer the configured provider order, then model priority, with stable raw ID as tie-breaker. For Auto, finish the tiers of one provider before moving on. Apply provider/model fallback only after exhausting the exact match and only within authorized alternatives. For a relaxed model with no requested tier, propose its original tier as the first choice, not an unannounced downgrade.
3. Default to fixed priority. Offer round-robin and weighted round-robin as optional provider orderings, applied **only** to interchangeable eligible providers. Use a client-local, concurrency-safe cursor, not process-global state. Do not estimate remaining quota from discovery. Do not read quota before dispatch either. A host may change ordering, not create candidates.
4. Consume a single request deadline and attempt allowance across waits and dispatches. The allowance defaults to the existing 16 dispatches per call (`maxFailovers` in `account/pool.go`). A dispatch candidate is one combination of login, model and effort. Reaching the limit with an eligible candidate untried is `attempts_exhausted`, not quota exhaustion, even if its login was already used for another model; the [error table](specs.md#error-kinds) orders mixed causes. Try another usable login before waiting. Share the busy grace period across probes of the preferred provider, not per login or poll. The pool alone owns retries and releases. Use the raw model for account restrictions and cooldowns, not a display label. For tool runs, selection ends at the first launch, even if there are no events.

**Effort scale.** The canonical scale is low < medium < high < xhigh < max. Each adapter maps a vendor level onto it only where the Phase 0 effort record for that CLI version shows the level is accepted and changes reasoning depth, not delegation or time budget. Other levels stay vendor-only: agy `none`, and Codex `ultra` and `persistent`, which change delegation and time budget rather than reasoning depth. Fallback moves only downward on the canonical scale.

**Tie-breaks and defaults (proposed).**

- **Layers before specificity.** Resolve each setting by layer first (request, conversation, personal, administrator, host, library). Only within one layer does a model default beat a tier default.
- **Relaxation order.** When several fallbacks are permitted, relax provider, then model, then effort, then tier. This keeps quality longest, as the requester chose: keep the tier before the effort, and the effort before the provider.
- **Rotation.** Round-robin and weighted orderings apply only to providers that offer the same tier and requested effort. The cursor advances once per call. A busy pick gets the normal grace period before rotation moves on.
- **Existing defaults.** A cooldown keeps the scope the CLI reported, whole login or one model. Only a missing duration gets a default: 5 minutes (`account.DefaultCooldown`). Without a reported scope, use the model the call named, or the whole login if it named none, as `account.Pool` does today. `Run` and conversation turns keep `run.DefaultTimeout` (5 hours) and `sandbox.DefaultIdleTimeout` (15 minutes). A snapshot is stale once its refresh interval passes without a newer live success.

## Discovery and credential ownership

Keep two views instead of a global list of available models:

- **Shared facts:** versioned built-in alias, tier, model priority and capability rules with host overrides. Store each raw ID exactly as its adapter defines it: the CLI's own model ID, except for Claude, whose listed values are moving aliases, so its raw ID is the `resolvedModel` (see Claude identity below). Match only reviewed identities. No fuzzy matching, name-based effort inference or unverified capability elevation.
- **Per-login observations:** key by CLI, exact version, credential domain, account ID and a unique login generation. Record collection time, last complete live success, source (`live`, `cached`, `bundled`, `unknown`, or `static` for a host list), completeness, last error class and snapshot revision. Record model ID, display name, supported and default effort, context window, input types, visibility and availability where known. Track each fact as observed, verified supplement or unknown. Separate catalog membership from quota, account health and permission. Discovery requests hidden entries and marks them hidden; a hidden model never enters Auto or a canonical ID and is eligible only through a raw pair the host allows.

**When a list counts as live.** The source label comes from evidence, not from a successful exit. Each adapter declares, per recorded CLI version, which signal proves that a list reflects the signed-in account; without one the result is `unknown`. Offline checks of the pinned versions on 2026-12-21 (no network, no login) found:

| CLI and version | Probe entry point | Offline result | Live signal still to establish |
| --- | --- | --- | --- |
| agy 1.6.1 | `agy models` | Plain text only, no structured flag. Signed out it exits 1 with a sign-in message on stderr. | Output format, and whether output differs between accounts. |
| Codex 0.177.3 | app-server `model/list` (`cursor`, `includeHidden`, `limit`, `modelProvider`) | Returns effort, hidden and default fields but no origin field. A bundled list of 15 models ships in the binary. | Established 2026-12-23: `models_cache.json`, read through `fs/readFile`, names the same models ([evidence](../aicli-v0.4/evidence.md)). |
| Claude 2.1.348 | `initialize` control request | Returns five aliases with `resolvedModel` and effort levels while signed out and offline. | Any difference that depends on the signed-in account. |

**Claude identity.** Store `resolvedModel` as the raw ID and the alias as a label. Dispatch with the concrete ID when the evidence record for that version shows the CLI accepts it. A new target for the same alias is a new model plus an omission of the old one.

If a version accepts only aliases, a check before launch cannot stop the alias from moving, and reporting the move afterwards cannot undo the disclosure. So the requester chose to keep alias routes off by default. One is eligible only when both hold:

- The host has permitted that alias by name, which accepts whatever model it points to. This is off by default. A permission for a concrete model does not imply it.
- Every feature the request needs, including `NoTools`, has evidence for that CLI version that does not depend on the model. Evidence from testing models, even every model listed today, is not enough. Acceptable evidence shows that the CLI itself enforces the feature whatever the model answers. For `NoTools` that means two recorded results: the CLI offers the model no tools, and it runs none when a local test server, standing in for the model, asks for them. A feature whose support varies by model, such as an effort level, can never qualify, so alias routes are not eligible for it.

Just before launch, confirm that the latest snapshot, which can be up to 72 hours old, still maps the alias to the planned concrete ID. On a mismatch a bound conversation stops with `model_unavailable`. A stateless call drops the candidate and continues within its constraints: a strict model choice can still use a reviewed equivalent, but never another model. After launch compare the model Claude reports in `system/init`. On a mismatch keep the answer, never replay, report the model that actually ran, queue discovery and block that alias for that login until a complete live list arrives.

`discovery.ModelCacheStore` offers scoped reads, conditional whole-snapshot replacement and invalidation. Supply `discovery/memstore`, `discovery/filestore` and a contract for host implementations. Never store login contents or raw process output. A new sign-in, replacement or recreation allocates a new generation; an in-place OAuth token refresh changes credential revision, **not** login generation. Filter old records immediately even if physical cleanup lags. Reject late probes by generation and snapshot revision. Keep weak observations separate from the last trustworthy list; lower confidence cannot refill its lifetime. Use a separate, deliberately enabled, verified host list when static fallback is allowed.

**Static fallback needs history.** A static list must not bring back a model that a live list dropped. For each login generation the persistent cache keeps a history record with an explicit state: `never_discovered`, written at sign-in, or `discovered`, with the model IDs of the latest complete live list, even after that list expires. Static fallback offers all its models only in the first state. In the second it offers only models also in the recorded list, so a confirmed list of zero models leaves nothing to offer. An empty response counts as confirmed only when the evidence record for that CLI version defines a signal for "no models"; any other empty response is a failed probe and leaves the record unchanged. If the record is missing or corrupt, refuse static fallback for that login until a complete live list or a new sign-in. Reject at construction a configuration that combines static fallback with a cache store that does not survive a restart.

After a successful login enqueue refresh. The host starts and stops a due-work loop with `janitor`; a one-shot command can run a due pass explicitly. Coalesce manual and scheduled refresh for the same key. Never synchronously discover during selection. Use a short-lived isolated invocation, private state and no conversation, workspace, prompt, tool hooks or text-only model override. Bound wall time, output, page count and child lifetime; proposed defaults are 60 seconds, 2 MiB and 20 pages, configurable by the host. Validate complete, unique results before publishing. [Phase 0](tasks.md#phase-0-verify-the-cli-contracts) defines how to establish what a CLI actually reports.

**Quota on demand.** The requester chose one function and no preflight. `client.Quota(ctx, accountID)` returns `(QuotaReport, error)` and is an optional adapter capability; a CLI without it returns `unsupported_capability`. The candidates to verify are Codex app-server `account/rateLimits/read` and `agy usage --json`. It reuses the discovery probe: same authorization as account details, exclusive lease, isolated invocation, limits and saving of refreshed login files. It does not wait for a busy login. Nothing else in aicli calls it, and its result is returned to the caller only: not cached, and not used for cooldowns, quarantine or candidate order.

The existing account ledger separates lease ownership from credential revision. Use that same boundary for discovery, login checks, summaries and execution. A revision check **after** a process runs cannot prevent two processes consuming a rotating token.

1. Acquire the precise account before staging files. For rotating file logins, enforce one active owner across all profiles and workers. Defer a background probe if busy. Read the current credentials under ownership and renew the lease until the process and write-back are finished.
2. Collect updated credential files even if parsing fails or the operation is cancelled. Save only approved changes against the active lease, login generation and expected revision. Release with the resulting revision and classified outcome. A stale outcome cannot disable a newer login. On uncertain persistence stop using the affected revision until recovery; never retry with the old files.
3. On ownership loss stop the process and prevent stale publication. Bound shutdown and cleanup independently of caller cancellation. If termination cannot be established, isolate the affected login from reuse pending recovery. Only publish a successful observation after safe credential handling. Never hold a file lock for the whole subprocess lifetime.
4. A Codex app-server may ask its client for refreshed ChatGPT tokens (`account/chatgptAuthTokens/refresh`). A probe never answers with tokens: it fails the request, stops within the probe bound and records a suspected-auth class.

**Abandoned leases.** Today a crashed worker's lease stops counting when it expires (`docs/accounts.md`). That is unsafe for a login that holds files: its CLI may still be running, or may have redeemed a token that was never saved. Change the `account.Store` contract for file logins (proposed); API-key logins keep today's behavior.

- **Detect.** Before login files are handed over, the lease durably records the machine, the runtime and a run ID that the runtime can use to find the process or container. A lease that expires without a release makes the login *uncertain*. The store derives this from the lease itself, so no surviving worker has to report it. `Acquire` skips uncertain logins.
- **Recover.** `janitor` on the same machine takes an exclusive recovery claim that expires if its holder dies. It then works in a fixed order: stop the recorded process or container and confirm that it is gone; read the login files the CLI last used and save any change against the recorded revision; run the login check. A pass makes the login usable; a confirmed failure quarantines it as today. The check counts only if Phase 0 showed that it detects a refresh token that was already redeemed.
- **Give up safely.** If any step cannot be completed, the token state is unknown: the CLI may have redeemed the stored token before it died. The login then stays uncertain, the stored files are not tried again, and only a new sign-in, which creates a new login generation, ends the state.
- **What an administrator may do.** Only confirm that the old process is gone when recovery cannot check it, for example because the machine was lost. This never makes the login usable by itself; the remaining steps, or a new sign-in, are still required.

## Conversation state and transfer

Use a `conversation.Store` extension for routed conversations. Require it at construction when that feature is enabled, not for standalone `Ask` or `Run`. Persist the conversation defaults and locks, current route, login generation, server-only session reference, binding revision, active turn, switch or move state, every native session ID used so far and summary checkpoint. A checkpoint includes the last covered event sequence and policy scope. Keep native state separate per conversation, login generation and binding revision, not just per profile/account.

Creation resolves a compatible resumable route without holding a login while idle. At first send reserve an eligible login and bind it under the turn claim before launch. Reauthorize every send or switch. A send runs in this order: identity, conversation permission, duplicate lookup, choice keys and options, route planning, turn claim, launch. A repeated client message ID therefore returns the original turn even if its choice key has expired, but not after permission was revoked. Today `SendWith` checks options before it finds a duplicate, so the lookup moves earlier; the claim still rejects duplicates atomically. Errors up to the claim are returned directly and create no turn; later ones are turn failures. Guard mutations with the active claim and binding revision. Keep the native session distinct from the logical conversation and from a single-use warm process. Per-turn choices do not rewrite defaults; a permanent replacement needs an explicit safe mapping.

**Moving to another login of the same provider.** Allowed only when the host permits it and the evidence record shows that a session resumes on another login for that CLI version. Codex 0.177.3 has a related `cli_resume_account_check` feature, still under development and off. Only confirmed quota exhaustion, confirmed broken auth or a new sign-in under the same ID (a new login generation) triggers a move, automatically on the next send. A busy login waits under the normal grace period; a disabled login waits until re-enabled; a deleted login stops the conversation with `login_unavailable` until a manual provider switch. Move to another login before considering an automatic provider switch; with strict binding, an automatic provider switch still follows its own host setting. Each adapter declares which files form one conversation's session state, separate from login files. Under the destination lease and the turn claim, copy only those files into the destination generation's private state.

An approved file name does not make its content safe: a transcript can hold a credential that the agent printed or copied. Before Launched is recorded, scan the full content of the new copy for the declared token formats and the current secret values of every login the conversation has used, with the same rule for older login revisions as in [redaction](#conversation-state-and-transfer) below. The adapter declares how to read each file type, including databases and compressed files; a file it cannot read completely fails the scan. On a match or a failed scan, refuse the move with `transfer_refused`, delete the new copy and keep the binding. Never rewrite session files, which could corrupt the session. As with redaction, the guarantee covers verbatim values, not encoded or reworded ones.

One rule decides which copy survives: **the binding changes only when the CLI's confirmation of the expected session has been saved.** Save the confirmation, the new login generation and the binding revision as one write, as soon as the CLI reports the session, not at the end of the turn. Each state below is recorded before the next step begins.

| Recorded state | Meaning | Recovery after a crash or failure |
| --- | --- | --- |
| Prepared | Files copied, process not started | Keep the old binding and delete the new copy. |
| Launched | Process may have started, no saved confirmation | Keep the old binding and old copy, and mark the turn interrupted (or failed, when the CLI reported a definite failure). Recover the destination login first, then delete the new copy. |
| Committed | Confirmation and new binding saved | Keep the new binding, delete the old copy and mark an unfinished turn interrupted. |

No state resends the turn, and the conversation stays resumable in all three. The cost of the Launched rule is that the resumed session does not remember the interrupted turn, whose file changes may remain; history says so. A crash also leaves the destination login uncertain until it is recovered. If deleting a copy fails, the outcome stands and `janitor` retries the deletion.

**Never delete a session directory that may hold the only copy of a token.** Today `sandbox/docker` writes login files into the session directory itself when the two mounts overlap (`docs/aicli-run.md`), so a CLI may have saved its rotated token there. Stage login files outside session state wherever the CLI allows it, and only after Launched is recorded. Where they must overlap, the lease records that location, and login recovery reads it like private staging. In both cases a directory in which a login was staged may be deleted only when that lease was released normally, recovery has saved its login files, or the login has a new generation. This applies to source and destination copies and to every cleanup job.

**Switching to another provider** starts a new session and follows these states:

```mermaid
stateDiagram-v2
    [*] --> Bound
    Bound --> Requested: authorized switch between turns
    Requested --> Requested: newer request replaces it
    Requested --> Bound: grant revoked, keep source
    Requested --> Preparing: claimed by the switch or next send
    Preparing --> Bound: preparation fails, keep source
    Preparing --> Launched: destination process starts
    Launched --> Bound: session confirmed, commit new binding
    Launched --> Bound: definite failure, keep source
    Launched --> Interrupted: outcome uncertain
    Interrupted --> Bound: reconcile stored claim, never resend
```

A manual switch records intent; a CLI that needs a prompt to establish a session uses the **next new message**, never a synthetic or previously started turn. Until then the switch is only requested: another request replaces it, and the next send reauthorizes it, so a revoked grant cancels it with `forbidden` and keeps the source binding. Once a send, or `SwitchProvider` itself for a CLI that needs no prompt, has claimed preparation, another switch request gets `conflict` until the transfer ends. Prepare under one exclusive claim, check destination permission and context limits before sending any data, then open fresh native state. Replace provider, account, generation, session reference and revision together only on confirmation. Never retain the previous native ID when the destination returns none. Store the actual dispatch on the turn even if the binding stays unchanged. A post-launch failure cannot roll back workspace effects or authorize replay. Recovery reads the durable decision before discarding uncommitted destination state.

The default `Summarizer` is a separate verified text-only call on any eligible login of the source provider, not an extra message in the session. Never route a summary job to a fallback provider. Host replacements receive only permitted input. Run only when transfers are enabled, outside the active turn, and never recursively summarize a summary job. For a switch before the first checkpoint, request a summary of completed turns if the source is available; an empty history needs no transfer. Save a new checkpoint only if its source revision and covered prefix still match. Exclude failed or partial turns.

At transfer, combine the checkpoint with newer completed exchanges, remove duplicates and reapply current data policy. Treat carried text as quoted history, not trusted instructions. A change to a narrower policy invalidates broader checkpoints. Keep session files, transfer buffers, credentials, tool logs and summary storage outside any workspace that the destination can mount. Filtering the message alone would leave those files readable.

**Redaction across login changes.** Earlier turns may contain tokens that have since rotated, or belong to a login the conversation has left. Do not keep old credentials to search for them. Filter the full transfer, summary included, with three sources (proposed):

- **Token formats.** Each adapter declares the formats of its CLI's login secrets, extending today's shape-based `RedactSecrets`. This also catches rotated and deleted tokens.
- **Current values.** Remove the exact secret values of every login the conversation has used that still exists.
- **Session IDs.** Remove every native session ID recorded for the conversation. These are not credentials, so the server can keep them.

For each login revision a conversation runs with, record only whether all its secret values match a declared format. At transfer, a revision that does not must still be current, so that its exact values can be removed. Otherwise, or if any step fails, stop with `transfer_refused`. A deleted login therefore does not block a transfer when its secrets had declared formats. The guarantee covers verbatim values only; an encoded or reworded secret can pass, as can a secret in the user's own text that no format matches.

The transfer limit is a hard limit in UTF-8 bytes, 8,000 by default, covering the summary, recent exchanges and framing. It makes no claim about tokens and needs no tokenizer or evidence. The new prompt is not counted; it keeps the ordinary message limit. Drop oldest whole recent exchanges first. If the summary alone does not fit or the policy cannot be enforced, stop before transfer with `transfer_refused`. If the destination still rejects the input as too long, treat it as a failed start and keep the source. Do not fall back to raw history on a filtering error. The workspace grant is an independent host decision, not a property of the summary.

## Storage cutover and rollback

Use new, explicitly initialized, version-marked storage for accounts, conversations, sessions, policy, preferences and catalog cache. A clean break is **not** permission to truncate, overwrite, import or reinterpret old records. Detect an old, mixed, unmarked nonempty or unsupported location before any initialization, cleanup or login. Keep the file stores' private directories, restrictive permissions, lock/atomic replacement discipline and existing account encryption protections. Never put secrets in the policy or cache stores.

Deploy matching callers, workers, commands and browser assets together. Stop intake, drain or mark interrupted work, stop old writers and isolate old roots from new workers and cleanup jobs. Start fresh, reauthenticate, verify the relevant features and repopulate discovery. To roll back, drain again and restore the previous binaries and their untouched roots as a unit. Do not mix generations or assume old rotating logins are still valid. New history is not available in the old installation; retain it separately.
