# Design: Observability and diagnostics

Status: approved on 2026-12-23. See [proposal.md](proposal.md).

## IDs

| Field | Made by | Note |
| --- | --- | --- |
| `request_id` | `transport/httpapi`, `transport/accountapi`, `capture/wsgorilla` | 128 random bits. Returned in `X-Request-ID` and in the error body. |
| `run_id` | `aicli.Client`, once per Ask, Run or turn | One per call, also without HTTP. |
| `attempt` | `internal/dispatch` | 1, 2, … within a `run_id`. A number is enough; it needs no ID of its own. |
| `task_id` | exists (`run.Request.TaskID`) | Finds the container. |
| `account_id`, `conversation_id`, `turn_id` | exist | Keep the names that the records already use. |

The CLI's own session ID is never one of these. It works like a credential for the conversation.

## How the IDs travel

A small package `internal/diag` keeps attributes in a `context.Context`: `With(ctx, attrs...)` adds some, and `Logger(ctx, base)` returns `base` with them. Components keep the logger that their config gives them. There is no global logger and no custom handler that a host would have to install.

Work that outlives a request (a conversation turn, a summary) uses `context.WithoutCancel`, which keeps the attributes. So a turn's records carry the ID of the request that sent the message.

## Records

| Record | Level | Fields besides the IDs |
| --- | --- | --- |
| `http: request` | info; warn for 5xx | method, route pattern, status, error code, duration, attempts |
| `routing: planned` | debug | number of candidates, fallbacks allowed and which settings layer allowed them, kinds that were skipped |
| `dispatch: attempt` | info; warn if it failed | provider, model, CLI version, reason, duration, lease wait, lease ID (the container's label) |
| `dispatch: passed over` | info | provider, reason: its logins were busy, resting or unusable, and no CLI was started on them |
| `account: state` | warn; error if the store failed; info for a stored refresh | cooldown (scope, until), quarantine, uncertain, refreshed login stored or not |
| `account: waited` | info | how long a call waited for a busy login, and whether it got one |
| `login: failed` | error | stage: `ticket`, `seed`, `collect`, `validate`, `store` or `acknowledge` |
| `login: abandoned` | info | the user closed the terminal |
| `stream: closed` | debug; info if a write failed | cause, last sequence, duration |

One record per finished thing, not a started/finished pair. Nothing is logged per token, heartbeat or poll.

The access record uses the route pattern (`r.Pattern`), never the URL: the terminal's login ticket is in a query.

## What a record may hold

Fields come from a fixed set: IDs, names from configuration, kinds, numbers and times. Never in a record: prompts, answers, tool input or output, CLI output, request bodies, headers, environment values, login files, tickets, and the CLI's session ID.

An `err` may be logged only where aicli made its text, or where it comes from a store or the runtime. `Result.Output` never is. `SafeError` always may be.

## Attempts

`dispatch.Route` gains `Attempts []Attempt` with provider, raw model, kind, start and duration. `aicli.Result` copies it without the account, and so do the HTTP answers, a failed one included. `aicli-run` prints it when a call fails.

## Results that say what is missing

- `skipped_lines` stays the sum. Beside it, `undecodable_lines` (the CLI's format may have changed) and `overlong_lines` (a line was longer than the limit).
- `log_incomplete` in `run.json` is true when a log could not be written in full. The run itself does not fail.
- `run.json` gains `run_id`. The other files of a run stay in the same directory.
- The audit record of a turn says how the turn ended and, separately, whether that was stored.

## Retention

`sandbox.RunJanitor` already deletes old files under `LogsRoot`. Runs that use `LogFilePath` should put it there. No second mechanism.
