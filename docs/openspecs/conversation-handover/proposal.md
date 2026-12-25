# Proposal: Hand over the real history, change the login on request, change the effort

Status: pending approval (the direction below was agreed in chat on 2026-12-24; this text was not reviewed yet)

**Problem:** A conversation that leaves its provider hands over a one-sentence summary and at most 5 exchanges in 8,000 bytes, even when all of it would fit. If no summary can be had, the switch fails. Nobody can ask to go on under another login of the same provider. Codex and Claude refuse another reasoning effort in an open conversation, although both can do it.
**Proposal:** Send the messages themselves as long as they fit and summarize only what does not. Let a person move a conversation to another login. Record the effort levels of Codex and Claude, so that they can be chosen and changed.
**Decision needed:** approve or reject. No stored data changes its format.

## Already chosen

- The history is the text that aicli stored: what the user wrote and what the assistant answered. The files of a CLI's own session are never copied to another login, and a model's hidden reasoning is never sent (aicli does not store it).
- Another login is used only when a person asks for it. Reaching a limit never causes it. The terms of both vendors restrict working around limits, so the decision stays with the person.
- agy has no separate effort: its models carry it in their names. Choosing another model is the way there.

## Proposed

| Part | Today | Change | Rejected |
| --- | --- | --- | --- |
| What is sent | A summary, always, and the latest 5 exchanges | Every message, word for word, while it fits. No model is called for that. | Always summarizing: it costs a call and loses detail. |
| Limit | 8,000 bytes, 5 exchanges | 64 KiB (about 16,000 tokens), no limit on exchanges. The host can set both. | Counting tokens: it needs a tokenizer for each vendor. |
| Overflow | – | Only the oldest part is summarized, under fixed headings (goal, constraints, progress, decisions, next steps, context). The latest messages stay word for word. | Summarizing everything once it is too long. |
| No summary possible | The message fails | The latest messages that fit are sent. The new model and the person are told that older ones are missing. `NeedSummary` brings the failure back for a host that wants it. | Failing by default: with agy it blocks every long conversation. |
| Unfinished turns | Left out | Sent too, marked as not finished: a limit usually ends a turn halfway, and its question would be lost. | Leaving them out. |
| Tools | Name and up to 4 KiB of result, if the host allows it | One short line for each use, still only if the host allows it | Full results: they quote files. |
| Summaries ahead of time | After every 5 turns | Only once the messages no longer fit | A fixed interval: most conversations never leave their provider. |
| Another login | Impossible | `SwitchLogin` in Go, `--login` in the terminal, `{"anotherLogin": true}` over HTTP, a button on the page. It starts a new session with the history above. A page never learns which logins exist. | Showing account names to the page. |
| Refreshed logins | A switch is refused once the CLI refreshed its token, because the old one cannot be recognized in the text any more | The adapters of all three CLIs declare what their tokens look like, so an old one is found and removed. A login with anything unknown in it is refused as today. | Dropping the check. |
| Effort | "Not recorded" for Codex and Claude | The levels low to max are recorded, and an open conversation may change them | – |

This replaces three earlier choices of [prompt routing](../prompt-routing/proposal.md): 8,000 bytes, a summary every five turns, and failing without a summary.

## Costs and risks

- **A switch costs more tokens.** Up to 64 KiB go to the new model once, instead of 8,000 bytes. After that its own session holds them.
- **More text leaves for the other provider.** The host's `Grant` is still asked twice, and every known secret and session ID is removed first.
- **The names of public Go fields change.** `Transfer.Every` and `RecentOnly` go away. The migration notes say what to do.

## Details

Expected behavior: [specs.md](specs.md). Work order and checks: [tasks.md](tasks.md). Research: [report on resuming across accounts](../../reports/2026-12-24-cli-cross-account-resume.md).
