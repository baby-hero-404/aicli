# aicli-run: one headless turn with the host's login

> This page is about `aicli-run --profile ...`, which runs one CLI that you name. The commands `ask`, `run`,
> `conversation`, `models`, `policy` and `preferences` choose for you: see [routing.md](routing.md#terminal).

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

1. Reads the profile (`profileset.Lookup`), and exactly the files in its `CredentialFiles` from the invoking user's HOME into memory (for `openai_codex`: `.codex/auth.json`). A missing file, a symlink, a non-regular file or a file over 1 MiB stops the command with exit status 2 before any container exists. HOME is never mounted.
2. Runs the CLI through `run.Runner` on a `sandbox/docker` runtime wrapped with `toolchain` (host-installed CLI versions are mounted read-only), with the login injected as a credential file. The container is removed afterwards.
3. Writes `trace.log`, `stdout.log`, `stderr.log`, `events.jsonl` and `run.json` into `--out`, and removes every secret value it knows from them while they are written (a `SIGKILL` leaves no unscrubbed byte on disk).

## Flags

| Flag | Meaning |
| --- | --- |
| `--profile` | Profile ref, for example `openai_codex`. Required. File login requires a profile with `CredentialFiles`. |
| `--workspace` | Absolute host directory mounted at `/workspace`. Required. |
| `--prompt-file` | File holding the prompt. Required. |
| `--out` | Output directory, created with mode `0700`. Required. |
| `--image` | Container image. Default: the Docker runtime's default (`aicli/base:latest`). Its agent user must have the host user's UID and GID (`make image-base` does this): with another UID the container cannot write the mounted state and login directories (recorded 2026-12-19). |
| `--tool-version tool=version` | Pin a host-installed CLI version for this run (repeatable). Without it the tool's `current` version is used. A version that is not installed fails the run before it starts. |
| `--timeout`, `--idle-timeout` | Absolute limit (including time waiting for an account) and silence limit. Defaults: `run.DefaultTimeout` and the runtime's. |
| `--pids-limit` | Process cap in the container. Default 512; `0` means no cap. |
| `--readonly-rootfs` | Make the image's file system read-only. `HOME` and `/tmp` are then empty and in memory, and count towards `--memory`. Off by default. |
| `--memory` | Memory limit of the container (`4g`, `512m`, a byte count). Default `4g`; `0` means no limit. |
| `--cpus` | CPU limit of the container. Default `2`; `0` means no limit. |
| `--write-back` | See below. Off by default. |
| `--account-store DIR`, `--account ID` | Lease the login from an account store (see [accounts.md](accounts.md)) instead of `$HOME`: the pool picks an account, or `--account` pins one. Not with `--auth-dir`, `--pass-env` or `--write-back` (the store keeps a refreshed login itself). `--account` needs `--account-store`. `run.json` records `account_id`. With `--session-dir` the account is written to `<session-dir>/.aicli-account`, and `--resume` then uses it: a missing owner marker, a disabled or missing owner, another account or a switch between store and non-store login returns exit 2. |
| `--auth-dir DIR` | Absolute directory to read the profile's login files from instead of `$HOME`, with the same checks. Not with `--pass-env`; not with `--write-back`. |
| `--pass-env NAME` | Pass the API key in this process's environment variable `NAME` to the CLI (repeatable). `NAME` must be one the profile lists as `CredentialEnv` (`CODEX_API_KEY` for Codex, `ANTHROPIC_API_KEY` for Claude). Optional and not verified live in v0.4: the supported login is the file login, and must be set and non-empty. No login file is read. The value is scrubbed from every output by value; `run.json` lists only the names (`credential_env`). Not with `--auth-dir` or `--write-back`. |
| `--env NAME=VALUE` | Set a plain environment variable (repeatable), for example `LANG`. A credential variable of the profile (use `--pass-env`) or a name aicli protects (`HOME`, `PATH`, `BASH_ENV`, `AICLI_*`, `LD_*`, the profile's state variables; see `sandbox.ProtectedEnvName`) is refused. `run.json` lists only the names (`env_names`). |
| `--network none\|bridge` | The container network. Default: the runtime's. |
| `--model NAME` | Ask the CLI for a model through its adapter (Codex `-m`). |
| `--resume ID` | Continue session `ID` through the adapter's resume form. Needs `--session-dir`. The run fails with `error_kind: session_mismatch` when the CLI starts another session or never reports one. |
| `--ro-mount HOST:CONTAINER` | Mount a host path read-only at a container path (repeatable), for reference material. The source must exist, must not be, cover or lie inside the host `$HOME`, and must not contain `:`; the target must be a clean absolute path that does not touch `/workspace`, `/run/aicli`, the sandbox HOME or its contents, the toolchain mounts, or another user mount. Recorded in `run.json` as `read_only_mounts`. |
| `--session-dir` | Absolute host directory that keeps the CLI's state between runs. See [Continuing a session](#continuing-a-session). Off by default. |
| `-- <args>` | Optional with `--resume`, otherwise required. Everything after it **replaces** the profile's `Args`; nothing is appended. The prompt is fed on stdin unless an argument contains `{prompt_file}`. `{state_dir}` expands to the run's read-only state directory. |

The container always runs with `cap-drop ALL` and `no-new-privileges`. When aicli ends a run itself (idle timeout, loop, output limit, timeout, Ctrl-C) the CLI first gets SIGTERM and is killed after a 3 second grace. The network is the runtime default (egress on, because the CLI must reach its model).

## Arguments and session confirmation

With `--resume`, the adapter builds the resume command from the supplied arguments or the profile defaults. If the selected format cannot report a session ID, the command requests the adapter's streaming format. Codex receives `exec resume --json … ID PROMPT`. The command checks the reported ID before declaring success. Use explicit arguments for Codex while the default profile's `--full-auto` flag awaits live verification.

## Output

- `stdout.log` and `stderr.log`: each stream alone, scrubbed as it is written. `events.jsonl`: one normalized event per line (`{"kind", "text"?, "tool"?, "meta"?}`, never the session ID) for every line the profile's decoder understands; the arguments are never changed to produce it, so a CLI run without a streaming format simply yields few or no events. `skipped_lines` in `run.json` counts the ones it could not use: `undecodable_lines` are not in the CLI's format, `overlong_lines` were longer than 1 MiB.
- `trace.log`: the CLI's combined stdout and stderr, in the order the container produced them. The CLI's own JSON lines (for example Codex `exec --json`) are in it, mixed with anything written to stderr: read it line by line and keep the lines that parse. Redaction makes it not byte-exact.
- `run.json`: `profile`, `command` (redacted), `exit_code` (`-1` when it is not known, for example because the container never started), `kill_reason` (`idle_timeout`, `loop_detected`, `oom_killed`, `output_limit`, `deadline_exceeded`, `cancelled`; empty when the command ended by itself), `success`, `error`, `quota_exceeded`, `auth_invalid`, `auth_invalid_confirmed`, `idle_timeout`, `loop_killed`, `awaiting_input`, `duration_ms`, `tool_versions` (those requested with `--tool-version`), `credential_files` (names only), `wrote_back`, `aicli_commit` (`revision`, `modified`, from the build info), and `session_dir` (only when `--session-dir` is set). Schema version 2 adds `schema_version`, `argv` (the arguments after `--`, scrubbed), `error_kind` (`output_limit`, `idle_timeout`, `loop`, `auth`, `quota`, `awaiting_input`, `exit`, `incomplete_stream`, `turn_failed`, `session_mismatch`, `timeout`, `credential_write_back`, `uncertain` (the account must sign in again, see [accounts.md](accounts.md)) or `error`, empty on success), `turn_completed`, `session_id`, `model`, `tools_denied`, `run_id` (see [diagnostics.md](diagnostics.md#a-run-of-aicli-run)), `skipped_lines` with its parts `undecodable_lines` and `overlong_lines`, `log_incomplete` (a log or `events.jsonl` lacks output, for example because the disk is full; the run is not affected), `image` (an object containing `ref`, `id` and `repo_digest`, with empty strings for unavailable values), `account_id`, `read_only_mounts` (an array of `host` and `container` path pairs), `network_mode`, `env_names`, `credential_env`, `executed_tool_versions` (what the toolchain wrapper actually mounted) and `telemetry` (for a resumed Codex session, its token counts are those of the whole session so far). Every v0.3.3 field keeps its name and meaning. `session_id` is the CLI's own conversation ID: treat `run.json` like the login when you pass it on. `run.json` never holds credential content, environment values or anything from the session directory.

For formats with a decoder, success requires exit 0, a completed turn, no skipped lines and no kill. Assistant or tool text mentioning a quota or login failure cannot trigger an account cooldown or quarantine. Plain text and agy's single JSON summary use the combined output scan.

Exit status: `0` the run succeeded; `1` the run happened but did not succeed, or was interrupted or failed to complete; `2` usage or pre-flight error, before any container.

## Secrets

- The login file content is passed to the runtime in memory. `sandbox/docker` stages it in a directory made with `os.MkdirTemp("", "aicli-cred-*")` (the directory is `0700`, the file `0666` so the container user can read and write it) and removes it when the run ends.
- Output is scrubbed twice: the exact content of each login file and every JSON string value in it of at least 8 characters are removed, then `run.RedactSecrets` (shape-based) is applied. The second step alone is not enough, because a value with no recognizable shape would pass.
- The agent inside the container can read the login file: it is the CLI's own credential, and the CLI needs it. The container is the boundary, not the file mode. Use `aicli-run` where that is acceptable.
- Interrupt with `SIGINT` or `SIGTERM` and the runtime removes the container and the staging directory. `SIGKILL` cannot be handled: the staging directory may stay behind. The command scrubs output before writing it and removes a legacy `.trace.raw` at startup. Point `TMPDIR` at a private directory (`mktemp -d`) for each run and remove it afterwards.

## `--write-back`

A CLI may refresh its token during a run; the refreshed login lives only in the container. With `--write-back`, the command replaces the host file with the refreshed content, through a temporary file in the same directory and a rename, keeping the file mode, but only when the host file is still byte-identical to what was read at the start (the host's own CLI may have refreshed it too). `run.json.wrote_back` says what happened: `disabled`, `unchanged`, `written`, `skipped: host file changed` or `failed`. The check and the rename are not one atomic step. Without the flag nothing is ever written to the host.

## Continuing a session

Every run starts in a new container with a clean HOME, so a CLI cannot resume a session whose state lived in the previous container (`codex exec resume <id>` fails with `no rollout found for thread id …`). With `--session-dir DIR`, the profile's state directories (for `openai_codex`: `~/.codex`) are mounted from `DIR`, and the second run can resume the first:

```bash
bin/aicli-run … --session-dir /abs/session -- exec --json -m MODEL -                       # turn 1: note thread_id in trace.log
bin/aicli-run … --session-dir /abs/session --resume THREAD_ID -- exec --json -m MODEL -     # turn 2
```

The container is still new for every turn; only the CLI's state persists. Use one directory per conversation, never one shared by concurrent runs.

- **Directory rules.** `DIR` must be absolute, a real directory (not a symbolic link), owned by the invoking user, and must not be the workspace, inside it, or contain it (also after resolving links). A missing `DIR` is created with mode `0700`. Anything else stops the command with exit status 2 before any container exists.
- **The login does not stay in `DIR`.** With a session mount, `sandbox/docker` writes the login into `DIR` itself (not into its private staging directory) and does not remove it. `aicli-run` therefore deletes the profile's login files from `DIR` before the run (a leftover of a killed run) and again right after it. A login the CLI refreshed is read back before that, so `--write-back` works as without the flag. For a store account both cleanups happen while the lease is held. A cleanup failure after launch returns exit 1 and is reported in stderr or `run.json`. After `SIGKILL` the file can remain until the next run with the same `DIR`; `DIR` is `0700`.
- **The state is not scrubbed.** `DIR` holds whatever the CLI and the agent wrote, including anything the agent printed or copied, for example the login if the agent read it. Treat `DIR` like the login: do not publish it or attach it to a report.
- **The login is staged again every turn.** A token the CLI refreshed in turn 1 is not kept in `DIR`. With `--write-back` off, turn 2 starts from the host's file, which may be out of date if the host's token was rotated.
- **The container user must be able to write `DIR`.** The state directories under it are created `0755` by the host user, so the image's `agent` user needs the same UID. Build the base image with the host's UID and GID (`make image-base` does). If it cannot write, the CLI fails visibly; `aicli-run` does not check beforehand.
- One `DIR` may be used by different profiles; each profile mounts only its own state directories.

## Things to know

- The run's own files (the prompt for `{prompt_file}` arguments, context files, a CLI's private catalog) live in a state directory outside the workspace, mounted read-only at `/run/aicli` and removed afterwards. The workspace is never written to by aicli, and a `.aicli` directory already in it is left alone. A stdin run needs no prompt file at all.
- `toolchain.WrapDefault` creates `~/.aicli/tools/.staging` on the host if it does not exist (the root `aicli-tools setup` uses).
- Profiles without declared login files require a supported credential environment variable or a compatible store account.
