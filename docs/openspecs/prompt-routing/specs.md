# Expected behavior: Choose an authorized CLI and model for each prompt
Status: approved (maintainer, 2026-12-22). Live Phase 0 checks still need separate permission.

> **Changed later:** [conversation-handover](../conversation-handover/proposal.md) replaces three choices of this set: the limit of 8,000 bytes and five exchanges, the summary after every five turns, and failing without a summary. Where the two differ, that set describes what the code does.

Use these as acceptance scenarios, not claims about installed CLIs. Each row is one check: **When** describes the setup or action; **Then** describes the observable outcome. Unless a row changes it, the host enables Codex before Claude, permits both and has eligible, idle logins. Use a controlled clock and recorded dispatches. Model names and capabilities here are synthetic. Specific operation names, error mappings and optional distribution algorithms were proposed by this spec and approved with it, not chosen separately by the requester.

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
| Select rotating distribution on two equally eligible providers and make two calls. | The two calls in a fresh rotation use different providers. A disabled provider receives none. |
| Select weighted distribution with weights 2:1 on the same providers and make three calls. Then configure a zero or negative weight. | A full three-call cycle assigns two and one. Reject nonpositive weights. |
| One matching login is busy and another is free on the same provider. | Use the free eligible login without waiting. Never borrow a login that did not offer that model. |
| All matching preferred logins are busy. Free one after 4 seconds, then repeat without freeing one. | First call stays on the preferred provider. Second proceeds to the next allowed provider after 5 seconds total, not 5 seconds per account. Changing the grace period changes that boundary. |
| Cancel while waiting for a busy login, or set a shorter deadline. | Stop on cancellation or deadline. |
| Leave only busy logins under a strict provider selection. | Report `busy` after the grace period. Never treat busy as exhausted quota. |
| Ask for high quality and exhaust all high-tier quota, with default settings. | Return `quota_exhausted` with the earliest known retry time. |
| Repeat with tier fallback enabled. | Try permitted lower tiers in descending order. Missing capabilities, busy logins and unconfirmed failures alone cannot lower the tier. |
| Request an effort unsupported by all matching models. | Default: `unsupported_effort`. Only an explicit effort fallback policy permits the next supported lower setting. Never omit the flag to simulate a match. |
| Enable effort fallback and request `max` where matching models offer only `xhigh` and `high`. | Use `xhigh`, the next lower level on the canonical scale, and report it. Never move up the scale or into a vendor-only level. |
| Enable effort fallback. Codex offers only medium effort but Claude offers the requested high effort in the same tier. | Claude high effort wins before Codex medium effort, including in Auto. A strict provider constraint still excludes other providers. |
| Enable both fallbacks. High-tier high-effort quota is exhausted; high-tier medium effort and medium-tier high effort remain. | Keep high quality and lower effort first. Report the effective effort and reason. |
| Omit effort, then set a host tier default, then a more specific model default. | First use the CLI default with no flag. Apply the tier default next, then the model default. A caller's compatible explicit effort wins. |
| Pin the provider and exhaust it, or pin a model and exhaust all its equivalents. | Stop by default. Caller opt-in to the corresponding fallback permits an authorized alternative only for that constraint. A host prohibition always wins. |
| Pin provider, canonical model, high tier and high effort, allow all four fallbacks, then exhaust each option in turn. | Relax provider first, then model, then effort, then tier, each only where permitted. Report every relaxed choice. |
| Rotate between providers that differ in tier or requested effort, then between providers that offer the same ones. | Only the second group is interchangeable and rotates. The cursor advances once per call when a provider is picked, not per attempt. |
| The provider picked by rotation is busy. | It gets the normal grace period before the next provider in rotation. |
| The provider picked by rotation fails with quota. | Move on to the next provider without advancing the cursor again. |
| Pin both provider and canonical model. Allow only provider fallback, then only model fallback. | In the first case keep the same canonical model on another provider. In the second keep the provider and select an allowed replacement. A raw pair cannot cross providers on either permission alone. |

### Dispatch outcomes

