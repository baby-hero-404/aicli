# Implementation Map: `aicli-run --session-dir`

Status: approved (maintainer, 2026-12-09). Phase 1 approved (2026-12-09), Phase 2 approved to start. Each phase stops for the maintainer's approval. No commit, tag or push unless the maintainer asks. Tests are table-driven and run with `-race`.

## Phase 0: Answer before writing code

- [x] Open questions 1 and 2 of [proposal.md](proposal.md) answered (no preflight; reuse allowed). `sandbox/docker` re-read: with a covering session mount the credential is written into the session directory (`docker.go`, `isCovered`), and `UpdatedCredentialFiles` is read back before `Run` returns, so cleanup by the caller afterwards is safe.

## Phase 1: `cmd/aicli-run`

- [x] Flag `--session-dir`; validation of S1 in `cmd/aicli-run/session.go` (absolute, not a symlink, a directory, owned by the invoking user (`session_unix.go`; no check on other platforms), not the workspace, inside it or containing it, also after resolving links); created `0700` when missing; a directory created and then rejected is removed.
- [x] Login files removed from `DIR` before the run and right after it (S3) with `os.Root`, so the removal cannot leave `DIR`; exit status 2 when a leftover cannot be removed, and exit status 1 with a message when the login may still be there after the run.
- [x] `SessionDir` in the request; `session_dir` in `run.json` only when set (S4).
- [x] Tests (`session_test.go`, `sandboxmock` plus a helper that stages the login into the session mount as `sandbox/docker` does): no flag changes nothing; state reaches the next run; the login is absent after success, a failed run, a runtime error and an interrupt while other state stays; write-back still sees a refreshed login; leftover removed before the run; unremovable leftover and failed cleanup; 7 unsafe directories (including a parent link into the workspace); no session content in any output. Mutation checks: disabling the cleanup after the run, and the cleanup before it, each made the matching tests fail. Not tested: the ownership check (needs another user).
- [x] `make verify` green (`go test -race`, 44 tests in `cmd/aicli-run`).
- [x] Real-Docker check with a fake HOME and a fake login, `aicli/base:v0.3.2-uid1000`, `-- --version`: exit 0; `DIR` created `0700`; the CLI wrote its state into `DIR/.codex`; no `auth.json` in `DIR` afterwards; `run.json` has `session_dir`. Not done: a real `codex exec` followed by `codex exec resume` (needs a real login; the evaluation runner's smoke test does it).
- [x] Maintainer approved Phase 1 (2026-12-09).

## Phase 2: Documentation

- [x] `docs/aicli-run.md`: the flag in the table, a section "Continuing a session" (directory rules, S3–S6: the login is removed, the state is not scrubbed, the login is staged again, the UID requirement, profiles), `session_dir` in `run.json`. README `cmd/aicli-run` row. `make verify` green.
- [x] Maintainer reviews, commits and tags (`v0.3.3`).
