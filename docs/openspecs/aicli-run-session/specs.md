# Expected Behavior: `aicli-run --session-dir`

Decisions S1–S6 are in [proposal.md](proposal.md). Status: approved (maintainer, 2026-12-09). Phase 1 in progress.

## Scenario: Without the flag nothing changes

**When:** `aicli-run` runs without `--session-dir`.

**Then:** the request has an empty `SessionDir`, `run.json` has no `session_dir`, and every output and exit status is as in `v0.3.2`.

## Scenario: State survives into the next turn

**When:** two runs use the same `--session-dir D`, and the first run's CLI writes a file under its state directory.

**Then:** the request of both runs has `SessionDir == D`; the file is present in the second run's state mount. With `sandboxmock` this is asserted on `Requests()`; with a real container, `codex exec` followed by `codex exec resume <thread_id>` returns an answer instead of `no rollout found`.

## Scenario: The login never stays in the session directory

**When:** a run with `--session-dir D` ends normally, by `SIGINT`, or with a non-zero exit.

**Then:** no file named in the profile's `CredentialFiles` exists under `D`. The other state files remain. `run.json` `wrote_back` and `--write-back` behave as without the flag (the refreshed file is read before removal).

## Scenario: A leftover login from a killed run is removed

**When:** `D/.codex/auth.json` exists before the run (a previous `SIGKILL`).

**Then:** it is removed before the container starts. If it cannot be removed, exit status 2 before any container exists.

## Scenario: Unsafe session directory

**When:** `D` is relative, is a symlink, is a regular file, is not owned by the invoking user, is the workspace, inside it or containing it, or covers HOME.

**Then:** exit status 2 before any container is created; the message names the path and the reason. A missing `D` is created with mode `0700` and is not an error.

## Scenario: Result names the directory

**When:** a run with `--session-dir D` finishes.

**Then:** `run.json` has `"session_dir": "D"`. It never contains the content of any file under `D`.