| When | Then |
| --- | --- |
| A stateless attempt gets a verified quota response. | Apply the model or account cooldown at the reported scope, then try the remaining permitted accounts and targets in the same plan. A different alias cannot evade the cooldown. |
| A quota response covers the whole login and reports no reset time. | Rest the whole login for 5 minutes (the existing `account.DefaultCooldown`). |
| A quota response covers one model and reports no reset time. | Rest only that model on that login for 5 minutes. Other models on the login stay eligible. |
| A quota response reports no scope. | Rest the model the call named, or the whole login if it named none, as today. Use the reported reset time, or 5 minutes without one. |
| A stateless attempt confirms that a login is unusable. | Quarantine only that login and try the remaining permitted accounts and targets in the same plan. |
| A successful CLI prints `401` or the prompt contains quota wording. | Keep the successful result. Ordinary text alone cannot disable a login, establish quota or trigger a retry. |
| A failed call has only suspected auth, a network, decoder, sandbox or unknown error. | Report that failure, without quarantining a login, changing provider or resubmitting the prompt. |
| Make the sixteenth stateless dispatch succeed. | Return the success. The default limit is 16 dispatches per call. Waits consume time, not attempts. |
| The sixteenth dispatch fails with a retryable failure and an eligible candidate is still untried. A candidate is one combination of login, model and effort. | Return `attempts_exhausted` without a seventeenth dispatch. |
| One login offers 17 eligible models. The first 16 each fail on a quota that covers only that model. | Return `attempts_exhausted`: the seventeenth model is an untried candidate even though its login was already used. |
| Repeat, but the sixteenth failure reports a quota that covers the whole login. | Return `quota_exhausted`: the cooldown removes the seventeenth candidate. |
| The sixteenth dispatch fails with a retryable failure and no eligible candidate is left. | Report the cause: `quota_exhausted` if any attempt failed on quota, otherwise `auth_failed`. |
| A text call reaches the default 180-second deadline or a shorter parent deadline, or exceeds the default 1 MiB limit on either output stream. | Stop with `timeout` or `output_limit`; caller cancellation is `cancelled`. No new budget on fallback. Return no partial answer as success. |
| Start `Run` or a conversation turn without setting limits. | Keep the existing defaults unless the host sets others: 5 hours (`run.DefaultTimeout`) and 15 minutes without output (`sandbox.DefaultIdleTimeout`). |
| A server-supplied schema is malformed, or a CLI accepts a valid schema but returns nonconforming text. | Reject malformed input before launch. In the second case report delivery only, never claim output validation. |
| Inspect a successful fallback and a failed call without vendor usage metadata. | Show the selected route, reason and actual dispatch count. Do not infer a reported model, usage or default effort. A failed call has a stable error kind and no successful answer. |

## Discovery and model identity

