# Proposal: Let callers choose a quality level or a model, or just send a prompt
Status: approved (maintainer, 2026-12-22). Live Phase 0 checks still need separate permission.

> **Changed later:** [conversation-handover](../conversation-handover/proposal.md) replaces three choices of this set: the limit of 8,000 bytes and five exchanges, the summary after every five turns, and failing without a summary. Where the two differ, that set describes what the code does.

**Problem:** A text request can already try a fixed list of models, but callers must work out which ones suit the request, which logins can use them and when it is safe to switch.

**Proposal:** Let callers send a prompt alone or specify what they need. One Go client selects a permitted model for the library, terminal, HTTP API and web interface, using lists gathered from installed command-line tools (CLIs).

**Decision:** The maintainer approved this design as a whole on 2026-12-22, including the API break and the fresh start for stored data. **Existing logins and conversations will not carry over.** Approval does not certify any CLI feature or authorize live account tests.

## What the requester chose

- **Three ways to ask.** Send a prompt alone, choose high, medium or low model quality (a *tier*), or specify a provider, model or reasoning effort. Effort controls how much reasoning a model should use, not its quality class.
- **Predictable selection.** Start with providers in the order set by the integrating application (the *host*). Within each, try medium, high, then low for an unqualified prompt. Stick with the first usable provider rather than spreading calls by default. Do not silently relax explicit choices.
- **CLI execution only.** Start with Codex, Claude Code and Antigravity (`agy`), one provider per CLI. New models can qualify under reviewed rules. Adding a CLI requires a change to aicli, not a plug-in.
- **Safe continuation.** A tool may already have edited a file before an error appears. Never repeat a started job or conversation turn. Changing providers keeps the conversation and its history but starts a separate CLI session with limited context. Switching is manual by default.
- **One policy across interfaces.** The host controls access and may enable administrative changes and saved personal choices. Neither can expand the host's permissions.
- **One breaking release.** Reorganize the repository around a main Go client, reusable modules and one package per CLI. Replace the old APIs and start with new storage rather than migrate records. Enable each feature separately on the CLI versions that pass its checks.

### Added after review (2026-12-21)

Two reviews of this spec and offline checks of the pinned CLIs raised these points. The requester chose:

- **Trust a model list only with evidence.** A list counts as live only when the CLI checks find, for that exact CLI version, a signal that the list reflects the signed-in account. Otherwise it is *unknown*: every request to that provider fails closed, including requests that name the provider or model, not only Auto. The host may opt into a verified static list. Today Codex's list has no field saying where it came from, Claude returns the same list when signed out, and agy has no recorded signal, so **the release ships only after at least one CLI has a recorded live signal.** Otherwise the default configuration would route nothing.
- **Store Claude models by concrete ID.** Claude lists moving aliases such as `opus`. aicli keeps the model each alias points to (for example `claude-opus-5-5`) and treats a new target as a new, unclassified model, so a model cannot change silently. If a Claude version accepts only aliases, aicli passes the alias after checking the stored list, which can be up to 72 hours old. After the call it compares the model Claude reports having run: on a mismatch it keeps the answer, reports the model that actually ran and refreshes the list. So one call may run a different model than requested, and the caller can see it.
- **One effort scale.** Callers choose low, medium, high, xhigh or max, in that order. Levels that only one CLI has (agy `none`; Codex `ultra` and `persistent`, which change delegation and time budget) never take part in fallback and need an explicit raw choice that the host allows. That raw choice is available in all four interfaces.
- **Use hidden models only by exact name.** Codex marks some models hidden. They never take part in Auto or shared model names; a caller reaches one only by its exact CLI name, and only when the host allows that model.
- **Move a conversation to another login of the same provider only with evidence.** Strict binding stays the default. With host permission and a recorded check for that CLI version, aicli moves that conversation's session files, never login files, to the other login. The move happens automatically on the next message after confirmed quota exhaustion, a confirmed broken login, or the login being signed in again under the same ID. A busy or disabled login just waits; a deleted login stops the conversation until someone switches provider. The old copy is deleted once the move is committed.
- **Count transfer size in bytes.** None of the three CLIs is known to count tokens, so a provider switch counts the transferred text in UTF-8 bytes. The default limit of 8,000 is therefore 8,000 bytes, roughly 1,300 English words including the summary.
- **Keep failing closed when no summary exists.** A summary is written every five turns, and an out-of-quota source cannot write one. So by default an automatic provider switch cannot succeed in a conversation's first four turns: the message fails with `summary_unavailable` and the conversation stays where it was. The host can allow filtered recent history or supply its own summarizer instead.

### Decided on 2026-12-22

