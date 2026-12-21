# Writing a CLI adapter

Everything that differs between CLIs lives behind `cli.Adapter`; `run`, `rules` and the commands
never name a CLI. The built-in adapters are `cli/codex`, `cli/claude` and `cli/agy`
(`cli/builtin.New()` is the registry of all three). A test in `cli/archtest` fails the build when
a core package contains a built-in profile ref.

## What an adapter provides

Embed `cli.Base` for safe defaults ("not supported") and override what your CLI can do:

| Method | Purpose |
|---|---|
| `Name` | the key a `profile.Profile.CLI` refers to |
| `OutputFormat(args)`, `Decoder(format)` | what stdout holds and the decoder (`run/stream.Decoder`) that turns a line into events; no decoder keeps plain-text classification |
| `StreamingArgs(profile, args)` | the arguments with the CLI's event stream switched on |
| `WithModel`, `WithEffort`, `WithOutputSchema` | model, reasoning-effort and JSON-Schema flags |
| `Capabilities()` | `{Model bool, Efforts []string}`: whether `WithModel` works and the effort levels `WithEffort` accepts. `run.Request.Effort` and the conversation allowlist only let these through |
| `ResumeInvocation(args, id)` | the argument form that continues a session |
| `StdinPrompt` | argv and stdin bytes when the prompt arrives on stdin |
| `EncodeTurn`, `ResultLine`, `WaitsForReady`, `IsReadyLine` | warm sessions (a long-lived process fed one turn per line) |
| `PrepareState` | files the CLI needs in the run's private state directory |
| `ParseVersion` | the version in `<cli> --version` output (used for `PinnedVersion` checks) |
| `DetectQuota`, `DetectAuthInvalid` | signatures in the output. A confirmed `DetectAuthInvalid` quarantines an account, so match only text you have seen the real binary print when the login is dead |
| `Tool` | how `toolchain` installs the CLI, if it can |

## Registering

```go
reg, err := cli.NewRegistry(append(builtin.Adapters(), myAdapter{}), map[string]profile.Profile{
    "my_cli": {CLI: "my_cli", Command: "my-cli", Args: []string{"run", "-"}, /* ... */},
})
runner := &run.Runner{Runtime: rt, CLIs: reg}
```

`NewRegistry` refuses duplicate adapters, an extra profile that collides with a built-in one, a
profile whose `CLI` names no adapter, a profile with `SessionArgs` whose adapter cannot encode a
turn, and a profile with `OutputSchemaFlag` whose adapter cannot pass a schema.

## What aicli cannot verify for a CLI it does not ship

- **That a profile is tool-free.** `NoTools` on a profile is a claim. For the built-in profiles it is
  backed by `aicli-tools verify-notools` (canary files and decoy MCP/hook config the CLI must never
  use), run against one binary version on one machine. An out-of-tree profile gets the same
  command, but passing it proves nothing about the next release.
- **That a signature is right.** The auth and quota patterns, the decoder's reading of the event
  stream and the version string format come from you. aicli's own agy fixtures are recorded from the
  real binary; the Codex and Claude ones are still synthetic, written from the documented event
  shapes. Record yours from the real binary, and again on upgrades.
- **That the CLI never reads other state.** `StateDirs`, `StateEnv` and `CredentialFiles` say where
  the CLI keeps things. If the CLI also reads a config file elsewhere, an account can leak into
  another.
- **That the CLI honors its flags the same way next version.** Pin the version (`PinnedVersion`) for
  anything that decides what a run may do; the host runtime refuses a `NoTools` profile without one.