| When | Then |
| --- | --- |
| Complete sign-in, then advance the clock to just before and then to 24 hours after refresh. | Queue discovery after sign-in, not before the interval, and again when due. The interval is configurable per account. |
| Request a manual refresh while another refresh of the same key is active. | Queue discovery on authorized demand. Overlapping requests share one active probe per key. |
| Call `Ask`, list models or start a conversation while a refresh is due. | Read the usable snapshot without launching or awaiting discovery. A probe unable to lease a busy login defers instead of forcing a second owner. |
| Discover a new ID that matches reviewed classification rules. | Classify it using versioned defaults or a host override. This does not grant execution rights or `NoTools` (the verified property that a text call cannot use tools). |
| Discover a new ID that matches no rule. | Keep it pending and out of routing until it is explicitly classified and permitted. A model that its provider marks as running only when named needs no rule: a call that names it runs it, and nothing else does ([provider rules](../provider-model-policy/specs.md)). |
| Two logins on the same CLI report different models, effort levels or restrictions. | Share the model description and quality rules, but expose and lease only eligible login/model pairs. Quota, health and authorization still apply even to a listed model. |
| An effort list is present, absent or explicitly empty. | Respect the observed list, including an explicit denial. Only missing data may use verified version-specific metadata. Unknown effort cannot satisfy an explicit request. Unknown context, default effort or input type stays unknown. |
| Inspect a normalized entry with a raw name, display label, effort, context or input information from different sources. | Keep the exact raw ID as its adapter defines it (for Claude, the concrete model an alias points to, not the alias). Mark each fact as observed, supplied by verified metadata or unknown. Treat labels as data, not commands or markup. |
| Claude reports alias `opus` pointing to `claude-opus-5-5`. | Store `claude-opus-5-5` as the raw ID with `opus` as a label. Dispatch passes the concrete ID; only a version recorded as accepting aliases alone gets the alias, under the alias-only rows below. |
| A later complete live list points `opus` to `claude-opus-5-6`. | Remove `claude-opus-5-5` for that login. Keep `claude-opus-5-6` pending unless a reviewed rule classifies it. |
| On an alias-only version (a Claude version recorded as accepting only aliases), request a model without the host's permission for its alias. | That route is not eligible. Return `no_eligible_route` if none remains. |
| On an alias-only version, repeat with the host's permission for that alias. | Dispatch with the alias. |
| On an alias-only version, the alias is permitted but the tool-free evidence comes only from testing models, whether one or every model listed today. | The route is not eligible: the alias may move to a model nobody tested. |
| On an alias-only version, the alias is permitted and the request names an effort level. | The route is not eligible, because support for a level depends on the model. |
| On an alias-only version with the alias permitted, a conversation is bound to `claude-opus-5-5`. The latest snapshot maps `opus` to another model before launch. | Compare the alias's target with the planned concrete ID just before launch. They differ, so stop with `model_unavailable`. |
| The same change happens before a stateless call launches. | Drop that candidate without counting a dispatch and continue with whatever the call's constraints still allow. If nothing remains, return `model_unavailable`. |
| On an alias-only version, the snapshot still maps `opus` to `claude-opus-5-5`, but the model Claude reports in `system/init` is `claude-opus-5-6`. | Keep the answer and do not replay. Report `claude-opus-5-6` as the model that ran, mark the alias as moved and queue discovery. |
| Send another request through that moved alias. | Nothing more is dispatched through it for that login until a complete live list arrives. |
| On an alias-only version, the snapshot is missing, expired or unreadable when a bound conversation checks the alias. | Return `catalog_unavailable` without dispatching. |
| The same happens to a stateless call. | Do not dispatch through the alias. Continue with the other candidates and return `catalog_unavailable` only if none remains. |
| Codex lists a model as hidden. Request it through Auto and `WithModel`. | Neither ever selects it. |
| Request the hidden model through `WithRawModel`, without and then with host permission for it. | Return `no_eligible_route` without permission. Dispatch once with it. |
| List the catalog as a subject the host allows to use that hidden model, then as another subject. | Only the first subject sees it, marked hidden and with a raw key. |
| A complete live response omits an earlier model. | Remove it immediately for this login only. A stale copy or static fallback cannot resurrect a model explicitly removed from a valid list. |
| Replace the login under the same ID, delete and recreate it, or switch binary version while a refresh is in flight. | The prior list becomes ineligible immediately. Schedule fresh discovery. A late response cannot publish under the new identity. |
| A CLI refreshes an OAuth token without changing the login. | Preserve the model list and its original freshness clock across the credential revision change. |

### Unreliable discovery and cache failures

| When | Then |
| --- | --- |
| A probe times out, exits unsuccessfully, sends malformed or duplicate records, exceeds a bound (by default 60 seconds, 2 MiB of output or 20 pages), loops a cursor or fails partway through pagination. | Stop and reap the process. Record a safe error class. Never replace the last complete snapshot with a partial list. Treat an unexplained empty response as failure, not proof that every model disappeared. |
| A successful process actually returned a cached or bundled list, or its source cannot be established. | Label it `cached`, `bundled` or `unknown`, not `live`. It may inform diagnostics, not establish new entitlement, retire a model or extend the last trusted success. |
| A live success at time zero is followed by repeated failures. Read at 71 hours 59 minutes. | Use the snapshot, visibly marked stale, with all current checks. A snapshot is stale once its refresh interval (24 hours by default) has passed without a newer live success. |
| Read the same snapshot at 72 hours. | It has expired. A host-configured lifetime changes the cutoff; failures never move its origin. |
| A probe succeeds on a CLI version with no recorded live signal: a Claude list identical to the signed-out one, or a Codex list whose origin no recorded signal establishes. | Label it `unknown`; that provider follows the next row. A version with a recorded signal may produce `live`. Evidence never carries over to another version. |
| No trusted list exists or it has expired, including on first login or when discovery is unsupported. | Default: `catalog_unavailable` for that route. An unrelated valid provider remains usable for Auto. |
| In the same situation, the host has explicitly opted in to a static list. | Permit only a separately verified list, marked static and limited to the same authorized scope. Once a login has had a complete live list, the static list may offer only models that were on the latest one. |
| Restart the memory and file cache implementations; run the same contract against a custom store. | Memory starts empty. Persistent implementations retain the complete snapshot and original times. A corrupt record or failed write cannot produce a newer success or broaden access. |
| Enable the static list with a memory-only cache. | Refuse the configuration. |
| With a persistent cache, a complete live list drops a model that the static list names. Restart, make discovery unavailable and let the live list expire. | The dropped model stays unavailable. |
| A complete live list confirms that a login has no models at all. Let it expire, restart, make discovery unavailable and enable the static list. | The static list offers nothing to that login. A confirmed empty list is not the same as never having had one. |
| A login has signed in but no complete live list has ever arrived. | The static list may offer all its models, within the same authorized scope. |
| The cache record for a login is missing or corrupt. | Refuse the static list for that login until a complete live list or a new sign-in. |
| A refresh loses a race to a newer complete snapshot. | Keep the newer list and its timestamp. No partial replacement and no cross-account invalidation. |

