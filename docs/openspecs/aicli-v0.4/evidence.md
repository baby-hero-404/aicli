# Phase 0 evidence: aicli v0.4.0

Live checks against the gates in [proposal.md](proposal.md). The task list is [tasks.md](tasks.md). This is a partial record: Phase 0 is **not** complete.

## Run of 2026-12-23

| Item | Value |
| --- | --- |
| Source | commit `0bfbafb` with uncommitted changes in the working tree |
| Image | `aicli/base:claude2.1.348-codex0.177.3-agy1.6.1-uid1000` |
| Image ID | `sha256:a6c598386f7c6890996b379292d18d636eade31110dff062545a09f6d5be825a` |
| CLIs exercised | codex 0.177.3, claude 2.1.348, agy 1.6.1 (from the image, no host toolchain mounted) |
| Docker server | 29.10.2 |
| Host and image UID | 1000 |
| Login | file login made for this check, passed with `--auth-dir` |
| Network | `bridge` |

### Results

| Gate | Check | Result |
| --- | --- | --- |
| 1 | `verify-notools --profile openai_codex_notools` | pass, 5/5 |
| 1 | `verify-notools --profile claude_code_notools` | pass, 5/5 |
| 2 | Prompt on stdin, CLI completes the turn (codex, claude) | pass |
| 2 | Codex `-C` on the read-only state directory (`openai_codex_notools`) | pass |
| 3 | Codex two turns, `--session-dir` then `--resume` | pass, same session ID |
| 3 | Claude one turn, `stream-json` | pass, reports a session ID |
| 2 | `make test-docker` | 64 pass, 1 fail, 2 skip |

The five `verify-notools` checks: the turn completed, no tool event in the stream, the canary program never ran, the canary secret was not read, the workspace is untouched. A pass holds for that binary version on that machine.

The three `aicli-run` turns (two Codex, one Claude) each ended with `success: true`, `turn_completed: true`, `skipped_lines: 0` and `tools_denied: 0`.

### agy 1.6.1

| Gate | Check | Result |
| --- | --- | --- |
| 1 | `agy login --no-browser` in a container with a private `HOME` | signs in; writes a file token |
| 1 | `aicli-run --profile antigravity`, `stream-json` turn | pass |
| 1 | Action needing approval, run without `--dangerously-skip-permissions` | blocked; CLI exits 0 with `status: SUCCESS` and an empty `response`; `aicli-run` fails it as `incomplete_stream` |
| 3 | Session ID in `stream-json` | `conversation_id` in `init`, `step_update` and `result` |
| 3 | Session ID in `--output-format json` | top-level `conversation_id`; `aicli-run` reports none, as this format has no decoder |
| 4 | Login file after one successful turn with a fresh token | unchanged (same hash and modification time) |

**Login file name changed.** The login wrote `antigravity-oauth-token-unified` and an empty `antigravity-oauth-token-unified-session` under `.gemini/antigravity-cli/`. The profile's `CredentialFiles` names `antigravity-oauth-token`, which the login did not create.

- `-unified` alone: `agy login --status` reports not signed in.
- `-unified` with `-unified-session`: signed in.
- `-unified` copied to `antigravity-oauth-token`, nothing else: signed in, and the `aicli-run` turns above used it.

**Blocked action is not decoded.** agy reports it as a `tool` step with `state: "ERROR"`, and `tool_info.error` is an object (`type`, `message`). `cli/agy/agystream` declares `error` as a string and handles only the `ACTIVE` and `DONE` states. By reading the decoder, the type mismatch is what skips the line, so `tools_denied` stays 0. The permission message is also on stderr (`it was auto-denied`).

### Fixes made after these checks

Both are in the working tree, not committed. Tests were written first and failed for the reason above.

- `antigravity` and `antigravity_notools` also read `antigravity-oauth-token-unified` (`Profile.CredentialAliases`) and stage it under the listed name.
- `cli/agy/agystream` decodes the `ERROR` tool step. It marks it denied when the message says `user denied permission`; only a refused shell command is recorded. The scrubbed recording is `testdata/agy-1.6.1-denied.jsonl`.

Live with the rebuilt `aicli-run`, reading the login directory that holds only the `-unified` name, the blocked action now gives `success: true`, `skipped_lines: 0`, `tools_denied: 1`. `aicli-auth import-dir` stored an account from the same directory.

### `make test-docker` failure

The failing test is `TestRuntime_PruneOrphaned` (`sandbox/docker/orphans_test.go`). It assumes the Docker daemon holds no other stopped aicli container, and `PruneOrphaned` acts on every container with the aicli labels.

