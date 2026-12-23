# Specification: Observability and diagnostics

Status: approved on 2026-12-23. See [proposal.md](proposal.md) and [design.md](design.md).

## Requests

| When | Then |
| --- | --- |
| Any endpoint answers. | `X-Request-ID` is set and one access record has the same ID. |
| `POST /ask` fails with `quota_exhausted`. | The error body has `requestId`. The log has the access record and one attempt record per started CLI, all with that ID. |
| Origin or authentication is refused. | One access record with the code. No name of a user who was not authenticated. |
| A client sends `X-Request-ID`. | It is ignored, unless the host supplies the function that reads it. |
| Two requests run at once. | No record of one carries the ID of the other. |
| The web interface gets a 5xx or a routing error. | It shows the sentence as today, and the request ID to pass on. |

## Attempts

| When | Then |
| --- | --- |
| Codex is out of quota and Claude answers. | `Attempts` has both, the first with `quota_exhausted`. |
| Every candidate fails. | `Attempts` is complete, and the terminal prints it. |
| A candidate has no free login within the grace period. | A record says `busy`. It is not an attempt: no CLI was started. |
| A caller reads the result as JSON. | It holds no account ID. |

## Logins

| When | Then |
| --- | --- |
| A finished terminal login cannot be stored. | The client gets the fixed sentence as today. The log has the stage, the account ID and the store's error. |
| A login is cooled down or quarantined after a run. | One record with scope and end time, or with the reason. |
| A refreshed login cannot be stored. | One error record. |

## Files of a run

| When | Then |
| --- | --- |
| The CLI prints a line that the decoder does not know how to read. | `undecodable_lines` counts it. |
| A line is longer than the limit. | `overlong_lines` counts it. |
| The disk is full while a log is written. | The run goes on and `log_incomplete` is true. |

## Privacy

A test sends a prompt with a marker, a login with a marker and a CLI output with a marker through HTTP, routing, pool and runner, once with success and once for every error kind. With the logger at debug level, no marker appears in any record.
