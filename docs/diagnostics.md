# From a request ID to its container

Someone reports "I pressed Ask at 10:05 and got an error", with the request ID that the page showed, beside the error or beside the turn that failed. This needs
the logs, which are off until you set them: `aicli.Config.Logger`, `httpapi.Config.Logger`,
`accountapi.Config.Logger` and `wsgorilla.Handler.Logger`. `examples/go-server` sets all four. The examples
below assume JSON records in `aicli.log`.

1. **What was answered.** `grep '"request_id":"<ID>"' aicli.log` gives every record of the request. `http: request` has the
   route, the status and the error `code`.
2. **What was tried.** Each `dispatch: attempt` names the provider, model, `account_id`, the `reason` it failed
   for and its `lease_id`. [routing.md](routing.md#what-was-tried) lists the fields.
3. **What it did to the login.** `account: state` with the same `lease_id`: a cooldown, a quarantine, a login that
   could not be stored. See [accounts.md](accounts.md#records-of-a-logins-state).
4. **How a turn ended.** The record `conversation` with `action=send` has the `outcome`, the `failure`, and `stored`:
   `false` means that the turn or some of its events are not in the store, whatever the outcome says. An
   error record beside it has the cause.
5. **Which container ran it.** The label `aicli.lease` is the `lease_id`:

   ```sh
   docker ps -a --filter label=aicli.lease=<lease_id>
   docker events --since 1h --until 0s --filter label=aicli.lease=<lease_id>
   ```

   A container is removed when its run ends, so `docker ps` finds one only if it still runs or was left
   behind by a crash. `docker events` still has its start, its exit code and an `oom`, but the daemon keeps
   only its latest events (256). The attempt is recorded when it ends; for one that still runs, list
   `docker ps --filter label=aicli.managed` and compare the start times.

A prompt, an answer or CLI output is never in these records. To keep the output of runs, set
`run.Request.LogFilePath`: the file is redacted and has mode `0600`. Put it below the `LogsRoot` of the
[janitor](../README.md#automatic-background-housekeeping--janitor), which deletes old files.
`Result.LogIncomplete` says that the file lacks output, for example because the disk was full.

## Event streams

`stream: closed` is a debug record, one per event stream, with `conversation_id`, `last_seq` (the last event
that was sent), `duration_ms` and the `cause`: `client_gone`, `ended` (the server is stopping, or the caller lost
access), `encode_failed`, or `write_failed`, which is an info record.

## A run of `aicli-run`

`run.json` has a `run_id`. The container's label `aicli.task_id` is `aicli-run-<run_id>`, and warnings on
stderr about the login carry it too. Three fields tell bad output from bad logs:

- `undecodable_lines`: the CLI printed lines that are not in its known format. Look at `stdout.log`: a new
  version may have changed it.
- `overlong_lines`: lines over the limit of 1 MiB were dropped.
- `log_incomplete`: a log or `events.jsonl` lacks output. The run itself is not affected.
