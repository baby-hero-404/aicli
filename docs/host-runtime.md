# Host runtime (`sandbox/host`)

`sandbox/host` is a `sandbox.Runtime` that runs the CLI as a **child process of your server**, with
no container. A run costs about a millisecond (`BenchmarkHostRun`), needs no Docker daemon, and
works where Docker is not available (small VMs, many PaaS containers, developer laptops).
`run.Runner`, `capture.Session` and `conversation.Service` work on it unchanged.

> **It is not a sandbox.** The CLI runs with your server's user: it can read every file that user
> can read, use the network, and use unlimited memory. Use it for short, tool-less calls
> (generate text, grade an answer, explain an error). Use `sandbox/docker` for anything that runs
> with tools.

## Use it

```go
rt, err := host.New(host.Config{
    RunRoot:       "/var/lib/myapp/aicli-runs",       // private per-run directories; this server only
    AllowedRoots:  []string{"/var/lib/myapp"},        // workspaces and session dirs must live here
    InteractiveCommands: [][]string{{"claude", "auth", "login"}, {"agy", "login"}},
})
runner := &run.Runner{Runtime: rt}
login  := &capture.Session{Runtime: rt, Profile: "claude_code", Command: []string{"claude", "auth", "login"}}
```

`host.New` returns `host.ErrUnsupportedOS` on systems other than Linux and macOS (the package
still compiles everywhere).

### One-shot text input

Use `p, ok := profileset.Lookup(ref)` (package `cli/profileset`) after checking your allowlist. Set `run.Request.Profile` to
`ref`, `Command` to `p.Command`, `Args` to `p.Args` unchanged, `Prompt` to the text, and
`PromptViaStdin: true`. Give each run its own empty workspace and task ID. Do not accept
environment variables, CLI arguments, session paths or shell snippets from clients.

