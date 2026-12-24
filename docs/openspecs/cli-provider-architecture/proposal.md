# Proposal: Keep the CLI adapters as they are and remove the places that must be edited by hand

Status: pending approval

**Problem:** The adapter design holds, but a new provider means editing lists in several files outside its own folder, and every CLI upgrade means editing version numbers in 12 test files. Some of those edits can be forgotten without any test failing.
**Proposal:** No rewrite. Derive the repeated lists from the profiles that already exist, let tests read the pinned version instead of repeating it, and turn agy's download into data that its adapter declares.
**Decision needed:** approve or reject the whole. The two questions it had were answered on 2026-12-24 (see "Already chosen").

## Already chosen

- `toolchain.ToolSpec` changes (chosen 2026-12-24): `Manifest bool` becomes a small struct with the manifest address, the allowed download address and the file inside the archive. An application that sets `Manifest: true` in a spec of its own must change it. The alternative was to keep agy's address and script in `toolchain`.
- Applications get the default providers from a new public function, `aicli.BuiltinProviders()` (chosen 2026-12-24). The alternative was to keep two copies and compare them in a test.
- The page reads the sign-in details from the API (feedback of 2026-12-24) instead of keeping its own lists.
- The newest CLI versions are always used, so upgrades are frequent.
- The review you sent asks to keep the current adapter design, the closed set of CLIs, and the split between `cli/builtin` and `cli/profileset`.

## Done already (2026-12-24)

- **Two CLIs with the same profile name are refused.** Before, the later one replaced the earlier one in silence, while the adapter guide said this was an error. No built-in profiles collide today, so no user was affected.
- **The provider guide shows what each feature needs** instead of four levels said to be independent, and names the second list in the architecture test.

## Proposed

- **Derive, do not add metadata.** The review proposes a shared metadata source for providers. The profiles already hold it: the CLI's name, and whether a profile is free of tools. A second source would be one more thing to keep in step.
- **Make upgrades cheap first.** The review looks at adding a provider, which is rare. An upgrade happens every few days. The upgrade of 2026-12-24 changed pinned versions in 12 test files that do not test versions.
- **Shared provider checks.** One test runs the same rules over every built-in adapter, so that a new one is covered without writing them again.
- **agy's download as data.** The adapter declares addresses and a file name; `toolchain` keeps the only script, the checksum check and the address check. Rejected: letting an adapter pass a script, because `toolchain` could no longer vouch for what runs.

- **Sign-in details come from the profile.** The display name and the hosts of the sign-in page are declared next to the login command, and `GET /providers` returns them. The page still checks every link: `https`, no port, and exactly one of the hosts of the provider being signed in to. Before, a link of any of the CLIs was accepted.

## What the review says, checked against the code

| Point | Verdict |
| --- | --- |
| Adding a provider touches too many places | Right. The same list is also in the example server's default for `-profiles`, twice, and in the `Makefile`. |
| Duplicate profiles are not detected | Right. Low risk, as the set is fixed when aicli is built. Fixed. |
| The levels in the guide are wrong | Right. One condition was missing from its table: a host can let jobs and chats run on an unrecorded version (`AllowUnverifiedJobs`); Ask cannot. Fixed. |
| agy's installer sits in `toolchain` | Right. The architecture test misses it because it compares whole strings with CLI names, and an address that contains the name passes. |
| Split adapter files into five | Not yet. The largest adapter has about 250 lines. |
| A `PlanReader` for the account's plan | Fits the design, but is a feature of its own. Not in this proposal. |

## Success

- A new npm CLI needs its own folder, two assembly lines, its image, and model rules and simulated output for the example. Nothing else in Go changes outside tests.
- Raising a pinned version changes the image, the profile and the evidence, and only tests about that evidence.

## Non-goals

- Plugins, registration at run time, a base adapter, or one interface for everything.
- Splitting adapter files, and reading the plan.

## Risks

- **A derived list hides a mistake in a profile.** The shared checks compare the derived list with the exact list expected today.
- **Tests that read the pin from the profile would also accept a wrong pin.** One test keeps the exact versions written out and compares them with the profiles and the Dockerfile.
- **The installer change breaks an agy installation.** The script keeps its checks, and a real installation is part of the task.

## Details

- Expected behavior: [specs.md](specs.md). Work order: [tasks.md](tasks.md).
- What was there before the change is listed here.
- The two provider lists: `builtinProviders` in `cmd/aicli-run/host.go` and `examples/go-server/main.go`.
- The two lists in the architecture test: `toolNames` and `allowed` in `cli/archtest/archtest_test.go`.
- agy in `toolchain`: `DefaultManifestBase`, `agyDownloadPrefix` and `agyScript` in `toolchain/install.go`.
- The 12 test files: `cli/registry_test.go`, `real_test.go`, `cmd/aicli-tools/main_test.go`, `examples/go-server/main_test.go`, `sandbox/host/runner_test.go`, `transport/httpapi/privacy_test.go`, `run/notoolstest/notoolstest_test.go`, and `layout`, `models`, `oneshot`, `passive` and `pinned` in `run`.
