# Proposal: Follow one request from the browser to the CLI

Status: approved by the maintainer on 2026-12-23, with the decisions below. All four phases are built; see [tasks.md](tasks.md).

**Problem.** Someone reports: "I pressed Ask at 10:05 and got a 502." Today nobody can answer which provider, model and login were tried, why the call moved on, or which container ran it:

- `transport/httpapi` logs only errors of kind `internal`. `quota_exhausted`, `auth_failed`, `cli_failed` and `no_eligible_route` leave no record on the server.
- No ID links an HTTP request, its attempts, the leased login and the sandbox run.
- `internal/dispatch` knows why each attempt failed and keeps only the last one.
- `account.Pool` leases, cools down and quarantines logins without a word.
- A login that could not be stored gives the user a fixed sentence and the operator nothing.

**Proposal.** The server gives every request an ID. The ID travels in the context, every record on the way carries it, and an error shows it to the user. Each attempt gets one record with its reason. This uses `log/slog`, which the repository already has. No new dependency.

**Not in this proposal.** Metrics, log shipping, dashboards, and more OpenTelemetry. `sandbox/docker` already opens two spans (`sandbox.docker.run` and `runInteractive`); they stay as they are.

## Already fixed (2026-12-23)

These made existing diagnostics wrong, so they did not wait for this proposal:

- A container that ran out of memory was reported as a stuck loop. It is now `out_of_memory`, with `kill_reason: oom_killed`.
- `run.json` said `exit_code: 0` after a timeout. It now has the real code, or `-1` when it is not known, and a `kill_reason`.
- `run.Request.LogFilePath` stored raw output in a file with mode `0644`. It is now redacted, with mode `0600`.
- A full disk under `LogFilePath` also cut off the output that the caller got. It now costs only the log.
- A call that used up every candidate forgot its last attempt.
- An old `run.json` stayed beside the logs of a new run.

## Decisions

| # | Question | Decision |
| --- | --- | --- |
| 1 | May the caller see the list of attempts (provider, model, reason), or only the operator? | The caller may. The answer already names the route and what was relaxed. Account IDs stay in the log. |
| 2 | Does the library log by default? | No. `Config.Logger` discards by default, as in `httpapi` today. The example server turns it on. |
| 3 | Is a request ID from the client or a proxy accepted? | No, the server makes its own. A host behind a trusted proxy can supply one with a function. |
