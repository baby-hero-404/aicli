# Tasks: Observability and diagnostics

Status: approved on 2026-12-23. All phases are done. Every task is test first and ends with `make verify`.

## 1. One request, one ID

- [x] `internal/diag` with the context attributes; a test with concurrent requests.
- [x] `httpapi` and `accountapi`: `X-Request-ID`, `requestId` in the error body, access record. Verify: the *Requests* table.
- [x] `web/`: `ApiError.requestId`, shown with server errors. Verify: component tests.
- [x] `conversation`: the records of a turn carry the ID of the request that sent the message.

## 2. Why this route

- [x] `aicli.Config.Logger` and `run_id`; the planning record.
- [x] `dispatch`: attempt records and `Attempts`; `aicli.Result`, the answers of `POST /ask` and `/runs` and `aicli-run`. Verify: the *Attempts* table.
- [x] The privacy test over all layers. Verify: it fails when a record with CLI output is added.

## 3. Logins

- [x] `account.Pool`: `Logger`, lease wait, cooldown, quarantine, stored refresh.
- [x] `wsgorilla.Handler`: `Logger`, and the stage of a failure. Check what `RunWith` errors tell the client today: their text is sent as it is. Verify: the *Logins* table.

## 4. Files, streams, turns

- [x] Split `skipped_lines`; `log_incomplete`; `run_id` in `run.json`. Verify: the *Files of a run* table.
- [x] The stream record in `httpapi`.
- [x] The audit record separates how a turn ended from whether it was stored.
- [x] Documentation: how to go from a request ID to the container.
