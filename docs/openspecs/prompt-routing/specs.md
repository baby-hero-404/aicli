# Expected behavior: Choose an authorized CLI and model for each prompt
Status: pending approval

Use these as acceptance scenarios, not claims about installed CLIs. Each row is one check: **When** describes the setup or action; **Then** describes the observable outcome. Unless a row changes it, the host enables Codex before Claude, permits both and has eligible, idle logins. Use a controlled clock and recorded dispatches. Model names and capabilities here are synthetic. Specific operation names, error mappings and optional distribution algorithms are proposals for review, not additional requester decisions.

## Three ways to ask

Use `brook` (medium), `atlas` (high) and `reed` (low) on Codex. Claude offers `spring` (medium) and a verified equivalent of `atlas` called `atlas-v2`. Both text invocations have passed tool-free verification in this fixture. Quality describes the model; effort describes how much reasoning it should use.

| When | Then |
| --- | --- |
| Send `Ask(ctx, prompt)` twice without any options. | Both select Codex `brook`. No model classification call, discovery or effort flag is needed. |
| Ask separately for high, medium and low quality. | Select `atlas`, `brook` and `reed` respectively. The chosen tier is visible. |
| Request Claude, canonical `atlas` and high effort. | Dispatch exactly once to Claude with `atlas-v2` and its verified high setting. Report the canonical model separately from its CLI spelling. |
| Set only the provider, only the canonical model or only low effort on a high-tier request. | Claude alone gets `spring`; `atlas` alone follows provider priority; high quality with low effort remains high quality. |
| Select the raw pair `claude`, `atlas-v2`. | Only that pair qualifies. Supplying `atlas-v2` as a canonical ID does not implicitly search raw names. |
| Reverse provider registration, then change the host's Auto order to low before medium and high. | The default now starts with Claude. With only Codex enabled the changed Auto order selects `reed`. No vendor has a hard-coded advantage. |

### Invalid or unavailable choices

| When | Then |
| --- | --- |
| Submit a blank prompt, an empty option, a repeated field, an invalid tier or a raw ID without its provider. | Return `invalid_request` before leasing or dispatching. |
| Combine canonical and raw choices, contradict the raw provider, or explicitly request medium `brook` and high tier. | Return `selection_conflict`, independent of option order. No fallback repairs a contradictory request. |
| Ask for an unknown name, an unreviewed alias, a forbidden model or the only model of an account the caller cannot access. | Return `no_eligible_route` without revealing whether another subject could use it. Never approximate a name. |
| Request effort `none`, `ultra` or `persistent` through the canonical effort option. | Return `invalid_request`. The canonical scale is low, medium, high, xhigh, max. |
| Pair a raw Codex model with raw effort `ultra`, first without and then with host permission for that level on that model. | Without permission return `no_eligible_route`. With it dispatch once with `ultra`, report it as a raw effort, and never fall back to or from it. |
| Send a raw effort without a raw model pair, or with only a canonical model. | Return `invalid_request` before leasing or dispatching. |
| Select the raw pair `claude`, `opus`. | Return `no_eligible_route`. An alias is a label, not a raw ID; the raw ID is the concrete model the alias pointed to. |
| Map two incompatible models to one execution identity, or supply a duplicate provider, unknown CLI, invalid model spelling or ambiguous alias. | Reject the configuration before publishing any part of it. A host alias override may map verified equivalents, not invent compatibility. |
| Require streaming, schema delivery, tool-free execution or resume on an otherwise eligible route missing that feature. | Remove that route. If none remain, report `unsupported_capability` without sending the prompt. Never substitute an agent for a text call. |

## Ordering and exhaustion

A provider is exhausted only after checking its permitted alternatives. A busy login still has capacity later; it is not a quota failure. A fallback is permission to relax one named choice, never permission to relax another.