| Profile | Input and output |
|---|---|
| `openai_codex_notools` | Text on stdin (`-`); JSONL events, not `OnEvent`. Use the final completed `agent_message` from a successful turn, not the combined log as text. |
| `claude_code_notools` | Text on stdin with `-p` and no file prompt; JSON result. |
| `openai_codex_image` | Text on stdin, pictures to start from in `OneShotRequest.InputImages`; pictures in `OneShotResult.Images`. Needs `Config.AllowImageTool`; see [Pictures](#pictures). |
| `antigravity_notools` | Not host-eligible: `NoTools` is `false` because no probe proves it tool-free, so `AllowTools: false` refuses it. It is a regular Docker-sandbox profile. |

The Codex profile requires **codex-cli 0.180.0** and uses `gpt-6.2-astra` in a private
text-only model catalog. `--sandbox read-only` alone still exposes tools. The runner rejects
missing stdin mode and persistent sessions. Its working directory is the run's private state directory, never the workspace, so a `.aicli` directory in the workspace is irrelevant. Supply the login
as `.codex/auth.json` in `CredentialFiles`, not a shared home. A version mismatch stops the
run before sending the prompt. The regular `openai_codex` profile is unchanged.

With `AllowTools: false` the host runtime also requires the profile to carry a `PinnedVersion`
(`openai_codex_notools` pins codex 0.180.0 and `claude_code_notools` pins claude 2.1.357) and runs `<command> --version` itself against the
binary it will execute, cached by the binary's path, size and modification time. A mismatch, an
unparsable version or a profile without a pin returns `ErrToolsNotAllowed`. A new CLI release is
refused until the pin is raised to it. `verify-notools` enforces the pin too, so to prove a new
release, raise the pin first, run `verify-notools`, and keep the new pin only if it passes.

Run `aicli-tools verify-notools --profile <ref> --runtime host --auth-dir DIR` (or `--pass-env`)
to run the canary checks (no tool events, canary files and decoy MCP/hook config never used, no
secret leak, workspace unchanged, a completed turn). It exits 0 on a pass, 1 on a failure and 2 on
a usage error; it proves one binary version on one machine, so repeat it after every upgrade.

Before allowing a CLI build on a host, check the actual tool list (including tools in input
events), rejection of tool calls and absence of MCP startup with a private test workspace.
Repeat on upgrades. `AllowTools: false` checks the registry invocation, not the provider's
behavior; keep unverified CLIs off your application allowlist.

### Pictures

`openai_codex_image` is the no-tools profile with one tool left: the one codex makes pictures with. It is off until the
operator sets `Config.AllowImageTool`; that option allows no other profile with tools.

```go
rt, err := host.New(host.Config{AllowImageTool: true})
res, err := (&run.Runner{Runtime: rt}).OneShot(ctx, run.OneShotRequest{Profile: "openai_codex_image", Prompt: prompt})
// res.Images: what the CLI wrote, the newest last
```

- To start from pictures, for example to draw the same character in another pose, pass them in `InputImages`: at most
  4 PNG or JPEG files of 20 MiB each (`run.MaxInputImages`, `run.MaxInputImageBytes`). The prompt calls them image 1,
  image 2 and so on. aicli names the files, hands them to codex with `--image`, and removes them after the call. Any
  other profile refuses them with `ErrInvalidRequest`. `account.OneShotRequest.InputImages` does the same through a pool.
- A run that uses any other tool fails, and so does one that leaves no picture. Neither returns `Images`.
- The runtime reads the pictures from the run's own HOME before it removes it: at most the 8 newest files and 32 MiB,
  without following links. Nothing checks that they are pictures, so decode them before use.
- **The tool also accepts paths of pictures in the prompt, and codex reads those itself.** A prompt from outside can
  name any picture that the server's user may read. Offer this profile only to people you trust with that.
- `verify-notools` does not cover this profile. Recheck its tools when the codex pin moves.
- The Docker runtime refuses it: it does not hand files from HOME back.

## What it does

- **Private HOME per run.** `<RunRoot>/<TaskID>/home` (mode 0700), created at the start and
  removed at the end. Session state (`SessionDir` / `SessionMounts`) is linked into it; credential
  files are written into it with mode 0600, and a refreshed credential comes back in
  `UpdatedCredentialFiles`, as with Docker. A credential that targets a session-mounted directory
  (the usual `SessionDir` + `.claude/.credentials.json`) is written into that session directory,
  also as with Docker.
- **Clean environment.** The child gets `HOME`, `TMPDIR`, `PATH`, `LANG` and what the request
  passes (`Env`, `SecretEnv`) and nothing from your server's own environment.
- **Process group.** Timeout, context cancel, idle timeout and loop detection kill the whole group,
  so a CLI's helper processes do not survive the run. The idle and loop watchdog is the same code
  as the Docker runtime's, so `Killed` / `KillReason` mean the same thing.
- **Layout.** Callers ask the runtime where the workspace and HOME are (`sandbox.LayoutOf`); on the
  host the workspace is the real directory and HOME is the private one. `run` and `capture` do this
  for you.

## What it refuses

| Request | Result |
|---|---|
| A profile with tools (`claude_code`, `openai_codex`, `antigravity`), or a run `run.Runner` cannot vouch for | `ErrToolsNotAllowed`, unless `Config.AllowTools` |
| `openai_codex_image` | `ErrToolsNotAllowed`, unless `Config.AllowImageTool` or `Config.AllowTools` |
| `RunInteractive` of a command not in `Config.InteractiveCommands` (including a bare `/bin/bash`) | `ErrNotAllowlisted` |
| `NetworkModeNone`, `ReadOnlyMounts`, `ExtraCacheMounts` | `ErrUnsupported` (the host cannot honor them) |
| Nested session mounts; `SessionMounts` / `CredentialFiles` on an interactive run | `ErrUnsupported` |
| `SecretEnv` | refused: it is only allowed without network egress, and the host always has it |
| Session mount or credential target outside the run HOME; unsafe `TaskID` | error, nothing is created |
| Workspace or session directory that resolves (symlinks followed) to the user's HOME or an ancestor, or outside `AllowedRoots` | error, nothing is created |
| A second run for a `TaskID` that is still running | error |

Whether a profile "has tools" comes from aicli's own registry (`profile.Profile.NoTools`), and
`run.Runner` marks a request with its profile only when the invocation is exactly the registry's:
same command and arguments, no `ExtraArgs`, no `Setup` / `Cleanup` snippets. Nothing a client sends
can set either; clients choose only a profile name from your allowlist.

If a CLI deletes its session link and creates a real directory in its place, what it wrote would be
lost with the run directory. The runtime detects this after the run and returns
`ErrSessionDetached` rather than losing the state silently.

## Deployment checklist

1. Run the server under a **dedicated user** whose HOME holds nothing sensitive: the CLI can read
   whatever that user can.
2. Install the CLIs where a login shell finds them. `run` starts commands with `bash -lc`, and
   `/etc/profile` resets `PATH`, so `Config.PATH` only helps to find `bash` itself and commands that
   are started directly. Put `claude` / `agy` in `/usr/local/bin` (or add a script in
   `/etc/profile.d`). Do not wrap this runtime with `toolchain.Wrap` once tools are installed in
   its store: the wrapper adds read-only mounts, which the host cannot do (an empty store is fine).
3. Let `conversation` / your API offer only the `_notools` profiles.
4. Give `RunRoot` to this server alone and run the janitor with `Orphans: hostRuntime`: it removes
   run directories (and the credential files in them) left by a crash. An account whose login files
   such a run held needs a new sign-in: this runtime cannot recover it.
5. Set `AllowedRoots` to your data directories.
6. Keep `AllowTools` off unless the machine is trusted and single-user. It logs a warning at start.

## Limits

No memory or CPU limit and no `KillReasonOOM` (the kernel may kill the child; you see a non-zero
exit). A helper that daemonizes (`setsid`) leaves the process group and survives a kill. Links *inside*
a session or workspace directory that point elsewhere are not checked: the child has your user's
rights and could create them itself.
