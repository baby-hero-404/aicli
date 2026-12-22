# Writing a CLI adapter

Everything that differs between CLIs lives behind `cli.Adapter`; `run`, `rules` and the commands
never name a CLI. The built-in adapters are `cli/codex`, `cli/claude` and `cli/agy`
(`cli/builtin.New()` is the registry of all three). The set is closed: a new CLI is added in this
repository, not by an application, because aicli vouches for what a profile may do. Tests in
`cli/archtest` fail the build when a core package names a built-in profile or imports a CLI's package.

## What an adapter provides

Every adapter has `Name` (the key a `profile.Profile.CLI` refers to), `OutputFormat(args)` (what stdout
holds) and `ParseVersion` (the version in `<cli> --version` output, for `PinnedVersion`). Everything
else is an optional interface in package `cli`. Implement only what the CLI can do; a request that
needs a missing one is refused before anything starts.

| Interface | Purpose |
|---|---|
| `OutputDecoder` | the decoder (`run/stream.Decoder`) that turns a line into events; without one the output is classified as plain text |
| `Streamer` | the arguments with the CLI's event stream switched on |
| `ModelSelector`, `EffortSelector`, `SchemaDeliverer` | model, reasoning-effort (and the levels accepted) and JSON-Schema flags |
| `Resumer` | the argument form that continues a session |
| `StdinPrompter` | argv and stdin bytes when the prompt arrives on stdin |
| `WarmStarter`, `ReadySignaler` | warm sessions (a long-lived process fed one turn per line) |
| `StatePreparer` | files the CLI needs in the run's private state directory |
| `QuotaClassifier`, `AuthClassifier` | signatures in the output. A confirmed `DetectAuthInvalid` quarantines an account, so match only text you have seen the real binary print when the login is dead |
| `ModelLister` | how to ask the CLI for its models, and what is recorded about that for one exact version (`cli/<cli>/<cli>models`). Set `ModelEvidence.Safe` or a live signal only from a recording of that version with a real login |
| `Evidencer` | what is recorded about a profile on one exact version: tool-free text, jobs, streaming, schema, resume, and resume with another login, model or effort. Without a record the client does not use the feature. Add one only from a recorded run of that version. A record is of login files unless `APIKey` is set, does not count while the profile is pinned to another version, and `Schema` also needs the profile's `OutputSchemaFlag` |
| `QuotaReader` | how to ask for a login's quota without running a model, and for which versions that is recorded |
| `QuotaScoper` | whether a quota message covers one model or the whole login |
| `SessionKeeper` | which files hold one session, and their text, so that it can go on under another login |
| `SecretDescriber` | the formats of the login's secrets, so that they can be removed from a conversation after the login is gone |
| `Installer` | how `toolchain` installs the CLI |

## Adding one

1. Put the adapter in `cli/<name>`, its profiles in `cli/<name>/<name>profile` and its decoder, with
   recorded output, in `cli/<name>/<name>stream`.
2. Add it to `cli/builtin` and its profiles to `cli/profileset`.

`cli/builtin.New` fails on duplicate adapters or profiles, on a profile whose `CLI` names no adapter,
and on a profile that declares something its adapter does not implement.

## What a new adapter has to prove

- **That a profile is tool-free.** `NoTools` on a profile is a claim. For the built-in profiles it is
  backed by `aicli-tools verify-notools` (canary files and decoy MCP/hook config the CLI must never
  use), run against one binary version on one machine. Passing it proves nothing about the next
  release.
- **That a signature is right.** The auth and quota patterns, the decoder's reading of the event
  stream and the version string format come from you. aicli's own agy fixtures are recorded from the
  real binary; the Codex and Claude ones are still synthetic, written from the documented event
  shapes. Record yours from the real binary, and again on upgrades.
- **That the CLI never reads other state.** `StateDirs`, `StateEnv` and `CredentialFiles` say where
  the CLI keeps things. If the CLI also reads a config file elsewhere, an account can leak into
  another.
- **That the CLI honors its flags the same way next version.** Pin the version (`PinnedVersion`) for
  anything that decides what a run may do; the host runtime refuses a `NoTools` profile without one.