| When | Then |
| --- | --- |
| Codex `brook` is out of quota but Codex high and Claude medium are available. Then exhaust Codex high, then low. | Auto chooses Codex high, then Codex low, then Claude medium. It returns to the preferred provider once eligible again. |
| Offer two models of the same tier on one provider. Change the host priority, then make priorities equal. | Follow the built-in priority first, the override after the change and stable raw ID order on ties. Concurrent calls with different choices cannot change each other's plans. |
| Select rotating distribution, then weighted distribution with weights 2:1, on two equally eligible providers. | Two successive calls in a fresh rotation use different providers; a full three-call weighted cycle assigns two and one. A disabled provider receives none. Reject nonpositive weights. |
| One matching login is busy and another is free on the same provider. | Use the free eligible login without waiting. Never borrow a login that did not offer that model. |
| All matching preferred logins are busy. Free one after 4 seconds, then repeat without freeing one. | First call stays on the preferred provider. Second proceeds to the next allowed provider after 5 seconds total, not 5 seconds per account. Changing the grace period changes that boundary. |
| Cancel during a wait, set a shorter deadline, or leave only busy logins under a strict provider selection. | Stop on cancellation or deadline; otherwise report `busy` after the grace period. Never treat busy as exhausted quota. |
| Ask for high quality and exhaust all high-tier quota. | Default: `quota_exhausted` with the earliest known retry time. With tier fallback enabled, try permitted lower tiers in descending order. Missing capabilities, busy logins and unconfirmed failures alone cannot lower the tier. |
| Request an effort unsupported by all matching models. | Default: `unsupported_effort`. Only an explicit effort fallback policy permits the next supported lower setting. Never omit the flag to simulate a match. |
| Enable effort fallback and request `max` where matching models offer only `xhigh` and `high`. | Use `xhigh`, the next lower level on the canonical scale, and report it. Never move up the scale or into a vendor-only level. |
| Enable effort fallback. Codex offers only medium effort but Claude offers the requested high effort in the same tier. | Claude high effort wins before Codex medium effort, including in Auto. A strict provider constraint still excludes other providers. |
| Enable both fallbacks. High-tier high-effort quota is exhausted; high-tier medium effort and medium-tier high effort remain. | Keep high quality and lower effort first. Report the effective effort and reason. |
| Omit effort, then set a host tier default, then a more specific model default. | First use the CLI default with no flag. Apply the tier default next, then the model default. A caller's compatible explicit effort wins. |
| Pin the provider and exhaust it, or pin a model and exhaust all its equivalents. | Stop by default. Caller opt-in to the corresponding fallback permits an authorized alternative only for that constraint. A host prohibition always wins. |
| Pin provider, canonical model, high tier and high effort, allow all four fallbacks, then exhaust each option in turn. | Relax provider first, then model, then effort, then tier, each only where permitted. Report every relaxed choice. |
| Select rotating distribution. The picked provider is busy, then on the next call fails with quota. | Interchangeable providers offer the same tier and requested effort. The cursor advances once per call when a provider is picked, not per attempt. A busy pick gets the normal grace period before the next provider in rotation; a quota failure moves on without advancing the cursor again. |
| Pin both provider and canonical model. Allow only provider fallback, then only model fallback. | In the first case keep the same canonical model on another provider. In the second keep the provider and select an allowed replacement. A raw pair cannot cross providers on either permission alone. |

### Dispatch outcomes

| When | Then |
| --- | --- |
| A stateless attempt gets a verified quota response or a confirmed unusable login. | Apply the model or account cooldown at the reported scope, or quarantine only the confirmed login. Without a reported reset time, rest that login and model for 5 minutes (the existing `account.DefaultCooldown`). Try remaining permitted accounts and targets in the same plan. A different alias cannot evade the cooldown. |
| A successful CLI prints `401` or the prompt contains quota wording. | Keep the successful result. Ordinary text alone cannot disable a login, establish quota or trigger a retry. |
| A failed call has only suspected auth, a network, decoder, sandbox or unknown error. | Report that failure, without quarantining a login, changing provider or resubmitting the prompt. |
| Make the sixteenth stateless dispatch succeed, then repeat with another retryable failure on that dispatch. | The default limit is 16 dispatches per call. Return the success in the first case. In the second report exhaustion without a seventeenth dispatch. Waits consume time, not attempts. |
| Reach the default 180-second text deadline, a shorter parent deadline or exceed the default 1 MiB limit on either output stream. | Stop with the corresponding limit or context error. No new budget on fallback. Return no partial answer as success. `Run` and conversation turns keep the existing defaults: 5 hours (`run.DefaultTimeout`) and 15 minutes without output (`sandbox.DefaultIdleTimeout`), unless the host sets others. |
| A server-supplied schema is malformed, or a CLI accepts a valid schema but returns nonconforming text. | Reject malformed input before launch. In the second case report delivery only, never claim output validation. |
| Inspect a successful fallback and a failed call without vendor usage metadata. | Show the selected route, reason and actual dispatch count. Do not infer a reported model, usage or default effort. A failed call has a stable error kind and no successful answer. |