### Viewing quota on demand

`Quota` is a separate Go function for one login. Routing never calls it.

| When | Then |
| --- | --- |
| Call `Quota` for a login whose CLI version has a recorded quota reading that runs no model. | Return each limit the CLI reports with its percentage used, reset time and scope (whole login or one model), plus the time of reading. A value the CLI omits is unknown, not zero. |
| Call it for a CLI or version without that evidence, such as Claude today. | Return `unsupported_capability` without starting a process. |
| Call it for a login that is running a job, then for one that is uncertain. | Return `busy`, then `login_unavailable`. Never use a login file beside another process. |
| Call it as a subject who may not see that login's account details. | Return `not_found` if the subject may not know about the login, otherwise `forbidden`. |
| The reading times out, or its output cannot be parsed. | Return `timeout` or `cli_failed`, with the same limits as a discovery probe. Save any refreshed login files first. |
| `Quota` reports a limit as 100% used. Then call `Ask`. | Routing is unchanged: no cooldown was set and that login can still be tried. |
| Run `Ask`, `Run`, a conversation and scheduled refresh without calling `Quota`. | No quota reading is started. |

### Credential safety

| When | Then |
| --- | --- |
| Race discovery, login check, summarization and a run on one rotating file login across two workers. | At most one process has those credentials at a time. The next owner reads the saved revision. An independent login remains usable. |
| A probe changes approved credential files and then fails to parse its model list. | Persist refreshed credentials under the lease before release even though the catalog refresh failed. Do not copy unapproved files or raw diagnostics. |
| During a Codex app-server probe the server asks the client for refreshed ChatGPT tokens. | Supply no tokens. Fail the request or end the probe within its time bound, reap the process and record a safe error class. Treat it as suspected auth: keep the last snapshot and do not quarantine the login on this signal alone. |
| A stale worker reports invalid auth or tries to save after a newer replacement or refresh. | Refuse stale mutation. The newer login remains usable, and the stale worker cannot publish a snapshot. |
| Lease renewal fails, credential persistence fails or a child cannot be stopped reliably. | Stop dispatch and publication; do not retry. Mark a file login *uncertain*: nobody can lease it until recovery succeeds. Report the ownership or persistence failure without leaking credentials. |
| Kill a worker while its CLI keeps running on a file login. After the lease expires, let a second worker ask for that login. | The expired, unreleased lease makes the login uncertain, so the second worker does not get it. It uses another eligible login or returns `login_unavailable`. |
| Repeat with an API-key login. | The login is available again, as today. |
| Recover an uncertain login while the old process is still running. | Stop the old process and confirm that it is gone before doing anything else. |
| Recover an uncertain login whose old process is gone and whose private login files survive. | Save any changed files against the recorded revision. Make the login usable only after a login check passes that is known to detect an already used refresh token. |
| Repeat for a CLI without such a login check. | The login stays uncertain until someone signs in again. |
| The machine that ran an uncertain login is unreachable, and an administrator confirms that the old process is gone. | That confirmation replaces only the process check. The login files the CLI last used cannot be read, so its token state is unknown and the login stays uncertain until someone signs in again. The stored files are not tried. |
| An administrator tries to mark an uncertain login usable directly. | Refuse. No role can skip saving the login files and the login check. |
| Two workers start recovery at once, or the recovering worker dies. | One recovers; the other does nothing. After a crash the login is still uncertain and recovery can start again. |

## Preferences and authority

