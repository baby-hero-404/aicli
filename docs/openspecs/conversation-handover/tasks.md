# Tasks: Handing a conversation over

Status: pending approval

Each step starts with a test that fails.

- [x] History: verbatim first, limit of 64 KiB, summary of the overflow, latest messages without one, unfinished turns, one line for each tool. Verify: `switch_test.go`.
- [x] `history` at the end of the turn, shown by the page and the terminal. Verify: tests of both.
- [x] `SwitchLogin` in `conversation` and the client. Verify: tests for every scenario above.
- [x] The same over HTTP, in the terminal and on the page; shared JSON examples. Verify: tests of each.
- [x] Declared token formats of Claude, Codex and agy. Verify: tests with made-up logins; a real login only through the stored yes or no, never its content.
- [x] Effort levels recorded offline for Codex 0.180.0 and Claude Code 2.1.357, then opened. Verify: every level reaches the request, also on resume.
- [x] Documentation, evidence and migration notes.
- [x] `make verify`, and a real run in the example server where the logins allow it.

## Checked on 2026-12-24

- Each step had a test that failed first, except the effort levels, which are records of the runs below.
- Real run through the example server: one conversation went from Codex to Claude Code to agy and kept what it was told; the effort changed in between. Effort levels and login formats were checked too. See [the evidence](../aicli-v0.4/evidence.md#handing-a-conversation-over-2026-12-24).
- The page: another login asked for, confirmed and used, in the demo.
- Found on the way: a message sent right after a cancelled background summary could fail with `busy`, because the summary still held the login. The message waits for it now.

Not checked with real logins: going on under another login (no CLI had two that worked), a summary, and `history: partial`.

Left as it was: `Client.Ask` still tries another login by itself after a quota limit. That is a separate decision.