## Discovery and model identity

| When | Then |
| --- | --- |
| Complete sign-in, advance the clock to just before and then to 24 hours after refresh, and request a manual refresh. | Queue discovery after sign-in, not before the interval, again when due, and on authorized demand. The interval is configurable per account. Overlapping requests share one active probe per key. |
| Call `Ask`, list models or start a conversation while a refresh is due. | Read the usable snapshot without launching or awaiting discovery. A probe unable to lease a busy login defers instead of forcing a second owner. |
| Discover a new ID that matches reviewed classification rules, and another that does not. | Classify the first using versioned defaults or a host override. Keep the second pending and out of routing until explicitly classified and permitted. Neither case grants execution rights or `NoTools` (the verified property that a text call cannot use tools). |
| Two logins on the same CLI report different models, effort levels or restrictions. | Share the model description and quality rules, but expose and lease only eligible login/model pairs. Quota, health and authorization still apply even to a listed model. |
| An effort list is present, absent or explicitly empty. | Respect the observed list, including an explicit denial. Only missing data may use verified version-specific metadata. Unknown effort cannot satisfy an explicit request. Unknown context, default effort or input type stays unknown. |
| Inspect a normalized entry with a raw name, display label, effort, context or input information from different sources. | Keep the exact raw ID as its adapter defines it (for Claude, the concrete model an alias points to, not the alias). Mark each fact as observed, supplied by verified metadata or unknown. Treat labels as data, not commands or markup. |
| Claude reports alias `opus` pointing to `claude-opus-5-5`; a later complete live list points it to `claude-opus-5-6`. | Store `claude-opus-5-5` as the raw ID with `opus` as a label. After the change remove `claude-opus-5-5` for that login and keep `claude-opus-5-6` pending unless a reviewed rule classifies it. Dispatch passes the concrete ID; only a version recorded as accepting aliases alone gets the alias, as in the next row. |
| On a Claude version recorded as accepting only aliases, bind `claude-opus-5-5`, then let the latest snapshot map `opus` to another model before the next dispatch. | Before launch, compare the alias's target in the latest snapshot with the bound concrete ID. If they match, dispatch with `opus`. If not, stop a bound conversation with `model_unavailable`; for a stateless call drop that candidate and continue the plan, without counting a dispatch. |
| On an alias-only version, the snapshot still maps `opus` to `claude-opus-5-5`, but the model Claude reports in `system/init` is `claude-opus-5-6`. | Keep the answer and do not replay. Report `claude-opus-5-6` as the model that ran, mark the alias as moved and queue discovery. |
| On an alias-only version, the snapshot is missing, expired or unreadable when the alias is checked. | Return `catalog_unavailable` without dispatching. |
| Codex lists a model as hidden. Request it through Auto and `WithModel`, then through `WithRawModel` without and then with host permission for that model. | Auto and `WithModel` never select it. `WithRawModel` returns `no_eligible_route` without permission and dispatches once with it. Catalog listings show it, marked hidden with a raw key, only to subjects the host allows. |
| A complete live response omits an earlier model. | Remove it immediately for this login only. A stale copy or static fallback cannot resurrect a model explicitly removed from a valid list. |
| Replace the login under the same ID, delete and recreate it, or switch binary version while a refresh is in flight. | The prior list becomes ineligible immediately. Schedule fresh discovery. A late response cannot publish under the new identity. |
| A CLI refreshes an OAuth token without changing the login. | Preserve the model list and its original freshness clock across the credential revision change. |