| When | Then |
| --- | --- |
| Configure six different defaults and remove the highest remaining one in turn. | Resolve request → conversation → personal → administrator → host → library. Expose the effective source. Account access, binding, mandatory policy and locks always win. |
| Set a host tier default effort of high and an administrator model default effort of low for the same model. Then move both to the host layer. | The administrator layer wins because it is higher. Within one layer the model default beats the tier default. |
| A personal default says Claude, medium `spring`, high effort; the request requires high quality. | Drop `spring` only. Retain Claude and high effort when compatible. Do not discard the whole layer or turn a hard restriction into a preference. |
| Edit administrator settings with writes disabled, then enable writes and try as a non-administrator and as an authorized administrator. | Default is read-only. Only the last write succeeds. No editor can change the host's security limits or verification evidence. |
| Override only provider order and then change the host's other defaults. Reset the override. | Unchanged fields follow the host immediately on the next plan. Reset reveals the host order. Explicit false is not treated as a missing value. No write changes the original host configuration. |
| Set an option for one request with personal storage off. | Nothing is saved. |
| Enable saved preferences for two subjects. | By default only preferred provider, canonical model, tier and canonical effort can be saved, separately for each subject. No client can choose another subject's scope. |
| Try to save a raw model or raw effort as a preference. | Refuse unless the host allows those fields. |
| Try to save provider fallback order, tier or effort fallback or automatic migration, then grant exactly one of those fields. | Refuse all by default. Only the newly permitted field may change, within host limits. Saving a preference cannot grant workspace access or override a strict pin. |
| Two editors update the same revision. | One update wins; the stale editor gets a conflict and can reload. |
| Submit an invalid mixed patch, or let the store fail during a write. | Nothing changes. |
| Let the policy store fail during a read. | Never silently substitute a more permissive policy. |
| Restart a client with each policy store. | Memory resets; the file store restores scoped overrides; custom implementations obey the same revision contract. |
| Exercise a request during a preference update, then revoke a permission after planning. | The request sees one complete preference revision. The revoked permission stops dispatch. |

## Jobs and conversations

| When | Then |
| --- | --- |
| Run a workspace task without specifying a CLI. The preferred provider cannot meet the required permissions or streaming capability. | Choose another permitted route before launch. Read-only work cannot write the source. If isolation cannot be enforced, start nothing. |
| A started job edits a file and then fails before any event or output. | Report failure with one launch. Do not replay on another account, CLI or model, even for quota or auth. |
| Enable routed conversations on a store without the routing extension. | Refuse that configuration explicitly. The extension is not required to use text or isolated jobs alone. |
| Create a conversation using Auto, restart before first send and again after a successful turn. | Persist the chosen resumable route at creation without an idle lease. Bind the first login before dispatch. Reload the same route, login generation and private session after restart. |
| The bound login becomes busy or ineligible. | Strict binding by default: no silent substitution. A missing native session is not permission to start over. |
| Ask for a move to a different eligible login of the same provider. | It needs host permission **and** a recorded check that a session resumes on another login for that CLI version. Only confirmed quota exhaustion, confirmed broken auth or a new sign-in under the same ID triggers it. |
| Permission, evidence and one of those triggers are present, and another eligible login (possibly the new generation of the same account) is free. | On the next send, copy only the files the adapter declares as that conversation's session state into the new login's private state, never login files. Resume there. |
| An otherwise permitted session file contains a login secret, for example because the agent printed its login file. | Refuse the move before the destination process starts, with `transfer_refused`. Delete the new copy, keep the old binding and copy, and never edit a session file to make it pass. |
| A session file cannot be read completely, for example because its format is unknown, compressed or encrypted. | Refuse the move in the same way. |
| A move was refused for its content and automatic provider switching is enabled. | That login does not count as a usable alternative for this conversation, so the automatic switch may proceed with its own filtered transfer. Otherwise the conversation waits for the bound login or a manual switch. |
| The CLI confirms the expected session on the new login. | Save the new login generation on the binding immediately. Leave the old copy unchanged until that save succeeds, then delete it. |
| With moves allowed, the bound login is only busy, or fails with suspected auth, a timeout or an unknown error. | No move. A busy login waits under the normal grace period, then reports `busy`; other failures are reported as they are. |
| The bound login is disabled, then re-enabled. | Report `login_unavailable` while it is disabled, then continue on the same login. |
| The bound login is uncertain, then recovered. | Report `login_unavailable` until recovery succeeds, then continue on the same login. |
| The bound login is deleted. | Stop with `login_unavailable`. Only a manual provider switch continues the conversation. |
| The bound login's catalog expires or becomes `unknown`. | Report `catalog_unavailable` and keep the binding. Expiry is not quota or auth, so it triggers no move. |
| The worker crashes during a move before the destination process starts. | The old binding and old copy survive. Delete the new copy. The conversation can continue. |
| The worker crashes after the destination process starts but before the binding is saved. | The old binding and old copy survive, and the conversation can continue from them at once. Record the turn as interrupted and never resend it. Delete the new copy only after the destination login has been recovered or signed in again. |
| In that crash, the CLI had already rotated its token and written it into the session directory, but nothing had saved it. | Recovery saves the new token before anything deletes the directory. Afterwards the destination login is usable and its new token is the stored one. |
| The destination login cannot be recovered. | Keep the new copy private and undeleted until someone signs in to that login again, then delete it. |
| The worker crashes after the binding is saved. | The new binding and new copy survive. Record an unfinished turn as interrupted and never resend it. The conversation can continue. |
| Continue a conversation whose turn was interrupted before the binding was saved. | The next message resumes from the old copy. History shows the interrupted turn and says that the CLI may not remember it, although its file changes may remain. |
| Deleting the old copy fails after the new binding commits. | The turn still succeeds. The old copy is unreachable from the binding; `janitor` retries the deletion. |
| The copy fails partway, or the first resume on the new login does not confirm the session. | Keep the old binding and old copy, and delete the new copy. Do not resend a started turn. Report the failure; never start a fresh session without a transfer. |
| Override model or tier for one turn, then effort independently, and send the next turn without overrides. | Use compatible choices within the same provider for that turn only. Restore defaults on the next. |
| Override a locked field, or request a change that the CLI does not support on resume. | Reject the request without changing the other lock. |
| A complete live refresh retires the bound model. | Stop with `model_unavailable` by default. Only an explicit host replacement on the same provider with verified safe resume may replace it. |
| Change only the model priority. | The conversation keeps its model. |
| Race two sends with different client message IDs. | One turn becomes active; the other send reports `conflict`. Events and history stay in order. |
| Repeat a client message ID. | Return the original turn. |
| Lose the worker after launch. | Recover the abandoned turn as interrupted, never as a new send. |
| Repeat a client message ID after its choice key expired. | Return the original turn without evaluating the key. Duplicates are checked before choice keys. |
| Repeat a client message ID after the caller lost permission to the conversation. | Return `forbidden` without returning the turn. Permission is checked before duplicates. |

