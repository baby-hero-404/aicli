# Tasks: Each rule in one place

Status: pending approval

- [x] `profile.Role`, used by the registry, `BuiltinProviders`, `aicli-tools verify-notools` and the mocks. Verify: no code outside tests looks at the end of a profile's name.
- [x] `routing.Operation`, used by the client, `aicli-run models list --for`, `GET /models?for=`, and the page. Verify: a test with a CLI that has jobs but no resume.
- [x] One view of settings, lists and accounts per call. Verify: a test counts the reads.
- [x] The server runs the login command with the profile's environment. Verify: tests with a failing and a passing command, and the real terminal.
- [x] `run.go` split into phases. Verify: the tests of `run` pass without an edit.
- [x] One end of a lease for `Pool` and `UseLease`. Verify: the tests of `account` pass without an edit.
- [x] Shared JSON examples. Verify: renaming one field in Go fails a test on each side.
- [x] One function opens the file stores of a client. Verify: the tests of `aicli-run` and the example pass.
- [x] Documentation and migration notes.

## Checked on 2026-12-24

- `make lint`, `go test -race ./...` (51 packages) and `make web-verify web-example` pass.
- A field renamed in Go only failed the Go example test. With the example rewritten, the TypeScript check failed and named the field. A new Go field that no example has failed the Go test.
- The TypeScript check found one field the page did not know: `schemaDelivered` in the answer of an ask.
- Real CLIs in the example server (claude 2.1.357, codex 0.180.0, agy 1.6.3): the login window showed the sign-in link of each without a command from the page. For Codex, stopping the command showed "The sign-in did not finish", and "Try again" gave a new code. No login was completed, and closing the window left no container, file or account.
- One real ask (Claude) and one real conversation of two turns (Codex) were answered, the second turn knew the first, and all leases were released.
