# Proposal: `aicli-run` and Docker hardening options

Status: **approved** (maintainer, 2026-12-09). Phases 1–3 approved; Phase 4 (documentation) done, awaiting review. The change is not committed.

## Problem

A host program that wants to run one headless CLI turn from a shell or a script has to write Go: `cmd/` only has `aicli-tools`. Two small pieces are also missing from the library:

- `sandbox/docker` creates containers with network, memory, CPU and mounts only. There is no way to drop Linux capabilities, set `no-new-privileges` or cap the number of processes.
- `profile.Profile` says where a CLI keeps its state (`StateDirs`) but not which files inside it are the login, so a caller that wants to reuse a host login must hard-code the paths.

## Goal

1. `sandbox/docker.Config` can harden containers (opt-in).
2. `profile.Profile` lists the login files of a CLI.
3. A command, `aicli-run`, runs one turn of a profile in a container with the host's login injected, and leaves a raw trace and a small machine-readable result.

## Non-goals

- No change to existing behavior: every new option defaults to "as before".
- No new profile and no change to existing `Args` of any profile.
- No support for a CLI whose login is not a plain file (agy keeps its login in the system keyring on some hosts). Only `openai_codex` gets `CredentialFiles` now.
- No session pool, no multi-turn driver, no HTTP. One process, one turn.
- No reference to any host application, database, user or tenant model (CLAUDE.md).

## Decisions

| ID | Decision | Reason |
| --- | --- | --- |
| A1 | `docker.Config` gains `CapDrop []string`, `SecurityOpt []string`, `PidsLimit int64`. Zero values leave `HostConfig` as today. Applied to every container the runtime creates (`Run` and the interactive/session paths: `docker.go` builds `HostConfig` in two places). | Smallest change that lets a caller sandbox harder; no default flips. |
| A2 | `profile.Profile` gains `CredentialFiles []string`: paths relative to HOME, each a regular file that holds the login. Set for `openai_codex`: `.codex/auth.json`. `Lookup` copies the slice like the other slices. | The caller should not guess paths. Verified on a real host by listing file names only (2026-12-09). |
| A3 | `cmd/aicli-run` reads exactly the profile's `CredentialFiles` from the invoking user's HOME into memory and passes them as `run.Request.CredentialFiles`. It refuses a path that is not a regular file or is a symlink. No other host file is read; HOME is never mounted (`sandbox.ValidateRequest` keeps rejecting it). | CLAUDE.md: never mount anything from HOME. Reading named files in the command, not in the library, keeps `run` free of host-HOME access. |
| A4 | Everything after `--` becomes `run.Request.Args` (with `{prompt_file}` substitution), replacing the profile's `Args`. It is **not** put in `ExtraArgs`. `run.Request.Profile` is still set. Consequence: `registryRun` returns "" when `Args` differ from the profile's, so the sandbox request loses the profile label; this does not affect `sandbox/docker`. No `--resume` flag in this step: `profile.ResumeArgs` has no `openai_codex` case and Codex resumes with a subcommand placed before the prompt, so the caller writes it into the arguments. | Verified in `profile.ResumeArgs` and `run.Runner.Run` (`Args`, then `ResumeArgs`, then `ExtraArgs`). |
| A5 | The command always runs with `CapDrop=["ALL"]`, `SecurityOpt=["no-new-privileges"]` and `PidsLimit` 512 (`--pids-limit`). Network is the runtime default (egress on, the CLI must reach its model). | A one-shot untrusted-ish run should be hardened by default; callers of the library keep the old defaults. |
| A6 | Tool versions: the runtime is wrapped with `toolchain.WrapDefault`. `--tool-version tool=version` (repeatable) fills `Request.ToolVersions`; without it the tool's `current` is used. The result records the versions actually requested. | Lets a caller pin a batch to one version although `current` may move. |
| A7 | Output directory `--out`: `trace.log` (the redacted combined stdout and stderr, `Result.Output`, written as received) and `run.json`. `run.json` has: `profile`, `command` (redacted), `exit_code`, `success`, `error`, `quota_exceeded`, `auth_invalid`, `auth_invalid_confirmed`, `idle_timeout`, `loop_killed`, `awaiting_input`, `duration_ms`, `tool_versions`, `credential_files` (names only), `wrote_back`, `aicli_commit` (from `debug.ReadBuildInfo`, with `modified`). Never any credential content. Exit status: 0 success; 1 the run happened but `Success` is false; 2 usage or pre-flight error (missing login file, bad flag), before any container is created. | Stable contract for scripts; names only for secrets. |
| A8 | `--write-back` (off by default): after the run, for each credential file the CLI rewrote (`Result.UpdatedCredentialFiles`), replace the host file atomically (temp file in the same directory, same mode, `rename`) **only if** the host file is byte-identical to what was read at the start. Otherwise skip it and record `wrote_back: "skipped: host file changed"`. | Keeps a refreshed token valid on the host without clobbering a concurrent refresh by the host's own CLI. |
| A9 | The command cancels the run on `SIGINT` and `SIGTERM` (`signal.NotifyContext`) so the runtime's deferred cleanup (container removal, credential staging directory removal) runs. `SIGKILL` cannot be handled; `sandbox/docker` stages credentials under `os.MkdirTemp("", "aicli-cred-*")` (directory `0700`, files `0666`), so a caller should point `TMPDIR` at a private directory. Document this. | `docker.go` removes the staging directory with `defer os.RemoveAll`. |

## Open questions (answered in Phase 3, 2026-12-09)

1. **Does `run.Runner` redact the credential contents it was given?** No. `run.RedactSecrets` is shape-based only (JWT-like strings, `sk-…` keys, `"refresh_token": "…"` pairs). A value without such a shape, such as an account id or a non-JWT token, passes through. Decision: `aicli-run` also removes the exact values of the login files from every output (the whole file content, and every JSON string value of at least 8 characters), then applies `RedactSecrets`. A7 stands with that post-filter.
2. **Does `sandboxmock` suffice?** Yes, without changes: `Requests()` shows the `CommandRequest` (credential files, tool versions, command, mounts), `Results[i].UpdatedCredentialFiles` simulates a refreshed login, and `OnRun` simulates a runtime streaming to `LogFilePath`.

## Notes from implementation

- **Trace under interruption (A7, A9).** The command points `Request.LogFilePath` at a raw file in the output directory (mode `0600`); the runtime streams the combined output there while the run is going, so a killed or interrupted run still leaves output. After the run the raw file is scrubbed into `trace.log` and deleted. If the runtime wrote nothing, `Result.Output` is used. If `aicli-run` itself is `SIGKILL`ed, the unscrubbed `.trace.raw` stays in the `0700` output directory.
- **`wrote_back` is a string** with the values `disabled` (flag off), `unchanged` (the CLI did not refresh the login), `written`, `skipped: host file changed`, `failed`.
- **Prompt on stdin.** The prompt is fed with `< prompt.md` unless an argument contains `{prompt_file}`. `run.Runner` still creates `<workspace>/.aicli/prompt.md` for the run and removes it afterwards, so the CLI can see that file while it runs.
- **Toolchain root.** `toolchain.WrapDefault` creates `~/.aicli/tools/.staging` if it does not exist (the root `aicli-tools setup` uses).
- **End-to-end check without a model.** With a fake HOME holding a fake login file, `aicli-run … --image aicli/base:latest -- --version` ran `codex --version` in a real container: exit 0, `trace.log` and `run.json` written, credential staging directory under `TMPDIR` empty afterwards, no container left, workspace clean, fake login file untouched.
