# Proposal: `aicli-run --session-dir` (keep CLI state between turns)

Status: **approved** (maintainer, 2026-12-09). Phase 1 in progress. Nothing is committed or tagged. Extends [aicli-run](../aicli-run/proposal.md) (decisions A1–A9, tag `v0.3.2`).

## Problem

`aicli-run` runs one turn in a fresh container with a clean HOME. A CLI that continues a conversation from its own saved state cannot do it: `codex exec resume <id>` fails with `no rollout found for thread id …`, because `~/.codex/sessions` of the first turn died with its container. Found by the first live smoke test of the evaluation runner (2026-12-09, Codex 0.175.0). A multi-turn session (a skill that asks a question and then receives an answer) cannot run.

The library already supports this: `run.Request.SessionDir` mounts each of the profile's `StateDirs` from a host directory (`run.sessionLayout`). `aicli-run` just does not expose it.

## Goal

`aicli-run --session-dir DIR` keeps the profile's state directories (`~/.codex` for `openai_codex`) in `DIR` across runs, so the second turn can `resume` the first.

## Non-goals

- No change to any default: without the flag, behavior is identical to `v0.3.2`.
- No multi-turn driver and no session id handling: the caller still passes `exec resume <id>` after `--` (A4).
- No change to `run`, `sandbox` or `profile`; only `cmd/aicli-run` and its documentation.
- No sharing of one directory between concurrent runs.

## The security problem this creates

With `SessionDir`, `sandbox/docker` does **not** stage the login in its private temporary directory. It writes `~/.codex/auth.json` straight into the host session directory (directories `0777`, file `0666`) and never deletes it. A naive flag would leave the user's token on disk in the session directory after every turn, readable by any local user, and would copy it into whatever the caller does with that directory. The decisions below close this.

## Decisions

| ID | Decision | Reason |
| --- | --- | --- |
| S1 | New flag `--session-dir DIR`, optional. `DIR` must be an absolute path; it is created `0700` if missing. It must be a directory, not a symlink, and owned by the invoking user. It must not be the workspace, inside it, or a directory that contains it (the sandbox policy already rejects HOME and its ancestors). It may be inside `--out` or anywhere else. Refused with exit status 2 before any container exists. | The agent sees `/workspace`; state placed there would be visible and would change the workspace hash. |
| S2 | `aicli-run` passes `DIR` as `run.Request.SessionDir`. Nothing else about the request changes. Requires a known profile (already true: `--profile` is mandatory). | Uses the existing library path; no new mechanism. |
| S3 | **Credential files never stay in `DIR`.** Before the run, `aicli-run` removes any file named in the profile's `CredentialFiles` from `DIR` (a leftover of a killed earlier run). After the run, in a `defer`, it removes them again. The in-memory copy read for `UpdatedCredentialFiles` and `--write-back` is taken by `sandbox/docker` before this point, so write-back behaves exactly as without the flag. On `SIGKILL` the file can remain; the next run with the same `DIR` removes it (see above), and `DIR` is `0700`. | The login is re-staged from the host on every turn (A3). The persisted state is the conversation, not the token. |
| S4 | The session state is **not scrubbed** and is not part of `trace.log` or `run.json`. It can contain whatever the agent printed, including the login if the agent read it (accepted exception, D4 of the evaluation runner). `run.json` gains `session_dir` (the path) and nothing else; `credential_files` and `wrote_back` keep their meaning. The documentation says: treat `DIR` like the login, never publish or attach it. | Honest about what the directory holds; keeps the scrubber's contract small. |
| S5 | The container's agent user must be able to write `DIR/<state dirs>`. `run.sessionLayout` creates the state directories `0755`, so on a host where the invoking user's UID differs from the image's `agent` UID the CLI cannot write its state. `aicli-run` does not try to fix this. Its documentation states the requirement (build the base image with the host UID/GID, as `make image-base` does), and a run whose CLI cannot write fails visibly instead of being silent. Whether to add a preflight is an open question. | `bootstrap.sh` of the evaluation runner already builds the image with the host's UID and GID. |
| S6 | `--write-back` is unchanged. A refreshed token written by the CLI during turn 1 is not kept in `DIR`; with write-back off the next turn restages the host's file, which may be invalid if the host's token was rotated (evaluation runner D5, measured once: not invalidated). | Keeps one owner of the login: the host file. |

## Open questions (answered 2026-12-09)

1. **Preflight for an unwritable `DIR`?** No: S5 is documented only. A preflight costs one container start per turn.
2. **One `DIR` for different profiles?** Allowed, no check (`sessionLayout` uses each profile's own `StateDirs`).
3. **Tag:** the maintainer tags the result `v0.3.3`; the evaluation runner then updates its `aicli.pin`.