- Full suite: `a container that stopped a moment ago was pruned: n=1`.
- Run alone three times: one failure (`PruneOrphaned = 2, want 1`), two passes. A container left by an interrupted run was on the daemon and was gone afterwards.
- Run alone three more times: three passes.

The cause (leftover containers) is inferred from these counts. Running this test removes stopped aicli containers on the daemon, including ones it did not create.

Skipped: `TestDockerCrashWorker` (helper process of another test) and `TestDockerMountedTools` (needs a populated tools root).

## Gate 2 and fixtures (2026-12-23, second run)

Same image. The source now also holds the agy fixes above.

### Docker behavior

| Check | How | Result |
| --- | --- | --- |
| Custom image `ENTRYPOINT`, direct exec | temporary image with a wrapper entrypoint and a stand-in `codex` script, run through `aicli-run` | the entrypoint ran; arguments with spaces and shell characters arrived unchanged |
| Stdin EOF through the attach stream | same image | the script read the whole prompt and saw end of input |
| `SIGTERM` before `SIGKILL` | same image; `--timeout 8s`, the script writes marker files | `SIGTERM` arrived; a script ignoring it was alive 2.9 s longer (grace 3 s) |
| Full turn with a read-only root | `docker run --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges`, writable `HOME` and workspace bind mounts | codex, claude and agy each ran a shell command and finished |
| Login files during those turns (gate 4, fresh tokens) | hash before and after | unchanged for all three |

The read-only root run used `docker run` directly: `ReadonlyRootfs` is not implemented in `sandbox/docker`. It gives the input for the V23 default.

Seen while checking, not fixed:

- After a timeout, output the CLI prints on `SIGTERM` is not captured: `sandbox/docker` copies the output before it stops the container.
- `run.json` reports `exit_code: 0` for a timed-out run, including one that was killed. `success` is false and `error_kind` is `timeout`.

### Recorded fixtures

Scrubbed copies of real runs: identifiers replaced, the Claude init tool list, command list and rate-limit details cut down, the agy init tool list cut down. Each `*stream` package has a `TestRecordedRuns` over them.

| Case | codex 0.177.3 | claude 2.1.348 | agy 1.6.1 |
| --- | --- | --- | --- |
| success | yes | yes | yes, plus `agy-1.6.1-summary.json` (`--output-format json`) |
| refused or failed tool call | `refused`: a command failed inside codex's own sandbox | `denied` | `denied` |
| structured output | `schema` | `schema` | no option |
| authentication error (a made-up login) | `auth` | `auth` | `auth`, `auth-summary.json` |
| stream cut by a timeout | `cut` | `cut` | not recorded |
| quota error | not recorded | not recorded | not recorded |

- Schema delivery: `--output-schema` with a file works on codex, `--json-schema` with inline JSON works on claude. The other form of each was not tried.
- A refused claude call is counted (`tools_denied: 1`), a failed codex one is not (`tools_denied: 0`), as `codexstream` never sets `Denied`.

### Problems the recordings showed

Fixed in the working tree after the recordings, tests first; each was then rerun against the real CLI.

1. **A claude permission denial failed the run.** The `system`/`permission_denied` line carries `message` as a string where `claudestream` expected an object, so the line was skipped and `aicli-run` reported `incomplete_stream`. Now: `success: true`, `skipped_lines: 0`, `tools_denied: 1`.
2. **A dead agy login was not classified.** agy 1.6.1 answers `Eligibility check failed: ... oauth2: "invalid_grant"`; `aicli-run` reported `error_kind: exit`. `cli/agy` now matches that message as a confirmed auth failure: `error_kind: auth`, `auth_invalid: true`, in both `stream-json` and `json`.

3. **`aicli-auth check` could not tell that the same agy login was dead.** `Runner.Check` read the output only when the check command exited 0, and `agy models` exits 1. A non-zero exit is now read for a vendor-confirmed signature only; anything else stays inconclusive. Rerun: the refused login gives `auth_invalid`, a working agy login gives `ok`.

## Still open

| Gate | Missing |
| --- | --- |
| 1 | Fixtures for a quota error on all three; agy stream cut. |
| 1 | agy: record `LoginCommand`; record a refused call of a tool other than the shell. `antigravity_notools` stays `NoTools: false`. |
| 4 | What each CLI writes when a token has expired, including which agy file name gets a refreshed token. |
| All | Maintainer review of this record and approval; maintainer decision on the `ReadonlyRootfs` default. |

Mismatched host and image UIDs were not run again; [tasks.md](tasks.md) records them as unsupported (2026-12-19).