## Switching providers

A binding is the saved link between the logical conversation and its current CLI session. A transfer starts a new native session; it is never a cross-provider resume.

| When | Then |
| --- | --- |
| An authorized caller requests a manual switch between turns. | Keep the conversation ID and continuous history. Start clean destination state and show the actual provider/model on each turn. Never copy source session files or a native ID. |
| Exhaust permitted quota or confirm every eligible source login is unusable, in default mode. | Wait for an explicit switch. |
| Repeat in automatic mode, then with a quota-only host rule. | Automatic mode may switch at the next safe boundary for quota or confirmed auth. The narrower rule excludes auth. |
| Repeat in automatic mode with a strict provider pin. | Changing provider still requires explicit permission. |
| Encounter temporary busy, timeout, network error, suspected auth, missing lease, sandbox error or an unknown failure. | None triggers automatic migration. One exhausted account alone is insufficient when an authorized usable source alternative remains. |
| Request a manual switch to a CLI that needs a prompt to open a session, then request a second switch before the next send. | The switch is only *requested* until the next send. The second request replaces the first. |
| Revoke the destination's workspace grant while a switch is only requested. | The next send cancels the switch with `forbidden`; the source binding stays. |
| Request another switch while a transfer is being prepared, then after its destination process has started. | Return `conflict` both times and leave the running transfer alone. |
| A turn runs a tool and then exhausts quota. Request a switch while the turn is active. | Refuse concurrent transfer. Finish that turn as failed and never replay it. Only a new send may execute on the destination. |
| Transfer is enabled and five turns complete. Complete two more and switch. | Create a checkpoint after five completed turns using a separate source-provider text call. Include only the two newer exchanges with it. |
| Change the checkpoint interval, then disable transfer. | The checkpoint follows the new interval. With transfer disabled there are no summary calls. |
| Switch after two completed turns, before a scheduled summary. | Use an on-demand source summary for the two turns, not a third provider. |
| Switch an empty conversation. | Send no context and spend no summary quota. |
| Supply a host summarizer. | Use it instead of the default. |
| A summary completes after the binding changed, or a summary call fails. | Reject the stale result. A failed summary cannot overwrite a good checkpoint or turn a completed message into a failure. |
| Inspect transfer data built from turns with tool output and file excerpts. | Default: a filtered summary and redacted recent messages only. Host opt-in may add permitted tool or file content. |
| Inspect transfer data built from turns with login secrets and native identifiers. | Always exclude the secret values of every login the conversation has used and all its native session IDs, including from summaries. The guarantee covers values that appear verbatim, not a secret that was encoded or reworded. |
| The filter cannot cover one of those values, or fails. | Stop with `transfer_refused`. |
| Put into earlier turns a token that has since rotated, a token of a login the conversation moved away from, and an earlier native session ID. Then switch provider. | None of them reaches the destination. No old credential was kept to achieve this. |
| Delete the source login, then switch provider manually. | The switch works if a checkpoint, another eligible login of the source provider, a host summarizer or permitted recent history can supply the content; otherwise return `summary_unavailable`. |
| Repeat where the deleted login held a secret in a format its adapter does not recognize. | Return `transfer_refused`: nothing can find that secret any more. |
| The source is out of quota with no usable summary, or cannot run a verified text summarizer. | Default: `Send` fails with `summary_unavailable`, the binding is unchanged and nothing reaches the destination. So an automatic switch cannot succeed before the first checkpoint. |
| Repeat with a host summarizer, then with a host policy that allows filtered recent history alone. | Either one lets the switch proceed within the same limits. |
| Offer six uncovered turns or a transfer larger than 8,000 bytes. | Keep at most the latest five whole turns and at most 8,000 UTF-8 bytes including the summary and framing by default. Drop oldest exchanges first. |
| Lower both limits and repeat. | Enforce both configured limits together. |
| The summary alone does not fit the byte limit. | Stop with `transfer_refused`. |
| The transfer is within the byte limit but the destination CLI rejects the input as too long. | Treat it as a failed destination start: keep the source binding and record any started turn without resending it. |
| Request transfer for a workspace not granted to the destination, then grant that provider for that workspace only. | Deny by default before disclosing context or mounting files. The grant permits only that workspace and does not broaden tool, write or network rights. |
| Grant access to the workspace and inspect every destination mount. | The granted source files are accessible but no source login, session, transfer buffer, summary store or private log is reachable through the workspace. |
| Destination initialization fails, returns no usable session confirmation or loses its claim. | Preserve the source binding and history. Never combine an old session ID with a new provider. If a new turn had to start, record its actual outcome without resending it. |
| Crash before or after committing the destination. | Recover one complete binding, old before commit or new after it. Do not double-send context or silently repeat a pending turn. |
| Race two switches, one of them from a stale worker. | One complete binding results. The stale worker cannot overwrite it. |

