---
name: cli-adapters
description: Architecture and step-by-step guide for writing, registering, and proving a cli.Adapter in aicli.
category: internal-skill
tags:
  - adapter
  - architecture
  - evidence
  - notools
---

# Writing a CLI Adapter

Everything that differs between CLIs lives behind `cli.Adapter`; `run`, `rules`, and the commands never name a CLI. The built-in adapters are `cli/codex`, `cli/claude`, and `cli/agy` (`cli/builtin.New()` is the registry of all three). The set is closed: a new CLI is added in this repository, not by an application, because `aicli` vouches for what a profile may do. Tests in `cli/archtest` fail the build when a core package names a built-in profile or imports a CLI's package.

## When to use

- Adding a new built-in CLI adapter under `cli/<name>`.
- Implementing an optional capability interface (streaming, resume, quota reading, model listing, evidence).
- Updating fixtures, auth/quota signatures, or `NoTools` proof after a CLI upgrade.

## Required vs optional interfaces

Every adapter has `Name` (the key a `profile.Profile.CLI` refers to), `OutputFormat(args)` (what stdout holds), and `ParseVersion` (the version in `<cli> --version` output, for `PinnedVersion`). Everything else is an optional interface in package `cli`. Implement only what the CLI can do; a request that needs a missing one is refused before anything starts.

| Interface | Purpose |
| --- | --- |
| `OutputDecoder` | The decoder (`run/stream.Decoder`) that turns a line into events; without one the output is classified as plain text. |
| `Streamer` | The arguments with the CLI's event stream switched on. |
| `ModelSelector`, `EffortSelector`, `SchemaDeliverer` | Model, reasoning-effort (and the levels accepted), and JSON-Schema flags. |
| `Resumer` | The argument form that continues a session. |
| `StdinPrompter` | `argv` and `stdin` bytes when the prompt arrives on `stdin`. |
| `WarmStarter`, `ReadySignaler` | Warm sessions (a long-lived process fed one turn per line). |
| `StatePreparer` | Files the CLI needs in the run's private state directory. |
| `QuotaClassifier`, `AuthClassifier` | Signatures in the output. A confirmed `DetectAuthInvalid` quarantines an account, so match only text you have seen the real binary print when the login is dead. |
| `ModelLister` | How to ask the CLI for its models, and what is recorded about that for one exact version (`cli/<cli>/<cli>models`). Set `ModelEvidence.Safe` or a live signal only from a recording of that version with a real login. |
| `Evidencer` | What is recorded about a profile on one exact version: tool-free text, jobs, streaming, schema, resume, and resume with another login, model, or effort. Without a record the client does not use the feature. Add one only from a recorded run of that version. A record is of login files unless `APIKey` is set, does not count while the profile is pinned to another version, and `Schema` also needs the profile's `OutputSchemaFlag`. |
| `QuotaReader` | How to ask for a login's quota without running a model, and for which versions that is recorded. |
| `QuotaScoper` | Whether a quota message covers one model, a group of models that share the limit, or the whole login. |
| `ModelPolicer` | The provider's own terms for a model ID: whether it runs only when a call names it (`OnlyNamed`), and which limit it shares with others (`QuotaGroup`). The only place for a model family's name. |
| `SessionKeeper` | Which files hold one session, and their text, so that it can go on under another login. |
| `SecretDescriber` | The formats of the login's secrets, so that they can be removed from a conversation after the login is gone. |
| `Installer` | How `toolchain` installs the CLI, as data: an npm package, or a `toolchain.Manifest` with the address of the release manifest, the only address downloads may come from, and the file in the archive. An adapter never passes a script. |

## Adding an adapter

1. Put the adapter in `cli/<name>`, its profiles in `cli/<name>/<name>profile`, and its decoder (with recorded output) in `cli/<name>/<name>stream`.
2. Add it to `cli/builtin` and its profiles to `cli/profileset`. [new-provider.md](new-provider.md#files-to-change) lists every other file.
3. Add recorded fixtures for auth/quota patterns, event streams, model listing, and profile evidence on the exact pinned binary version.

`cli/builtin.New` fails on duplicate adapters or profiles, on a profile whose `CLI` names no adapter, and on a profile that declares something its adapter does not implement.

## Verification proof checklist

- [ ] **Tool-free claim (`NoTools`):** for built-in profiles, back `NoTools` with `aicli-tools verify-notools` (canary files and decoy MCP/hook config the CLI must never use), run against one binary version on one machine. Passing it proves nothing about the next release. Only a profile with `Role: profile.RoleText` can claim it; the registry refuses any other, and a profile without a role.
- [ ] **Recorded signatures:** auth and quota patterns, decoder reading of the event stream, and version string format must come from real binary output. `aicli`'s own fixtures are recorded from the real binaries, beside a few marked `synthetic-`. Record yours from the real binary, and again on upgrades.
- [ ] **Isolated state:** `StateDirs`, `StateEnv`, and `CredentialFiles` must declare where the CLI keeps things. If the CLI also reads a config file elsewhere, an account can leak into another.
- [ ] **Version pin:** pin the version (`PinnedVersion`) for anything that decides what a run may do; the host runtime refuses a `NoTools` profile without one.
