# aicli-run: one headless turn with the host's login

`aicli-run` runs one turn of a CLI profile in a throwaway, hardened container and reuses the login the invoking user already has on the host. It is meant for scripts that need a clean, repeatable run and a raw record of it. It does one run and exits; there is no server and no session pool. With `--session-dir` a later run can continue an earlier session of the same CLI (see [Continuing a session](#continuing-a-session)).

```bash
make tools          # builds bin/aicli-tools and bin/aicli-run
aicli-tools setup   # optional: install the newest CLI versions on the host (see cli-toolchain.md)

TMPDIR=$(mktemp -d) bin/aicli-run \
  --profile openai_codex \
  --workspace /abs/path/to/workspace \
  --prompt-file prompt.md \
  --out /abs/path/to/out \
  --image aicli/base:latest \
  --tool-version codex=0.175.0 \
  -- exec --json -m MODEL --skip-git-repo-check -
```

## What it does

1. Reads the profile (`profile.Lookup`), and exactly the files in its `CredentialFiles` from the invoking user's HOME into memory (for `openai_codex`: `.codex/auth.json`). A missing file, a symlink, a non-regular file or a file over 1 MiB stops the command with exit status 2 before any container exists. HOME is never mounted.
2. Runs the CLI through `run.Runner` on a `sandbox/docker` runtime wrapped with `toolchain` (host-installed CLI versions are mounted read-only), with the login injected as a credential file. The container is removed afterwards.
3. Writes `trace.log` and `run.json` into `--out`, and removes every secret value it knows from them.

## Flags

| Flag | Meaning |
| --- | --- |
| `--profile` | Profile ref, for example `openai_codex`. Required. The profile must list `CredentialFiles`. |
| `--workspace` | Absolute host directory mounted at `/workspace`. Required. |
| `--prompt-file` | File holding the prompt. Required. |
| `--out` | Output directory, created with mode `0700`. Required. |
| `--image` | Container image. Default: the Docker runtime's default (`aicli/base:latest`). |
| `--tool-version tool=version` | Pin a host-installed CLI version for this run (repeatable). Without it the tool's `current` version is used. A version that is not installed fails the run before it starts. |
| `--timeout`, `--idle-timeout` | Absolute limit and silence limit. Defaults: `run.DefaultTimeout` and the runtime's. |
| `--pids-limit` | Process cap in the container. Default 512; `0` means no cap. |
| `--write-back` | See below. Off by default. |
| `--session-dir` | Absolute host directory that keeps the CLI's state between runs. See [Continuing a session](#continuing-a-session). Off by default. |
| `-- <args>` | Required. Everything after it **replaces** the profile's `Args`; nothing is appended. The prompt is fed on stdin (`< prompt.md`) unless an argument contains `{prompt_file}`. |

The container always runs with `cap-drop ALL` and `no-new-privileges`. The network is the runtime default (egress on, because the CLI must reach its model).

## Why the arguments replace the profile's

Profile `Args` are fixed (for `openai_codex`: `exec --full-auto …`) and `run.Runner` appends resume arguments and extra arguments after them. Codex resumes with a subcommand placed before the prompt (`exec resume <id> …`) and has no resume support in `profile.ResumeArgs`, so a caller writes the whole command line. Because the arguments differ from the profile's, `run.Runner` does not label the sandbox request with the profile; this does not change how the container runs.

## Output

- `trace.log`: the CLI's combined stdout and stderr, in the order the container produced them. The CLI's own JSON lines (for example Codex `exec --json`) are in it, mixed with anything written to stderr: read it line by line and keep the lines that parse. Redaction makes it not byte-exact.
- `run.json`: `profile`, `command` (redacted), `exit_code`, `success`, `error`, `quota_exceeded`, `auth_invalid`, `auth_invalid_confirmed`, `idle_timeout`, `loop_killed`, `awaiting_input`, `duration_ms`, `tool_versions` (those requested with `--tool-version`), `credential_files` (names only), `wrote_back`, `aicli_commit` (`revision`, `modified`, from the build info), and `session_dir` (only when `--session-dir` is set). It never holds credential content or anything from the session directory.

Exit status: `0` the run succeeded; `1` the run happened but did not succeed, or was interrupted or failed to complete; `2` usage or pre-flight error, before any container.

## Secrets

- The login file content is passed to the runtime in memory. `sandbox/docker` stages it in a directory made with `os.MkdirTemp("", "aicli-cred-*")` (the directory is `0700`, the file `0666` so the container user can read and write it) and removes it when the run ends.
- Output is scrubbed twice: the exact content of each login file and every JSON string value in it of at least 8 characters are removed, then `run.RedactSecrets` (shape-based) is applied. The second step alone is not enough, because a value with no recognizable shape would pass.
- The agent inside the container can read the login file: it is the CLI's own credential, and the CLI needs it. The container is the boundary, not the file mode. Use `aicli-run` where that is acceptable.
- Interrupt with `SIGINT` or `SIGTERM` and the runtime removes the container and the staging directory. `SIGKILL` cannot be handled: the staging directory, and in `--out` a `.trace.raw` file that has not been scrubbed yet, may stay behind. Point `TMPDIR` at a private directory (`mktemp -d`) for each run and remove it afterwards.

## `--write-back`

A CLI may refresh its token during a run; the refreshed login lives only in the container. With `--write-back`, the command replaces the host file with the refreshed content, through a temporary file in the same directory and a rename, keeping the file mode, but only when the host file is still byte-identical to what was read at the start (the host's own CLI may have refreshed it too). `run.json.wrote_back` says what happened: `disabled`, `unchanged`, `written`, `skipped: host file changed` or `failed`. The check and the rename are not one atomic step. Without the flag nothing is ever written to the host.

## Continuing a session

Every run starts in a new container with a clean HOME, so a CLI cannot resume a session whose state lived in the previous container (`codex exec resume <id>` fails with `no rollout found for thread id …`). With `--session-dir DIR`, the profile's state directories (for `openai_codex`: `~/.codex`) are mounted from `DIR`, and the second run can resume the first:

```bash
bin/aicli-run … --session-dir /abs/session -- exec --json -m MODEL -                       # turn 1: note thread_id in trace.log
bin/aicli-run … --session-dir /abs/session -- exec resume --json -m MODEL THREAD_ID -     # turn 2
```

The container is still new for every turn; only the CLI's state persists. Use one directory per conversation, never one shared by concurrent runs.

- **Directory rules.** `DIR` must be absolute, a real directory (not a symbolic link), owned by the invoking user, and must not be the workspace, inside it, or contain it (also after resolving links). A missing `DIR` is created with mode `0700`. Anything else stops the command with exit status 2 before any container exists.
- **The login does not stay in `DIR`.** With a session mount, `sandbox/docker` writes the login into `DIR` itself (not into its private staging directory) and does not remove it. `aicli-run` therefore deletes the profile's login files from `DIR` before the run (a leftover of a killed run) and again right after it. A login the CLI refreshed is read back before that, so `--write-back` works as without the flag. If the file cannot be removed after the run, the command prints a warning and exits with status 1. After `SIGKILL` the file can remain until the next run with the same `DIR`; `DIR` is `0700`.
- **The state is not scrubbed.** `DIR` holds whatever the CLI and the agent wrote, including anything the agent printed or copied, for example the login if the agent read it. Treat `DIR` like the login: do not publish it or attach it to a report.
- **The login is staged again every turn.** A token the CLI refreshed in turn 1 is not kept in `DIR`. With `--write-back` off, turn 2 starts from the host's file, which may be out of date if the host's token was rotated.
- **The container user must be able to write `DIR`.** The state directories under it are created `0755` by the host user, so the image's `agent` user needs the same UID. Build the base image with the host's UID and GID (`make image-base` does). If it cannot write, the CLI fails visibly; `aicli-run` does not check beforehand.
- One `DIR` may be used by different profiles; each profile mounts only its own state directories.

## Things to know

- While the CLI runs, `<workspace>/.aicli/prompt.md` exists (`run.Runner` writes the prompt there) and the CLI can see it. It is removed afterwards.
- `toolchain.WrapDefault` creates `~/.aicli/tools/.staging` on the host if it does not exist (the root `aicli-tools setup` uses).
- A CLI whose login is not a plain file (for example agy on a host that keeps it in the system keyring) has no `CredentialFiles`, and `aicli-run` refuses its profile.
