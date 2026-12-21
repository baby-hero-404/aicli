# Proposal: Let callers choose a quality level or a model, or just send a prompt
Status: pending approval

**Problem:** A text request can already try a fixed list of models, but callers must work out which ones suit the request, which logins can use them and when it is safe to switch.

**Proposal:** Let callers send a prompt alone or specify what they need. One Go client selects a permitted model for the library, terminal, HTTP API and web interface, using lists gathered from installed command-line tools (CLIs).

**Decision needed:** The maintainer should approve or reject this design as a whole, including the API break and the fresh start for stored data. **Existing logins and conversations will not carry over.** Approval would not certify any CLI feature or authorize live account tests. One question is still open: whether routing reads remaining quota before dispatch (see [Still to decide](#still-to-decide)).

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
- **Count transfer size in bytes.** None of the three CLIs is known to count tokens, so a provider switch counts the transferred text in UTF-8 bytes and treats that as the token limit. The default 8,000-token limit therefore carries about 8,000 bytes, roughly 2,000 to 3,000 words.
- **Keep failing closed when no summary exists.** A summary is written every five turns, and an out-of-quota source cannot write one. So by default an automatic provider switch cannot succeed in a conversation's first four turns: the message fails with `summary_unavailable` and the conversation stays where it was. The host can allow filtered recent history instead.

## Proposed implementation and costs

| Choice for review | Why, and what it costs |
| --- | --- |
| Use one Go client backed by independently usable modules. | Avoid four different selection rules. Reorganizing the whole repository means updating imports, commands, server and browser together, not maintaining two APIs. |
| Refresh model lists outside the request. | Avoid a CLI launch on every prompt. A list may be stale or unavailable; a model appearing on it proves neither remaining quota nor safe tool restrictions. Some requests will stop rather than guess. |
| Move session files between logins of one provider, never between providers. | Within one provider the files are that CLI's own format, and only files the adapter lists as session state move, on versions where the checks found no credentials in them. Between providers the data would reach another vendor, so a switch starts a new session from a summary. |
| Fill in the defaults and contracts the reviews found missing: error codes, probe limits, ordering tie-breaks, choice-key expiry, pending switches and crash recovery. | Each is a proposal in [design](design.md#configuration-and-selection) with a check in [specs](specs.md). They follow existing code where it has a value (5-minute cooldown, 16 attempts, 5-hour job limit). |
| Prepare a separate destination session before changing the saved provider. | Copying session files to another provider could expose secrets. A summary can omit details, cost quota and disclose information to another provider. A workspace needs separate permission even with a filtered summary. |
| Start in new storage locations and refuse old formats. | Avoid converting sensitive records in place. Operators must sign in again and start new conversations. Keep the old installation and data separate for rollback; never delete them automatically. |

## Success and limits

The same prompt can use a sensible default, demand high quality or target one model without changing the calling code beyond its options. The caller can tell which route ran and why a different one was used or refused. Not part of this change: calling a provider's HTTP API or SDK directly, one CLI serving several providers, external CLI plugins or adapter registration, keeping old APIs for compatibility, migrating old accounts and conversations, automatic quality benchmarks, replaying started agent work, and moving credentials, tokens or native session IDs between providers.

**Evidence still needed:** The three CLIs may return different or incomplete lists. Verify each feature on the exact version used and release working combinations independently. An unverified feature stays off, even if another feature of that CLI works. Offline checks on 2026-12-21 in the pinned image found the entry points the probes need (`agy models`, Codex `model/list`, Claude `initialize`), but they prove nothing about accounts, quota cost, token refresh, resume or tool lockdown. Those checks need dedicated test logins and separate permission. Existing tool-lockdown evidence covers Claude 2.1.348 and Codex 0.179.0, not the pinned Codex 0.177.3, and Antigravity failed it.

## Still to decide

**Should routing read remaining quota before dispatch?** Codex app-server can report percent used and reset time (`account/rateLimits/read`), and agy has `agy usage --json`; neither appears to run a model. No equivalent was found for Claude.

| Option | What it costs |
| --- | --- |
| Leave it out (this draft) | Quota is learned only from a failed dispatch. Simpler and no extra CLI launch, but Auto may spend one failed attempt per exhausted login, and a retry time is known only after a failure. |
| Use it where verified | A background read updates cooldowns and retry times for CLIs whose read is proven free of inference cost. Fewer wasted attempts, but a second probe type per CLI with its own checks, and behavior that differs by CLI. |

## Details

- [Caller examples and failure cases](specs.md#three-ways-to-ask) and [conversation transfers](specs.md#switching-providers).
- [Package boundaries](design.md#package-boundaries), [interface contracts](design.md#one-contract-across-four-interfaces) and [storage cutover](design.md#storage-cutover-and-rollback).
- [Evidence needed before enabling a feature](tasks.md#phase-0-verify-the-cli-contracts) and [delivery order](tasks.md#delivery-order).
