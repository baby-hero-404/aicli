# Claude Code on Linux

Use `claude -p` (`--print`) for a non-interactive turn. The commands below call
Claude Code directly; see [Running with aicli](#running-with-aicli) for built-in
profile behavior and lockdown caveats.

## Install and authenticate

Anthropic recommends the native installer for Linux (the aicli base image pins
`@anthropic-ai/claude-code@2.1.348`):

```bash
curl -fsSL https://claude.ai/install.sh | bash
claude --version
claude auth login
claude auth status
```

- **Check `loggedIn` in `claude auth status` output, not the exit code alone:**
  `claude auth status` is read-only and exits `0` even when logged out, reporting
  authentication via `"loggedIn": false` in its JSON output.
- **State relocation:** setting `CLAUDE_CONFIG_DIR` (for example to
  `$HOME/.claude`) keeps `.claude.json` and session files inside that directory
  instead of scattering state across `$HOME`.

## Run headless

```bash
claude -p --permission-mode plan "Explain how this project is organized"

# Read a long prompt from stdin until EOF and emit a JSON result envelope.
claude -p --permission-mode plan --output-format json < prompt.md > result.json
```

`--model` accepts an alias (`sonnet`, `opus`) or an exact model ID; `--effort`
sets reasoning effort on supported models. Use `--append-system-prompt` or
`--append-system-prompt-file` to keep system instructions separate from untrusted
user input on `stdin`.

## Permissions vs true tool/MCP lockdown

**Permission modes control approval prompts, not tool visibility or isolation.**

- For tool-enabled unattended runs inside a container sandbox, combine
  `--permission-mode dontAsk` with `--tools` (restricting built-in tools) and
  narrowly scoped `--allowedTools` rules. Avoid `bypassPermissions` as a default:

```bash
claude -p "Run the test suite and summarize failures" \
  --permission-mode dontAsk \
  --tools "Read,Bash" \
  --allowedTools "Read" "Bash(npm test)"
```

- **Project discovery risk:** by default `claude -p` can load project `.mcp.json`,
  `.claude/` settings, hooks, skills and `CLAUDE.md` from the working directory
  without an interactive trust prompt.
- **Text-only (`_notools`) lockdown requirements:** passing `--permission-mode plan`
  is **not** tool disablement. A strict text-only invocation must run in an empty
  temp directory, disable all built-in tools (`--tools ""`), block automatic MCP
  loading (`--strict-mcp-config`), and block project hooks/settings (`--bare`
  skips hooks and auto-discovered MCP for `ANTHROPIC_API_KEY` runs, though it
  does not reuse subscription logins; subscription logins must isolate setting
  sources explicitly). Never accept a model's text reply (*"I don't have tools"*)
  as proof — verify on the pinned binary with canary files, hooks and `.mcp.json`.

## Read output, schemas and resume

Keep `stderr` separate from `stdout`.

- `--output-format json` emits one JSON envelope on `stdout`. **Check both exit
  status and `is_error: false`** before reading `result` (an auth, quota or turn
  error can still emit a valid JSON object with `is_error: true`).
- For structured output hints, pass `--json-schema '<json>'` and read
  `structured_output` when present, then still validate against your schema in
  the caller.
- `--output-format stream-json` (requires `--verbose` with `-p`) emits NDJSON
  lines. Require a terminal `type: "result"` event with `is_error: false` rather
  than assuming the last line before EOF is complete.

```bash
claude -p "Summarize README.md" --permission-mode plan \
  --output-format stream-json --verbose --include-partial-messages

claude -p --resume "$session_id" --permission-mode plan "Expand the summary"
```

Use an explicit `--resume "$session_id"` (never `--continue` when runs may
overlap), verify the returned `session_id` matches `$session_id`, keep
`CLAUDE_CONFIG_DIR` bound to the same account, and pass `--no-session-persistence`
on stateless one-shot runs.

## Running with aicli

- [`claude_code`](../../profile/profile.go) runs with `--allowedTools Read,Edit,Write,Bash`,
  `--output-format json`, `CLAUDE_CONFIG_DIR` under `.claude`, and supports
  `ResumeSessionID` (`--resume`). `Request.OnEvent` switches to `stream-json` while the default JSON decoder reads the final result.
- [`claude_code_notools`](../host-runtime.md#one-shot-text-input) supports plain
  text on `stdin` with `PromptViaStdin: true` (omitting the file-prompt argument)
  and also defines `SessionArgs` for warm `stream-json` processes. Unlike `agy`,
  a warm `claude` process prints **nothing** (no `system/init` line) until the
  first turn's bytes arrive on `stdin`. Before running `claude_code_notools`
  without container isolation, verify on the exact pinned binary in a decoy
  workspace that project `.claude/` hooks, skills and `.mcp.json` cannot load.
- A prompt that starts with `/` gets a line break in front when it goes over `stdin`:
  `claude` 2.1.348 otherwise runs it as its own command, even with
  `--disable-slash-commands`.
- Both profiles read the subscription login file `.claude/.credentials.json` (recorded live on
  2.1.353). aicli does not support or verify API-key login for Claude in v0.4.

Upstream: [setup](https://code.claude.com/docs/en/setup),
[headless usage](https://code.claude.com/docs/en/headless),
[CLI reference](https://code.claude.com/docs/en/cli-reference),
and [permission modes](https://code.claude.com/docs/en/permission-modes).
