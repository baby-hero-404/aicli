# Tasks: Handing a conversation over

Status: pending approval

Each step starts with a test that fails.

- [ ] History: verbatim first, limit of 64 KiB, summary of the overflow, latest messages without one, unfinished turns, one line for each tool. Verify: `switch_test.go`.
- [ ] `history` at the end of the turn, shown by the page and the terminal. Verify: tests of both.
- [ ] `SwitchLogin` in `conversation` and the client. Verify: tests for every scenario above.
- [ ] The same over HTTP, in the terminal and on the page; shared JSON examples. Verify: tests of each.
- [ ] Declared token formats of Claude and Codex. Verify: tests with made-up logins; a real login only through the stored yes or no, never its content.
- [ ] Effort levels recorded offline for Codex 0.180.0 and Claude Code 2.1.357, then opened. Verify: every level reaches the request, also on resume.
- [ ] Documentation, evidence and migration notes.
- [ ] `make verify`, and a real run in the example server where the logins allow it.
