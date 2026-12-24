# Antigravity CLI (`agy`) on Linux

Use `agy -p` for one non-interactive turn, or use `stream-json` on both `stdin`
and `stdout` for long prompts and multi-turn processes.

## Install and authenticate

The aicli [base image](../../docker/base/Dockerfile) pins `agy` **`1.6.1`** by
SHA-512 digest and sets `AGY_CLI_DISABLE_AUTO_UPDATE=1` so background updates
cannot drift the binary:

```bash
curl -fsSL https://antigravity.google/cli/install.sh | bash
agy --version
agy login --no-browser
agy login --status
```

- `agy login --no-browser` prints a sign-in URL for another machine and prompts
  for the authorization code.
- `agy models` requires a valid sign-in (exiting `1` with `"Please sign in"`
  when logged out, whereas `agy --version` always exits `0`) and is the
  `AuthCheckCommand` used by aicli.
- State lives under `~/.gemini`. External tools targeting newer upstream releases
  (such as `agy 1.5.9`) stage exported login files per account in disposable
  directories, **but file formats and headless login flags from `1.5.9` must not
  be assumed on the pinned `1.6.1` binary without live verification**. Never
  mount the host user's `HOME` into a container.

## Run headless

```bash
agy --mode plan --output-format json --print-timeout 5m \
  -p "Read README.md and propose a documentation outline"
```

- **Flag ordering trap (`-p`):** `agy` uses Go's standard `flag` parser, where
  `-p` (`--print` / `--prompt`) consumes the **immediately following token** as
  the prompt value. Put all other flags before `-p` (or after its value); writing
  `agy -p --mode plan "…"` makes `"--mode"` the literal prompt.
- Select a model slug from `agy models` with `--model` and reasoning effort
  (`low`, `medium`, `high`, `xhigh`, `max`, model-dependent) with `--effort`.
- `--print-timeout` defaults to `0s` (no CLI deadline); always enforce an
  outer runtime timeout in automation.
- `--mode plan` and `--mode accept-edits` control editing approvals; denied tool
  calls in current upstream versions can still exit `0`, so verify required side
  effects explicitly. Reserve `--dangerously-skip-permissions` for isolated
  Docker sandboxes. **`--sandbox` only restricts terminal commands; it is neither
  container isolation nor full tool disablement.**

## Read output and schemas

| Output flag | `stdout` contract |
| --- | --- |
| `--output-format text` (default) | Plain response text. |
| `--output-format json` | Single JSON envelope with `conversation_id`, `status`, `response` and `usage`. |
| `--output-format stream-json` | NDJSON lines: `init`, `step_update`, and terminal `result`. |

Keep `stderr` separate from `stdout`. Require **both** `exit 0` and
`status: "SUCCESS"` in the terminal `result` / JSON envelope before consuming
the output. Pass `--json-schema ./schema.json` to request schema-shaped output
(`structured_output` in the envelope), and still validate the JSON in your own
caller.

## Stdin framing, resume and session-ID verification

To send multiline or large prompts over `stdin` without `argv` limits, pass
`--input-format stream-json --output-format stream-json -p ""` (here the empty
string after `-p` is required so `-p` does not consume a neighboring flag; the
actual prompt is read as NDJSON from `stdin` until EOF):

```bash
jq -n -c --rawfile prompt prompt.md '{event:"user",message:{content:$prompt}}' \
  | agy --mode plan --input-format stream-json --output-format stream-json -p ""
```

To resume in a new process, pass `--conversation "$conversation_id"` with the
**same account's** `.gemini` state directory and workspace:

```bash
agy --conversation "$conversation_id" --mode plan --output-format json \
  -p "Expand the outline into a migration plan"
```

**Mandatory ID check on resume:** verified on `agy 1.4.8`
([fixture](../../cli/agy/agystream/testdata/agy-1.4.8-notfound.stderr)), passing an
unknown `--conversation` ID prints a warning on `stderr`, **silently starts a
brand-new conversation, and exits `0`**. Any automation resuming `agy` must
check that the returned `conversation_id` is **present and equal** to the
requested `$conversation_id` — treating both a different ID and an omitted ID as
a failed resume — and must never switch accounts across turns of one session.

## Running with aicli

- [`antigravity`](../../profile/profile.go) uses `.gemini` for state, supports
  `Request.OnEvent` via [`cli/agy/agystream`](../../cli/agy/agystream/) (fixtures
  recorded on `1.4.8`; re-verify on every `agy` bump), and cancels a resumed run
  with `Result.SessionMismatch` if the stream reports a different
  `conversation_id`.
- **Why `antigravity_notools` is not a proven strict `OneShot` boundary:**
  [`antigravity_notools`](../host-runtime.md#one-shot-text-input) passes
  `--disable-slash-commands` (and `--sandbox` in warm `SessionArgs`) and accepts
  one NDJSON user turn on `stdin` when `PromptViaStdin: true`. However, disabling
  slash commands and sandboxing terminal commands do **not** prove that file
  tools or MCP configs (`~/.gemini/config/mcp_config.json`,
  `<workspace>/.agents/mcp_config.json`) are unreachable. Until canary tests on
  the pinned `agy` binary prove zero tool/MCP exposure, [aicli v0.4.0](../openspecs/aicli-v0.4/proposal.md)
  marks `antigravity_notools` `NoTools: false` by default for unconfined one-shot
  calls.
- Models and quota: on `1.6.1` aicli reads `agy models` and `agy usage --json`
  (recorded in [`agymodels`](../../cli/agy/agymodels/)). Neither spends an
  inference turn, and both fail without a network.
- Both profiles list `.gemini/antigravity-cli/antigravity-oauth-token` in
  `CredentialFiles`. A login of agy 1.6.1 (recorded 2026-12-23) writes
  `antigravity-oauth-token-unified` instead: aicli reads that name when it exists
  and passes it on under the listed name, from which agy still signs in. On hosts
  using the OS keyring there is no plain file to copy. In Docker, sign in inside
  an isolated per-account directory, or capture it via package `capture`; never
  mount the host's `HOME`.

Upstream: [installation](https://antigravity.google/docs/getting-started#antigravity-cli),
[headless usage](https://antigravity.google/docs/cli/headless/),
[CLI reference](https://antigravity.google/docs/cli/reference/),
and [MCP configuration](https://antigravity.google/docs/mcp?tab=cli).