- **Do not read quota before a request.** Routing learns about exhausted quota only from a failed call, so Auto may spend one failed attempt per exhausted login.
- **Offer one function to view quota on demand.** The host calls it for one login when it wants the numbers. It works only for CLIs that can report quota without running a model. Codex and Antigravity look able to; no way was found for Claude, so Claude returns "not supported". The result never changes routing.
- **Keep Claude aliases off by default.** An alias can move to a forbidden or untested model before the call, and reporting it afterwards cannot undo that. This narrows the alias choice of 2026-12-21: if a Claude version accepts only aliases, it stays unused until the host permits that alias by name and tests show that the CLI itself blocks tools whatever the model does. An alias request can never name an effort level.

## Proposed implementation and costs

| Choice | Why, and what it costs |
| --- | --- |
| Use one Go client backed by independently usable modules. | Avoid four different selection rules. Reorganizing the whole repository means updating imports, commands, server and browser together, not maintaining two APIs. |
| Refresh model lists outside the request. | Avoid a CLI launch on every prompt. A list may be stale or unavailable; a model appearing on it proves neither remaining quota nor safe tool restrictions. Some requests will stop rather than guess. |
| Move session files between logins of one provider, never between providers. | Within one provider the files are that CLI's own format, and only files the adapter lists as session state move, and their content is checked for login secrets each time. If a secret is found or a file cannot be read, the move is refused and the conversation stays where it was. Between providers the data would reach another vendor, so a switch starts a new session from a summary. |
| Fill in the defaults and contracts the reviews found missing: error codes, probe limits, ordering tie-breaks, choice-key expiry, pending switches and crash recovery. | Each is a proposal in [design](design.md#configuration-and-selection) with a check in [specs](specs.md). They follow existing code where it has a value (5-minute cooldown, 16 attempts, 5-hour job limit). |
| Prepare a separate destination session before changing the saved provider. | Copying session files to another provider could expose secrets. A summary can omit details, cost quota and disclose information to another provider. A workspace needs separate permission even with a filtered summary. |
| Release only when one CLI can answer a plain prompt from start to finish. | This tightens the live-list condition above: a live list on one CLI and tool-free evidence on another would still answer nothing. **No CLI qualifies today.** Claude and Codex lack a live-list signal, the pinned Codex also lacks tool-free evidence, and Antigravity failed that check. The release waits until one passes. |
| Lock a login after a crash until it is safe to reuse. | Today a crashed worker's login becomes available again after about two minutes, even if its CLI is still running and using the token. Locking avoids a broken login, but one crash can take a login out of service until automatic recovery succeeds or someone signs in again. An administrator can confirm that the old process is gone but cannot skip the login check. |
| Return to the last confirmed session when a login move is cut short. | The conversation can always continue and nothing is sent twice. The CLI may not remember the interrupted turn, although its file changes may remain. |
| Filter old login secrets by their format instead of keeping them. | A switch can still work after a token rotates or the login is deleted. If a login used a secret in an unrecognized format that is no longer stored, the switch is refused. A secret that was encoded or reworded can still pass. |
| Allow a static model list only with a cache that survives restarts. | Otherwise a restart could bring back a model the vendor had withdrawn from that login. |
| Start in new storage locations and refuse old formats. | Avoid converting sensitive records in place. Operators must sign in again and start new conversations. Keep the old installation and data separate for rollback; never delete them automatically. |

## Success and limits

The same prompt can use a sensible default, demand high quality or target one model without changing the calling code beyond its options. The caller can tell which route ran and why a different one was used or refused. Not part of this change: calling a provider's HTTP API or SDK directly, reading quota before a request, terminal, HTTP or web access to the quota function, one CLI serving several providers, external CLI plugins or adapter registration, keeping old APIs for compatibility, migrating old accounts and conversations, automatic quality benchmarks, replaying started agent work, and moving credentials, tokens or native session IDs between providers.

**Evidence still needed:** The three CLIs may return different or incomplete lists. Verify each feature on the exact version used and release working combinations independently. An unverified feature stays off, even if another feature of that CLI works. Offline checks on 2026-12-21 in the pinned image found the entry points the probes need (`agy models`, Codex `model/list`, Claude `initialize`), but they prove nothing about accounts, quota cost, token refresh, resume or tool lockdown. Those checks need dedicated test logins and separate permission. Existing tool-lockdown evidence covers Claude 2.1.348 and Codex 0.179.0, not the pinned Codex 0.177.3, and Antigravity failed it.

## Details

- [Caller examples and failure cases](specs.md#three-ways-to-ask) and [conversation transfers](specs.md#switching-providers).
- [Package boundaries](design.md#package-boundaries), [interface contracts](design.md#one-contract-across-four-interfaces) and [storage cutover](design.md#storage-cutover-and-rollback).
- [Evidence needed before enabling a feature](tasks.md#phase-0-verify-the-cli-contracts) and [delivery order](tasks.md#delivery-order).
