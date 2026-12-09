# Expected Behavior: `aicli-run` and Docker hardening options

Decisions A1–A9 are in [proposal.md](proposal.md). Status: approved (maintainer, 2026-12-09). All scenarios are implemented and documented in docs/aicli-run.md (Phases 1–4).

## Scenario: Hardening is opt-in

**When:** a runtime is created with a zero `docker.Config`.

**Then:** the container's `HostConfig` has no `CapDrop`, no `SecurityOpt` and no `PidsLimit` (identical to today). With `CapDrop: ["ALL"]`, `SecurityOpt: ["no-new-privileges"]`, `PidsLimit: 512`, every container the runtime creates carries them, for `Run` and for the interactive and session paths.

## Scenario: Profile lists its login files

**When:** `profile.Lookup("openai_codex")`.

**Then:** `CredentialFiles` is `[".codex/auth.json"]`. Appending to the returned slice does not change the registry. A profile with no known login file has an empty list.

## Scenario: One turn with the host login

**When:** `aicli-run --profile openai_codex --workspace W --prompt-file P --out O -- exec --json …` and the login file exists.

**Then:** the file is read into memory; the run gets it as a credential file; `O/trace.log` and `O/run.json` exist; the exit status is 0 when `Success` is true and 1 otherwise. HOME is not mounted and no other host file is read.

## Scenario: Missing or unsafe login file

**When:** the login file is missing, is a symlink, or is not a regular file.

**Then:** exit status 2 before any container is created; the message names the path and never prints content.

## Scenario: Arguments after `--`

**When:** the command is given `-- exec resume <id> --json "…"`.

**Then:** the arguments replace the profile's `Args` exactly (with `{prompt_file}` substituted); nothing is appended after them.

## Scenario: Pinned tool version

**When:** `--tool-version codex=0.175.0`.

**Then:** `Request.ToolVersions` carries it and `run.json.tool_versions` records it. A version that is not installed fails the run before it starts (existing `toolchain` behavior); the exit status is 1 and `error` says so.

## Scenario: Credentials never reach the outputs

**When:** a run's login file holds a known marker string.

**Then:** the marker, and every JSON string value of the login file of at least 8 characters, appears in none of `trace.log`, `run.json` or the command's stdout and stderr, even when the value has no recognizable secret shape.

## Scenario: Write-back

**When:** `--write-back` is set and the CLI rewrote the login file.

**Then:** if the host file still equals what was read at the start, it is replaced atomically with the same mode and `run.json.wrote_back` is `"written"`. If the host file changed meanwhile, it is left alone and `wrote_back` is `"skipped: host file changed"`. If the CLI did not refresh the login, `wrote_back` is `"unchanged"`. Without `--write-back` it is `"disabled"` and the host file is never written.

## Scenario: Interrupt

**When:** `SIGINT` or `SIGTERM` arrives during a run.

**Then:** the context is cancelled, the runtime removes the container and the credential staging directory, partial `trace.log` is kept, and the exit status is 1.

## Scenario: Verification needs neither Docker nor network

**When:** `make verify`.

**Then:** the new tests use `sandboxmock` or a fake runtime and temporary directories. Docker-only checks of A1 go in the existing `make test-docker` suite.