## Interface parity and isolation

| When | Then |
| --- | --- |
| Repeat the three prompt examples, a permitted raw effort, a strict refusal, model listing, refresh, switch and policy edit through Go, terminal, HTTP and browser using the same identity and state. | Observe the same decisions, permitted actions, reasons and effective settings. |
| Open the web UI with no saved choice, then with stale, empty, denied and failed model lists. | Offer Auto without a preselected vendor. Show each state rather than silently changing choices. |
| Use a keyboard to select a tier, change an allowed effort, reset a preference and handle a conflicting edit. | Labeled controls are reachable, restrictions explained, errors announced and the conflicting draft retained for review. The browser does not compute a replacement route. |
| Submit forged execution fields, another account's refresh, a disallowed origin, a missing identity or a revoked conversation permission. | Reject before execution or disclosure. Enforce existing request, rate and stream limits. |
| With a new message, submit a choice key after 15 minutes, after the catalog or policy revision it was issued against changes, or under another subject. | Return `choice_expired` before planning; the client fetches fresh choices. |
| Send a valid `profile` with a selection, then a profile of another provider. | The valid profile acts as one more constraint resolved with the selection. The other returns `selection_conflict`. |
| Send a profile that is not tool-free on `POST /ask`. | Return `unsupported_capability`. |
| Trigger each error kind below on every interface listed for it under *Returned directly*. | The call itself returns the error and no turn is created. Go returns the kind, HTTP the status and the terminal the exit code in the table. The terminal exits 0 on success. |
| Trigger each kind marked *Turn failure* after a conversation turn was accepted. | HTTP has already answered 202. The turn's failure event and the Go turn carry the same kind and safe reason. `conversation send` waits for the turn and exits with the table's code. |
| Look for a combination that the table does not list, such as an expired choice key in the terminal. | It cannot occur and needs no test. |
| Inspect results, errors, logs, exported events, browser traffic and cache files after a failed probe and a successful transfer. | No credentials, native session IDs or raw diagnostics. No prompts, answers or summaries in routing logs. Authorized history stays readable; ordinary route metadata reveals no private account identifiers. |

### Error kinds

Proposed mapping. An exit code of 2 means the request is wrong whatever the server's state; 1 means it was well formed but could not be served. *Returned directly* lists the interfaces where a call itself can fail with the kind: `Ask`, `Run`, an administrative call, or a conversation call before its turn is accepted. *Turn failure* says whether the kind can also end a turn that was already accepted; those reach all three interfaces.

