# Tasks: CLI provider architecture

Status: pending approval

Each task is test first and ends with `make verify`.

- [x] Refuse duplicate profiles. Verify: `go test ./cli/profileset -run TestMerge`.
- [x] Correct the provider guide: what each feature needs, and both lists of the architecture test.
- [x] Tests read the pinned version from the profile; one test keeps the exact versions and compares profile and Dockerfile. Verify: change one pin locally, and only tests about recorded versions fail; then change it back.
- [x] `aicli.BuiltinProviders()`, used by `cmd/aicli-run` and the example server, whose `-profiles` default follows it. Verify: a test with the exact list, and the unchanged tests of `aicli-run`.
- [x] `cli/archtest` takes the names from `cli/builtin`. Verify: a vendor import from a core package, added for the check, fails the test; then remove it.
- [x] One shared test over all built-in adapters. Verify: it fails for a test adapter that breaks each rule.
- [x] `ToolSpec` describes a manifest download; agy's data moves to `cli/agy`. Verify: tests for each unsafe description, a real `aicli-tools install agy latest`, and the architecture test over `toolchain` finding no CLI name inside a string.
- [x] The display name and the sign-in hosts are in the profile and in `GET /providers`; the page and `readLoginOutput` take them from there. Verify: `TestProvidersTellHowToSignIn`, `web/src/client/login.test.ts`, and the example page.
- [x] Update `docs/cli-toolchain.md`, `docs/cli/adapters.md`, the file table in `docs/cli/new-provider.md`, and the migration notes. Depends on: the tasks above. Verify: every file named in the table exists and still needs the edit.

## Checked on 2026-12-24

- Raising the Codex pin and the Dockerfile in a copy of the project failed four tests, all about recorded versions: `TestBaseImageHasThePinnedAndRecordedVersions`, `TestEvidenceOfTheBaseImage`, `TestJobsOnTheRealRunner` (the row for the base image) and `TestRoutingExampleJSONValid`.
- An import of `cli/claude` from `run` failed `TestOnlyAssemblyImportsVendors`.
- `aicli-tools install agy latest` installed agy 1.6.4 from the declared addresses, with the checksum checked, and the binary reported 1.6.4. Nothing else was run on 1.6.4.
