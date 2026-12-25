# Tasks: provider rules about models

Status: approved by the maintainer on 2026-12-24

- [x] **Adapters.** Policy of `claude` and `agy`, scope of agy's refusals, a scrubbed recording of the real refusal. Verify: `go test ./cli/...`.
- [x] **Stores and pool.** Group rest in `Acquire`, `Release`, clearing and replacing; overlapping rests. Verify: `go test ./account/...`, where `storetest` covers every store.
- [x] **Selection.** Discovery, planner, dispatch and conversations. Verify: `go test . ./discovery/... ./routing/... ./internal/dispatch ./conversation/...`.
- [x] **What people see.** HTTP views, page, `aicli-auth`, `aicli-run`. Verify: `go test ./transport/... ./cmd/...` and `make web-verify`.
- [x] **Example.** Remove the per-version Fable configuration; `TestFableRunsOnlyWhenNamed` still passes. Verify: `go test ./examples/...`.
- [x] **Docs.** `adapters.md`, `new-provider.md`, `accounts.md`, `models.md`, `routing.md`, `antigravity.md`, `claude.md`.
- [x] **Findings of the first review.** No way to lift the mark, no only-named successor, and tests for: permissions, conversations, overlapping rests, and automatic selection with the recorded refusal. Verify: `go test . ./account/... -run 'OnlyNamed|OnlyWhenNamed|AgyGroupQuota|TestStore'`.
- [x] **Gemini group.** A scrubbed recording of the refusal from agy 1.6.3, the group `gemini` and its wording. Verify: `go test . ./cli/... -run 'PolicyOf|QuotaScope|RecordedRuns|AgyGroupQuota'`.
- [x] **Everything.** Verify: `make verify` (its parts `lint`, `test` and `web-verify` passed after the last code change).
- [x] **Real agy login: the refusal.** Done on 2026-12-24 with agy 1.6.3: Opus Medium was refused after 4.5 s and its group rested until the reset time; Opus High failed after 0.1 s without a start.
- [ ] **Real agy login: Gemini on the login whose group rests.** Before a release. Verify: a run of a Gemini model, pinned to the resting login, answers. Tried on 2026-12-24: aicli leased that login and started agy for `gemini-helium-low` while the Opus group rested, so the group does not stop it. agy then refused, because the login's own Gemini limit was used up. An answer is still missing. On 2026-12-25 it was not started: `gemini-helium-low` itself rested until 08:43 UTC because of that attempt, and the group until 09:44 UTC.