### Unreliable discovery and cache failures

| When | Then |
| --- | --- |
| A probe times out, exits unsuccessfully, sends malformed or duplicate records, exceeds a bound (by default 60 seconds, 2 MiB of output or 20 pages), loops a cursor or fails partway through pagination. | Stop and reap the process. Record a safe error class. Never replace the last complete snapshot with a partial list. Treat an unexplained empty response as failure, not proof that every model disappeared. |
| A successful process actually returned a cached or bundled list, or its source cannot be established. | Label it `cached`, `bundled` or `unknown`, not `live`. It may inform diagnostics, not establish new entitlement, retire a model or extend the last trusted success. |
| A live success at time zero is followed by repeated failures. Read at 71 hours 59 minutes and at 72 hours. | A snapshot is stale once its refresh interval (24 hours by default) has passed without a newer live success. The first read may use the visibly stale snapshot with all current checks. At 72 hours it expires. A host-configured lifetime changes the cutoff; failures never move its origin. |
| A probe succeeds on a CLI version with no recorded live signal: a Claude list identical to the signed-out one, or a Codex list whose origin no recorded signal establishes. | Label it `unknown`; that provider follows the next row. A version with a recorded signal may produce `live`. Evidence never carries over to another version. |
| No trusted list exists or it has expired, including on first login or when discovery is unsupported. | Default: `catalog_unavailable` for that route. Only explicit host opt-in permits a separately verified static list, marked static and limited to the same authorized scope. It also applies after a live snapshot expires, minus every model a complete live list for that login generation removed. An unrelated valid provider remains usable for Auto. |
| Restart the memory and file cache implementations; run the same contract against a custom store. | Memory starts empty. Persistent implementations retain the complete snapshot and original times. A corrupt record or failed write cannot produce a newer success or broaden access. |
| A refresh loses a race to a newer complete snapshot. | Keep the newer list and its timestamp. No partial replacement and no cross-account invalidation. |

### Credential safety

| When | Then |
| --- | --- |
| Race discovery, login check, summarization and a run on one rotating file login across two workers. | At most one process has those credentials at a time. The next owner reads the saved revision. An independent login remains usable. |
| A probe changes approved credential files and then fails to parse its model list. | Persist refreshed credentials under the lease before release even though the catalog refresh failed. Do not copy unapproved files or raw diagnostics. |
| During a Codex app-server probe the server asks the client for refreshed ChatGPT tokens. | Supply no tokens. Fail the request or end the probe within its time bound, reap the process and record a safe error class. Treat it as suspected auth: keep the last snapshot and do not quarantine the login on this signal alone. |
| A stale worker reports invalid auth or tries to save after a newer replacement or refresh. | Refuse stale mutation. The newer login remains usable, and the stale worker cannot publish a snapshot. |
| Lease renewal fails, credential persistence fails or a child cannot be stopped reliably. | Stop dispatch and publication; do not retry. Prevent reuse of the affected uncertain login until safe recovery. Report the ownership or persistence failure without leaking credentials. |

## Preferences and authority

| When | Then |
| --- | --- |
| Configure six different defaults and remove the highest remaining one in turn. | Resolve request → conversation → personal → administrator → host → library. Expose the effective source. Account access, binding, mandatory policy and locks always win. |
| Set a host tier default effort of high and an administrator model default effort of low for the same model. Then move both to the host layer. | The administrator layer wins because it is higher. Within one layer the model default beats the tier default. |
| A personal default says Claude, medium `spring`, high effort; the request requires high quality. | Drop `spring` only. Retain Claude and high effort when compatible. Do not discard the whole layer or turn a hard restriction into a preference. |
| Edit administrator settings with writes disabled, then enable writes and try as a non-administrator and as an authorized administrator. | Default is read-only. Only the last write succeeds. No editor can change the host's security limits or verification evidence. |
| Override only provider order and then change the host's other defaults. Reset the override. | Unchanged fields follow the host immediately on the next plan. Reset reveals the host order. Explicit false is not treated as a missing value. No write changes the original host configuration. |
| Set an option for one request with personal storage off. Then enable saved preferences for two subjects. | No implicit persistence. By default only preferred provider, canonical model, tier and canonical effort can be saved, separately for each subject. Raw models and raw effort cannot be saved unless the host allows those fields. No client can choose another subject's scope. |
| Try to save provider fallback order, tier or effort fallback or automatic migration, then grant exactly one of those fields. | Refuse all by default. Only the newly permitted field may change, within host limits. Saving a preference cannot grant workspace access or override a strict pin. |
| Two editors update the same revision, one submits an invalid mixed patch, or the store fails during a write. | One concurrent update wins; the stale editor gets a conflict and can reload. Invalid and failed patches change nothing. A read failure cannot silently substitute a more permissive policy. |
| Restart a client with each policy store and exercise a request during an update. | Memory resets; the file store restores scoped overrides; custom implementations obey the same revision contract. A request sees one complete preference revision. A newly revoked permission stops dispatch even after planning. |