| Error kind | When | HTTP | Terminal exit | Returned directly | Turn failure |
| --- | --- | --- | --- | --- | --- |
| `invalid_request` | Malformed or incomplete input | 400 | 2 | All | No |
| `selection_conflict` | Contradictory choices | 422 | 2 | All | No |
| `choice_expired` | Stale or foreign choice key | 409 | Not used; the terminal sends names, not keys | HTTP | No |
| `unauthenticated` | No resolved identity | 401 | 1 | All | No |
| `forbidden` | Identity lacks permission, or it was revoked before launch | 403 | 1 | All | Yes |
| `not_found` | Unknown conversation, turn or account, or one the caller may not know about | 404 | 1 | All | No |
| `rate_limited` | The host's request, turn or stream limit was reached | 429 | Not used; the terminal sends one request at a time | Go, HTTP | No |
| `no_eligible_route` | Unknown, unreviewed or inaccessible model; the same answer whether it exists or not | 404 | 1 | All | No |
| `unsupported_capability`, `unsupported_effort` | No route offers the required feature or effort | 422 | 1 | All | No |
| `model_unavailable` | The bound model, or every model the request allows, can no longer be served | 409 | 1 | All | Yes |
| `login_unavailable` | The bound login is disabled, deleted or uncertain, or every matching login is | 409 | 1 | All | Yes |
| `conflict` | Stale revision, concurrent send, or a switch requested while a turn or transfer is active | 409 | 1 | All | No |
| `attempts_exhausted` | The dispatch limit was reached while an eligible candidate (login, model and effort) was still untried | 503, without `Retry-After` | 1 | All | No |
| `quota_exhausted` | No eligible candidate is left and at least one is out of quota | 429, with `Retry-After` when known | 1 | All | Yes |
| `busy`, `catalog_unavailable`, `summary_unavailable` | Temporarily unable to serve | 503, with `Retry-After` when known | 1 | All | Yes |
| `transfer_refused` | A provider switch cannot be filtered or its summary does not fit, or a login move found a secret or an unreadable session file | 422 | 1 | All | Yes |
| `auth_failed` | Suspected or confirmed authentication failure | 502 | 1 | All | Yes |
| `cli_failed`, `output_limit` | Network, decoder, sandbox, unknown CLI error or output over the limit | 502 | 1 | All | Yes |
| `timeout` | Deadline reached | 504 | 1 | All | Yes |
| `cancelled` | The caller cancelled | None; the caller has gone | 1 | Go, terminal | Yes |
| `interrupted` | The worker was lost after launch | None; only turns report it | 1 | None | Yes |
| `internal` | Lease, ownership or persistence failure | 500 | 1 | All | Yes |

When routes fail for different reasons and none is left, report the first that applies: `attempts_exhausted`, `busy`, `quota_exhausted`, `auth_failed`, `login_unavailable`, `catalog_unavailable`, `model_unavailable`.

## Release and storage boundaries

| When | Then |
| --- | --- |
| Present a fourth executable, a custom registration, an arbitrary model-service URL or a profile name that resembles a trusted one. | None becomes a provider. Only the three built-in adapters can execute; no direct vendor HTTP or SDK path is used. |
| Collect a live discovery signal on one CLI and tool-free evidence only on another. | The release gate does not pass. |
| Collect both on the same CLI, version and login mode. | The gate passes only when `Ask(ctx, prompt)` with the default configuration and no static model list returns an answer from a real login on that CLI. |
| Verify agent execution on a new version but not discovery or tool-free use. | Only evidenced combinations are usable. An unsupported CLI feature does not block other verified releases. |
| Change the installed version between selection and launch. | The version mismatch stops the call before prompt delivery. |
| Roll back to the previous version. | Use evidence and cache for the restored version only. |
| Grant a tool-free setting in policy without matching verification. | It does not grant a valid text invocation. Reject the call before prompt delivery. |
| Try to reuse a warm process from another version, model or login generation. | Never send a prompt to the mismatched process. |
| Open an old, mixed, unmarked nonempty or unknown-format storage location. | Refuse before writing, migrating, deleting or scheduling cleanup. A new empty location starts without logins or conversation history. |
| Restart against new storage, then roll back using the previous installation and isolated roots. | Matching versions read their own records only. No writer or cleanup job touches the other generation. No compatibility adapter or automatic history conversion is required. |
