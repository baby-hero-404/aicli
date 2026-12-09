# Implementation Map: `aicli-run` and Docker hardening options

Status: approved (maintainer, 2026-12-09). Phase 1 approved (maintainer, 2026-12-09). Phase 2 approved (maintainer, 2026-12-09). Phase 3 approved (maintainer, 2026-12-09). Phase 4 done, awaiting the maintainer's review. Each phase stops for the maintainer's approval. No commit or push unless the maintainer asks. Tests are table-driven and run with `-race` (CLAUDE.md).

## Phase 1: `docker.Config` hardening (A1)

- [x] Add `CapDrop`, `SecurityOpt`, `PidsLimit` to `docker.Config` and apply them where `HostConfig` is built (both places in `sandbox/docker/docker.go`, now one helper `Runtime.hostConfig`).
- [x] Unit test `sandbox/docker/hostconfig_test.go`: zero config equals the legacy `HostConfig`, hardening applied, non-positive pids limit unset, slices copied. Docker-only `TestRuntime_Hardening` (run with `AICLI_DOCKER_TESTS=1 AICLI_TEST_IMAGE=aicli/base:latest`): `CapEff` all zero, `NoNewPrivs: 1`, `pids.max` 321.
- [x] `make verify` green (lint, Go tests with `-race`, web checks).

## Phase 2: `profile.CredentialFiles` (A2)

- [x] Add the field; set `.codex/auth.json` for `openai_codex`; copy the slice in `clone` (used by `Lookup` and `List`).
- [x] Tests in `profile/profile_test.go`: values per profile, every path is clean, relative and inside a `StateDirs` entry, copy isolation for `Lookup` and `List`.
- [x] `make verify` green.

## Phase 3: `cmd/aicli-run` (A3–A9)

- [x] Answered open questions 1 and 2 first: `RedactSecrets` is shape-based, so an exact-value post-filter was added; `sandboxmock` needed no change (see proposal.md).
- [x] Flags: `--profile`, `--workspace`, `--prompt-file`, `--out`, `--image`, `--tool-version` (repeatable), `--timeout`, `--idle-timeout`, `--pids-limit`, `--write-back`, and `--` for the CLI arguments.
- [x] Read credential files safely (regular file, no symlink); fail with status 2 before creating a container.
- [x] Run through `run.Runner` with the wrapped runtime; write `trace.log` and `run.json` (A7); signal handling (A9); atomic conditional write-back (A8).
- [x] Tests with a fake runtime: every scenario in [specs.md](specs.md), including the marker-string test.
- [x] `make verify` green; plus a real-Docker run of `codex --version` with a fake HOME (see proposal.md, Notes from implementation).

## Phase 4: Documentation

- [x] `docs/aicli-run.md` (usage, flags, exit statuses, `run.json`, secrets and the `TMPDIR` note of A9, `--write-back`); README package table, `sandbox/docker` row and Commands; `make tools` builds `bin/aicli-run`. `make verify` green.
- [ ] Maintainer reviews; only then change the status above.