## Jobs and conversations

| When | Then |
| --- | --- |
| Run a workspace task without specifying a CLI. The preferred provider cannot meet the required permissions or streaming capability. | Choose another permitted route before launch. Read-only work cannot write the source. If isolation cannot be enforced, start nothing. |
| A started job edits a file and then fails before any event or output. | Report failure with one launch. Do not replay on another account, CLI or model, even for quota or auth. |
| Enable routed conversations on a store without the routing extension. | Refuse that configuration explicitly. The extension is not required to use text or isolated jobs alone. |
| Create a conversation using Auto, restart before first send and again after a successful turn. | Persist the chosen resumable route at creation without an idle lease. Bind the first login before dispatch. Reload the same route, login generation and private session after restart. |
| The bound login becomes busy or ineligible. | Strict binding by default: no silent substitution. A different eligible login of the same provider needs host permission **and** a recorded check that a session resumes on another login for that CLI version, and only the triggers in the next row allow it. A missing native session is not permission to start over. |
| Host permission and evidence allow a move; the bound login has confirmed exhausted quota, confirmed broken auth, or was signed in again under the same ID, and another eligible login (possibly the new generation of the same account) is free. | On the next send, copy only the files the adapter declares as that conversation's session state into the new login's private state, never login files. Resume there and record the new login generation on the binding. Leave the old copy unchanged until the binding commits, then delete it. |
| With moves allowed, the bound login is only busy, or fails with suspected auth, a timeout or an unknown error. | No move. A busy login waits under the normal grace period, then reports `busy`; other failures are reported as they are. |
| The bound login is disabled, then re-enabled; separately, it is deleted. | Disabled: report `login_unavailable` and continue on the same login once it is re-enabled. Deleted: stop with `login_unavailable`; only a manual provider switch continues the conversation. |
| The bound login's catalog expires or becomes `unknown`. | Report `catalog_unavailable` and keep the binding. Expiry is not quota or auth, so it triggers no move. |
| The worker crashes during a move, first before the destination process starts and then after it starts. | Before start: keep the old binding and delete the new copy. After start the destination holds the latest state: commit the new binding on recovery, record the turn as interrupted, never resend it, and delete the old copy. |
| Deleting the old copy fails after the new binding commits. | The turn still succeeds. The old copy is unreachable from the binding; `janitor` retries the deletion. |
| The copy fails partway, or the first resume on the new login does not confirm the session. | Keep the old binding and delete the partial copy. Do not resend a started turn. Report the failure; never start a fresh session without a transfer. |
| Override model or tier for one turn, then effort independently, and send the next turn without overrides. | Use compatible choices within the same provider for that turn only. Restore defaults on the next. Reject unsupported resume changes or a locked field without changing the other lock. |
| A complete live refresh retires the bound model. | Stop with `model_unavailable` by default. Only an explicit host replacement on the same provider with verified safe resume may replace it. A priority change alone does not move a conversation. |
| Race two sends, repeat a client message ID or lose the worker after launch. | One active turn. A duplicate returns the original turn; a different concurrent send reports conflict. Recover an abandoned launch as interrupted, never as a new send. Keep ordered events and history. |

## Switching providers

A binding is the saved link between the logical conversation and its current CLI session. A transfer starts a new native session; it is never a cross-provider resume.

| When | Then |
| --- | --- |
| An authorized caller requests a manual switch between turns. | Keep the conversation ID and continuous history. Start clean destination state and show the actual provider/model on each turn. Never copy source session files or a native ID. |
| Exhaust permitted quota or confirm every eligible source login is unusable. Compare default mode, automatic mode and a quota-only host rule. | Default waits for an explicit switch. Automatic mode may switch at the next safe boundary for quota or confirmed auth. The narrower rule excludes auth. A strict provider pin still requires explicit permission to change. |
| Encounter temporary busy, timeout, network error, suspected auth, missing lease, sandbox error or an unknown failure. | None triggers automatic migration. One exhausted account alone is insufficient when an authorized usable source alternative remains. |
| Request a manual switch to a CLI that needs a prompt to open a session. Before the next send, request a second switch, then revoke the destination's workspace grant. | The switch stays pending until the next send. A second request replaces a pending switch that has not launched. A revoked grant cancels it at the next send with `forbidden`; the source binding stays. |
| A turn runs a tool and then exhausts quota. Request a switch while the turn is active. | Refuse concurrent transfer. Finish that turn as failed and never replay it. Only a new send may execute on the destination. |
| Transfer is enabled and five turns complete. Complete two more and switch. | Create a checkpoint after five completed turns using a separate source-provider text call. Include only the two newer exchanges with it. Changing the interval changes the checkpoint; disabling transfer prevents summary calls. |
| Switch after two completed turns before a scheduled summary, then repeat with an empty conversation. | Use an on-demand source summary for the two turns, not a third provider. With no prior history send no context and spend no summary quota. |
| Supply a host summarizer, or complete a stale summary after the binding changes. | Use the host implementation instead of the default. Reject a stale result. A failed summary cannot overwrite a good checkpoint or turn a completed message into a failure. |
| Inspect transfer data containing tool output, file excerpts, login secrets and native identifiers. | Default: a filtered summary and redacted recent messages only. Host opt-in may add permitted tool or file content. Always exclude credentials, authentication tokens and native session IDs, including from summaries. Filtering is enforced when the redaction step ran over the full text, summary included, with the current list of the source login's secret values and native IDs. If that list cannot be loaded or the step fails, stop. |
| The source is out of quota with no usable summary, or cannot run a verified text summarizer. | Default: `Send` fails with `summary_unavailable`, the binding is unchanged and nothing reaches the destination. So an automatic switch cannot succeed before the first checkpoint. Only an explicit host policy allows filtered recent history alone within the same limits. |
| Offer six uncovered turns or a transfer exceeding 8,000 destination tokens. Lower both limits and repeat. | Keep at most the latest five whole turns and at most 8,000 tokens including the summary and framing by default. Enforce both configured limits together, dropping oldest exchanges first. Size is counted in UTF-8 bytes, treated as an upper bound on destination tokens where Phase 0 confirmed that bound for the destination CLI; otherwise size is unknown. If the summary alone cannot fit or size is unknown, stop. |
| Request transfer for a workspace not granted to the destination, then grant that provider for that workspace only. | Deny by default before disclosing context or mounting files. The grant permits only that workspace and does not broaden tool, write or network rights. |
| Grant access to the workspace and inspect every destination mount. | The granted source files are accessible but no source login, session, transfer buffer, summary store or private log is reachable through the workspace. |
| Destination initialization fails, returns no usable session confirmation or loses its claim. | Preserve the source binding and history. Never combine an old session ID with a new provider. If a new turn had to start, record its actual outcome without resending it. |
| Crash before or after committing the destination, or race two switches. | Recover one complete binding, old before commit or new after it. A stale worker cannot overwrite it. Do not double-send context or silently repeat a pending turn. |

## Interface parity and isolation

| When | Then |
| --- | --- |
| Repeat the three prompt examples, a permitted raw effort, a strict refusal, model listing, refresh, switch and policy edit through Go, terminal, HTTP and browser using the same identity and state. | Observe the same decisions, permitted actions, reasons and effective settings. The web UI offers Auto without a preselected vendor and shows stale, empty, denied and failed states rather than silently changing choices. |
| Use a keyboard to select a tier, change an allowed effort, reset a preference and handle a conflicting edit. | Labeled controls are reachable, restrictions explained, errors announced and the conflicting draft retained for review. The browser does not compute a replacement route. |
| Submit forged execution fields, another account's refresh, a disallowed origin, a missing identity or a revoked conversation permission. | Reject before execution or disclosure. Enforce existing request, rate and stream limits. |
| Submit a choice key after 15 minutes, after the catalog or policy revision it was issued against changes, or under another subject. | Return `choice_expired` before planning; the client fetches fresh choices. |
| Send `profile` with a selection: a profile of another provider, then a profile that is not tool-free on `POST /ask`. | Return `selection_conflict`, then `unsupported_capability`. A valid profile acts as one more constraint resolved with the selection. |
| Trigger each error kind below through Go, HTTP and the terminal, synchronously and as an asynchronous turn failure. | HTTP status and terminal exit code follow the table. The terminal exits 0 on success. Go and turn events carry the same safe reason. |
| Inspect results, errors, logs, exported events, browser traffic and cache files after a failed probe and a successful transfer. | No credentials, native session IDs or raw diagnostics. No prompts, answers or summaries in routing logs. Authorized history stays readable; ordinary route metadata reveals no private account identifiers. |

### Error kinds

Proposed mapping. An exit code of 2 means the invocation itself must change; 1 means an operational failure.

| Error kind | When | HTTP | Terminal exit |
| --- | --- | --- | --- |
| `invalid_request` | Malformed or incomplete input | 400 | 2 |
| `selection_conflict` | Contradictory choices | 422 | 2 |
| `choice_expired` | Stale or foreign choice key | 409 | 2 |
| `unauthenticated` | No resolved identity | 401 | 1 |
| `forbidden` | Identity lacks permission | 403 | 1 |
| `no_eligible_route` | Unknown, unreviewed or inaccessible model; the same answer whether it exists or not | 404 | 1 |
| `unsupported_capability`, `unsupported_effort` | No route offers the required feature or effort | 422 | 1 |
| `model_unavailable`, `login_unavailable` | The bound model or login can no longer serve the conversation | 409 | 1 |
| `conflict` | Stale revision, concurrent send or pending switch | 409 | 1 |
| `quota_exhausted` | Every permitted route is out of quota | 429, with `Retry-After` when known | 1 |
| `busy`, `catalog_unavailable`, `summary_unavailable` | Temporarily unable to serve | 503, with `Retry-After` when known | 1 |
| `auth_failed` | Suspected or confirmed authentication failure | 502 | 1 |
| `cli_failed`, `output_limit` | Network, decoder, sandbox, unknown CLI error or output over the limit | 502 | 1 |
| `timeout` | Deadline reached | 504 | 1 |
| `internal` | Lease, ownership or persistence failure | 500 | 1 |

## Release and storage boundaries

| When | Then |
| --- | --- |
| Present a fourth executable, a custom registration, an arbitrary model-service URL or a profile name that resembles a trusted one. | None becomes a provider. Only the three built-in adapters can execute; no direct vendor HTTP or SDK path is used. |
| Verify agent execution on a new version but not discovery or tool-free use. Change the installed version between selection and launch, then roll back. | Only evidenced combinations are usable. A version mismatch stops before prompt delivery. Rollback uses evidence and cache for the restored version only. An unsupported CLI feature does not block other verified releases. |
| Grant a tool-free setting in policy without matching verification, or try to reuse a warm process from another version, model or login generation. | Neither grants a valid text invocation. Reject unverified tool-free use before prompt delivery; never send a prompt to a mismatched warm process. |
| Open an old, mixed, unmarked nonempty or unknown-format storage location. | Refuse before writing, migrating, deleting or scheduling cleanup. A new empty location starts without logins or conversation history. |
| Restart against new storage, then roll back using the previous installation and isolated roots. | Matching versions read their own records only. No writer or cleanup job touches the other generation. No compatibility adapter or automatic history conversion is required. |
