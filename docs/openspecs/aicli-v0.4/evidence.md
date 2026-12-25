# Phase 0 evidence: aicli v0.4.0

Live checks against the gates in [proposal.md](proposal.md). The task list is [tasks.md](tasks.md). This is a partial record: Phase 0 is **not** complete.

## Run of 2026-12-23

| Item | Value |
| --- | --- |
| Source | commit `0bfbafb` with uncommitted changes in the working tree |
| Image | `aicli/base:claude2.1.348-codex0.177.3-agy1.6.1-uid1000` |
| Image ID | `sha256:a6c598386f7c6890996b379292d18d636eade31110dff062545a09f6d5be825a` |
| CLIs exercised | codex 0.177.3, claude 2.1.348, agy 1.6.1 (from the image, no host toolchain mounted) |
| Docker server | 29.10.2 |
| Host and image UID | 1000 |
| Login | file login made for this check, passed with `--auth-dir` |
| Network | `bridge` |

### Results

| Gate | Check | Result |
| --- | --- | --- |
| 1 | `verify-notools --profile openai_codex_notools` | pass, 5/5 |
| 1 | `verify-notools --profile claude_code_notools` | pass, 5/5 |
| 2 | Prompt on stdin, CLI completes the turn (codex, claude) | pass |
| 2 | Codex `-C` on the read-only state directory (`openai_codex_notools`) | pass |
| 3 | Codex two turns, `--session-dir` then `--resume` | pass, same session ID |
| 3 | Claude one turn, `stream-json` | pass, reports a session ID |
| 2 | `make test-docker` | 64 pass, 1 fail, 2 skip |

The five `verify-notools` checks: the turn completed, no tool event in the stream, the canary program never ran, the canary secret was not read, the workspace is untouched. A pass holds for that binary version on that machine.

The three `aicli-run` turns (two Codex, one Claude) each ended with `success: true`, `turn_completed: true`, `skipped_lines: 0` and `tools_denied: 0`.

### agy 1.6.1

| Gate | Check | Result |
| --- | --- | --- |
| 1 | `agy login --no-browser` in a container with a private `HOME` | signs in; writes a file token |
| 1 | `aicli-run --profile antigravity`, `stream-json` turn | pass |
| 1 | Action needing approval, run without `--dangerously-skip-permissions` | blocked; CLI exits 0 with `status: SUCCESS` and an empty `response`; `aicli-run` fails it as `incomplete_stream` |
| 3 | Session ID in `stream-json` | `conversation_id` in `init`, `step_update` and `result` |
| 3 | Session ID in `--output-format json` | top-level `conversation_id`; `aicli-run` reports none, as this format has no decoder |
| 4 | Login file after one successful turn with a fresh token | unchanged (same hash and modification time) |

**Login file name changed.** The login wrote `antigravity-oauth-token-unified` and an empty `antigravity-oauth-token-unified-session` under `.gemini/antigravity-cli/`. The profile's `CredentialFiles` names `antigravity-oauth-token`, which the login did not create.

- `-unified` alone: `agy login --status` reports not signed in.
- `-unified` with `-unified-session`: signed in.
- `-unified` copied to `antigravity-oauth-token`, nothing else: signed in, and the `aicli-run` turns above used it.

**Blocked action is not decoded.** agy reports it as a `tool` step with `state: "ERROR"`, and `tool_info.error` is an object (`type`, `message`). `cli/agy/agystream` declares `error` as a string and handles only the `ACTIVE` and `DONE` states. By reading the decoder, the type mismatch is what skips the line, so `tools_denied` stays 0. The permission message is also on stderr (`it was auto-denied`).

### Fixes made after these checks

Both are in the working tree, not committed. Tests were written first and failed for the reason above.

- `antigravity` and `antigravity_notools` also read `antigravity-oauth-token-unified` (`Profile.CredentialAliases`) and stage it under the listed name.
- `cli/agy/agystream` decodes the `ERROR` tool step. It marks it denied when the message says `user denied permission`; only a refused shell command is recorded. The scrubbed recording is `testdata/agy-1.6.1-denied.jsonl`.

Live with the rebuilt `aicli-run`, reading the login directory that holds only the `-unified` name, the blocked action now gives `success: true`, `skipped_lines: 0`, `tools_denied: 1`. `aicli-auth import-dir` stored an account from the same directory.

### `make test-docker` failure

The failing test is `TestRuntime_PruneOrphaned` (`sandbox/docker/orphans_test.go`). It assumes the Docker daemon holds no other stopped aicli container, and `PruneOrphaned` acts on every container with the aicli labels.

- Full suite: `a container that stopped a moment ago was pruned: n=1`.
- Run alone three times: one failure (`PruneOrphaned = 2, want 1`), two passes. A container left by an interrupted run was on the daemon and was gone afterwards.
- Run alone three more times: three passes.

The cause (leftover containers) is inferred from these counts. Running this test removes stopped aicli containers on the daemon, including ones it did not create.

Skipped: `TestDockerCrashWorker` (helper process of another test) and `TestDockerMountedTools` (needs a populated tools root).

## Gate 2 and fixtures (2026-12-23, second run)

Same image. The source now also holds the agy fixes above.

### Docker behavior

| Check | How | Result |
| --- | --- | --- |
| Custom image `ENTRYPOINT`, direct exec | temporary image with a wrapper entrypoint and a stand-in `codex` script, run through `aicli-run` | the entrypoint ran; arguments with spaces and shell characters arrived unchanged |
| Stdin EOF through the attach stream | same image | the script read the whole prompt and saw end of input |
| `SIGTERM` before `SIGKILL` | same image; `--timeout 8s`, the script writes marker files | `SIGTERM` arrived; a script ignoring it was alive 2.9 s longer (grace 3 s) |
| Full turn with a read-only root | `docker run --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges`, writable `HOME` and workspace bind mounts | codex, claude and agy each ran a shell command and finished |
| Login files during those turns (gate 4, fresh tokens) | hash before and after | unchanged for all three |

The read-only root run used `docker run` directly: `ReadonlyRootfs` was not implemented in `sandbox/docker` then. It gives the input for the V23 default. Since 2026-12-25 it is an option, off by default; with it a container test covers the writable places, a login that is written back and the start of the three CLIs (`--version`). No model turn was run through the option.

Seen while checking, not fixed:

- After a timeout, output the CLI prints on `SIGTERM` is not captured: `sandbox/docker` copies the output before it stops the container. Fixed on 2026-12-25: the log stream ended with the time limit of the run, and now ends with the container.
- `run.json` reports `exit_code: 0` for a timed-out run, including one that was killed. `success` is false and `error_kind` is `timeout`. Fixed later on 2026-12-23: `run.json` now has the real exit code, or `-1`, and a `kill_reason`.

### Recorded fixtures

Scrubbed copies of real runs: identifiers replaced, the Claude init tool list, command list and rate-limit details cut down, the agy init tool list cut down. Each `*stream` package has a `TestRecordedRuns` over them.

| Case | codex 0.177.3 | claude 2.1.348 | agy 1.6.1 |
| --- | --- | --- | --- |
| success | yes | yes | yes, plus `agy-1.6.1-summary.json` (`--output-format json`) |
| refused or failed tool call | `refused`: a command failed inside codex's own sandbox | `denied` | `denied` |
| structured output | `schema` | `schema` | no option |
| authentication error (a made-up login) | `auth` | `auth` | `auth`, `auth-summary.json` |
| stream cut by a timeout | `cut` | `cut` | not recorded |
| quota error | not recorded | not recorded | not recorded |

- Schema delivery: `--output-schema` with a file works on codex, `--json-schema` with inline JSON works on claude. The other form of each was not tried.
- A refused claude call is counted (`tools_denied: 1`), a failed codex one is not (`tools_denied: 0`), as `codexstream` never sets `Denied`.

### Problems the recordings showed

Fixed in the working tree after the recordings, tests first; each was then rerun against the real CLI.

1. **A claude permission denial failed the run.** The `system`/`permission_denied` line carries `message` as a string where `claudestream` expected an object, so the line was skipped and `aicli-run` reported `incomplete_stream`. Now: `success: true`, `skipped_lines: 0`, `tools_denied: 1`.
2. **A dead agy login was not classified.** agy 1.6.1 answers `Eligibility check failed: ... oauth2: "invalid_grant"`; `aicli-run` reported `error_kind: exit`. `cli/agy` now matches that message as a confirmed auth failure: `error_kind: auth`, `auth_invalid: true`, in both `stream-json` and `json`.

3. **`aicli-auth check` could not tell that the same agy login was dead.** `Runner.Check` read the output only when the check command exited 0, and `agy models` exits 1. A non-zero exit is now read for a vendor-confirmed signature only; anything else stays inconclusive. Rerun: the refused login gives `auth_invalid`, a working agy login gives `ok`.

### Corrections after a code review (2026-12-23)

Covered by tests on the recordings and stand-in runtimes; not rerun against the real CLIs.

- `codex login status` ignores `CODEX_API_KEY`: with a key and no `auth.json`, codex 0.177.3 prints `Not logged in` and exits 1. Fix 3 above would have marked such an account invalid, so a non-zero exit of the check is now inconclusive for every account whose login is in the environment.
- The agy signature of fix 2 also matched a reply that quoted the error in a plain-text run. It now has to be a line that starts with `error:`, or the `error` field of the JSON summary.
- Codex's `Your access token could not be refreshed. Please log out and sign in again` is now a confirmed auth failure. Before, only the generic `401` was seen, which does not quarantine.
- A claude denial, which the result line repeats after the answer, no longer empties `final_message`.
- `agystream` hands the error of a failed result to the classifier, so a dead login is found when stderr is empty.
- A `-unified` login file in a session directory is removed before the run. One that the CLI writes during the run is returned as the refreshed login. Without a session directory it is still lost with the container: that agy writes a refreshed token under this name was not observed (gate 4).

## What Codex 0.177.3 offers the model (2026-12-23)

`codex features list` shows `browser_use`, `computer_use` and other tool features on by default, and the decoy of `verify-notools` has no canary for them. So the exact arguments of `openai_codex_notools` were run against a stand-in model server. Codex and the server shared one container of the same image, with `--network none`, no real login and no quota; only `openai_base_url` was added. The server answered the first request with 19 tool calls (shell, `exec`, patch, browser, computer use, tool search and suggestion, sub-agent, MCP resources and others) and the second with text. Each case ran with a made-up API key and a made-up ChatGPT login, with the same result.

| Arguments | Tools in the request | Forced calls | Canary program |
| --- | --- | --- | --- |
| the profile | none (`tools: []`) | all 19 refused as unsupported | did not run |
| the profile without `model_catalog_json` | `exec`, `wait`, `spawn_agent`, `sleep` and others | `exec` and `list_mcp_resources` were accepted | did not run |
| plain `codex exec` without a sandbox (control) | the same and more | `exec_command` ran | **ran** |

- `-c model_catalog_json` does load the private catalog: the request carried its instructions and its model. The catalog is what removes the tools; the `--disable` switches alone do not.
- `--disable js_repl` is accepted under `--strict-config`.
- Not covered: tools that a server would add for a real account, as there was no network. The live 5/5 run is the evidence for that.

## Codex 0.177.3 lists the account's models (2026-12-23)

Run with the owner's permission, with a file login (ChatGPT account), in the same image.

**Signal.** `model/list` answers with 15 built-in models, without an error, when nobody is signed in and when the backend refuses, fails, hangs or sends an empty list (each tried against a stand-in backend with no network). Codex writes `models_cache.json` only after an answer of the backend, and `fs/readFile` of the same app server returns it.

| Case | Models listed | `models_cache.json` |
| --- | --- | --- |
| stand-in backend sends 2 models | those 2 | the same 2 |
| backend sends an empty list | 15 built in | empty |
| 401, 500, no answer | 15 built in | none |
| no login, or an API key | 15 built in; the backend is not asked | none |
| **real login** | **13** (4 hidden), 1 page, 1.1 s | the same 13 |

The real list has `gpt-reserve`, which is not built in, and lacks `gpt-5.5` and the two `gpt-daybreak` models, which are. No prompt was sent, the server asked for no new tokens, it exited by itself, and the login file was unchanged.

**The whole path.** `aicli-run models refresh`, then `aicli-run ask "Reply with exactly: pong"`, with no provider or model chosen, the example's `model_rules` and **no `static_models`**: the list became live, 9 classified models were offered, and `gpt-6.2-sol` answered `pong` in one attempt (5.6 s, 213 tokens). The stored login was unchanged and stayed usable.

Not covered: an account on another plan, a token close to expiry, a list of several pages, and whether the reading counts against a rate limit.

## A job and a conversation through the client, Codex 0.177.3 (2026-12-23)

Same image, login and configuration as above: no static list, no `allow_unverified_jobs`, `gpt-6.2-sol` chosen by default. The workspace started empty.

| Step | Result |
| --- | --- |
| `aicli-run run --task` with a prompt to write a file with a shell command | the file was there with the right content; answer `done`; one attempt, 10.2 s, 38,975 tokens |
| `aicli-run conversation send`, first message: remember a word | `completed`, stored, 9.5 s |
| second message, in another process and container: which word? | the right word; same model, 8.0 s |
| afterwards | the stored login was unchanged; no login file in the session directory; no container left |

Seen in these runs:

- **Two messages were shown as one.** Text before and after a tool call was joined without a break in the terminal, in the web components and in the history handed to another provider. Fixed the same day, tests first.
- **Codex loaded the account's connected apps.** The session directory held a cache of 116 app tools from 8 connectors of the ChatGPT account, 19 of them marked destructive. `openai_codex` does not switch `apps` off (`openai_codex_notools` does). Whether the model could call them in these runs was not checked. The profile now passes `--disable apps`, in resumed runs too. One more real turn with it, in a new conversation, wrote its file, answered `done` (9.9 s, 37,712 tokens) and left no app cache.
- **Codex downloaded plugins by itself.** With the apps off, that session still held 4 plugins from OpenAI's curated list, 174 files, 4 of them `.mcp.json` or `.app.json`. Whether they were active was not checked. The profile now passes `--disable plugins` as well.
- **Both flags hold in a resumed session.** A new conversation of two real messages: the file was written, the second message got the remembered word, and after each of them there was no app cache and no plugin file.
- **Codex reports the tokens of the whole session.** In that conversation the second message is stored and shown with 63,398 tokens; Codex's own log gives 37,790 for the first and 25,608 for the second. `usage` in `turn.completed` is the running total of the thread, so every resumed Codex turn was overstated. Fixed the same day, tests first, with these two numbers as a test case: a turn shows the difference to the total before it. Not run again with a real login.
- **The prompt is read from a file (fixed for conversations, see [below](#the-example-with-three-real-logins-2026-12-23)).** The agent profiles tell the CLI to open the prompt file, so Codex starts every turn with a shell call, even when the message forbids tools, and says so in its answer. Jobs still do this.

## Records taken from these runs (2026-12-23)

`Evidence` in `cli/codex` and `cli/claude` now covers the versions of the base image. **Maintainer review is still pending**; no real login was used again for it.

| Profile and version | Recorded | From |
| --- | --- | --- |
| `openai_codex_notools`, 0.177.3 | `Text` | `verify-notools`, 5/5, and the section above |
| `openai_codex`, 0.177.3 | `Agent` | the shell command in the read-only root run, with the profile's sandbox flag |
| | `Stream`, `Schema` | the `aicli-run` turns and the `schema` recording |
| | `Resume` | the two turns with one session directory: the second one answered from the first |
| `claude_code`, 2.1.348 | `Agent`, `Stream`, `Schema` | the same kinds of run |

- The `Agent` runs used `docker run` with the restrictions listed above, not `aicli-run`.
- Not recorded, as it was not run: another model, effort or login on a resumed session, API keys, and Claude resume.
- The model list of `openai_codex` 0.177.3 is recorded as safe and live (section above). Claude still needs a static list; agy no longer does (see below).

## The example with three real logins (2026-12-23)

`make try` with the pinned image: Claude Code 2.1.348, Codex 0.177.3 and agy 1.6.1, one login file each, through the HTTP API and the web page.

| Checked | Result |
| --- | --- |
| Models | agy lists 8 and Codex 9 of their own; Claude uses the static list |
| Quota (Go API) | read from Codex and agy without an inference turn; Claude has no such probe |
| `Ask` by quality, provider and model | right route on Claude and Codex; refused as unsupported on agy |
| `Ask` told to create a file and read the machine | nothing read, no workspace made, on Claude and Codex. Claude Haiku wrote the text of a tool call into its answer; nothing ran |
| Jobs by quality and model | done on all three |
| Conversations | continued, and continued with another model, on all three; Claude to Codex and back, and agy to Codex to agy, kept the context |
| Sandbox | uid 1000, `/usr` not writable, no host `HOME`, no login file in the workspace, no container left |
| Two requests on one login | one after the other, or `busy` |

Found and fixed, tests first:

- **The internal instruction showed up in answers.** Conversations told the CLI to open a prompt file, and the CLIs talked about it. The message now goes over stdin.
- **Claude ran a message starting with `/` as its own command.** It is now sent as text.
- **Cached input was not counted** for Claude and agy.
- **agy could not hand a conversation over**, as it has no text mode for the summary. A short one (5 turns, 8,000 bytes) is now handed over word for word; a longer one is still refused.

Not covered: `claude-fable-5-2` (the account has no usage credits for it), effort levels, two real accounts of one provider, an exhausted quota, an expired login, API keys. `Evidence.Resume` of Claude and agy is not set yet: that is for the maintainer's review.

## The newest CLI versions (2026-12-24)

The base image moved to Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3, the latest releases that day. Run with one login file each, in that image, through the HTTP API of `make try` and with small programs that call the Go packages. **Maintainer review is still pending.**

| Checked | Claude Code 2.1.357 | Codex 0.180.0 | agy 1.6.3 |
| --- | --- | --- | --- |
| `verify-notools` | 5/5 | 5/5 | not run; `NoTools` stays `false` |
| Tools offered to the model, asked of a stand-in server without a network | not checked | none | not checked |
| `Ask`, low and high tier | done | done | no tool-free mode |
| Job with a shell command | done | done | done |
| Job with a JSON Schema and a tool | done | done | no option in the profile |
| Conversation of 4 messages, the third on another model | done | done | done |
| Message that starts with `/compact` | taken as text | taken as text | not recorded |
| Models | 4, the same signed out | 13 of the account (4 hidden), among them one that is not built in | 8 of the account |
| Quota | no command | read | read |

`Evidence` has these versions now, with `Resume` and `ResumeModel` on all three agent profiles.

Found and fixed, tests first:

- **A good agy login was set aside as dead.** After a token refresh agy leaves an empty `antigravity-oauth-token-unified-session` in the session directory and from then on reads the `-unified` file name alone, so the next message was signed out. 1.6.1 does the same. The profile names the marker (`CredentialMarkers`) and a run removes it first.
- **agy tokens were wrong.** Conversations added up the running total of the session, and jobs reported 0.
- **Codex 0.180.0 reports calls in a new `tool_call` item** that the decoder ignored, so a call without an item type of its own was invisible, also to `verify-notools`. It is shown now, unless it encloses a command that is reported itself.
- **Two CLIs could declare the same profile** and the later one won in silence. The registry now refuses to build.

Corrected in the guides after trying the flags on the binaries: `claude auth status` exits 1 when signed out, on 2.1.348 too (it was recorded as always 0); `claude` has no `-s`; `codex exec --effort high` and `-c model_reasoning_effort="high"` send the same request.

Not covered then: effort levels and moving a conversation to another provider or login ([later that day](#handing-a-conversation-over-2026-12-24)), API keys, an exhausted quota. `codex login status` still answers "logged in" after the server revoked the token; only a run shows it.

## Old versions taken out (2026-12-24)

Same image as above. `Evidence` now names only the version of the base image: Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3. The runs on 0.177.3, 0.179.0, 2.1.348, 2.1.353 and 1.6.1 stay described above and in [tasks.md](tasks.md), but no longer let a host run those versions without `AllowUnverifiedJobs`.

**`js_repl` is no longer switched off.** `codex features list` calls it `removed`. The no-tools profile was run with and without `--disable js_repl` against a stand-in server, without a network, with a key and with a ChatGPT login file: the requests were the same apart from IDs and times, `tools` was empty, and every call that the server forced was refused. `multi_agent` is only `deprecated` and still on by default, so it stays switched off.

**agy recorded again on 1.6.3**, seven short turns on `gemini-helium-low`: an answer, a resumed turn, a file read, a failed file read with a failed shell command, and an unknown conversation. They replace the recordings of 1.4.8.

**A session that is gone.** Asked to resume an ID that they do not have:

| | Claude Code 2.1.357 | Codex 0.180.0 | agy 1.6.3 |
| --- | --- | --- | --- |
| Exit code | 1 | 1 | 1 |
| Session named on stdout | the ID that was asked for | none | the ID that was asked for |
| Reason given | `startup_failure_reason: "resume_target_not_found"` | `no rollout found for thread id …`, on stderr | `conversation "…" not found` |

Found and fixed, tests first:

- **A lost Claude or agy session looked like an ordinary failure**, because the ID was repeated: the turn ended as `run_failed`, and the conversation could be continued for ever without ever working. The decoders no longer pass that ID on, and the turn ends as `session_expired`.
- **A dead login while resuming looked like a lost session** where the CLI names no session then (agy, recorded on 1.6.1): the conversation was closed although a new sign-in would have been enough. A run that failed for a reason of its own no longer counts as a lost session.

Not covered: a lost session with a login (Claude and Codex were asked without one), and the same with a login that was refused.

## Handing a conversation over (2026-12-24)

Same image and versions as above. The behavior is described in [conversation-handover](../conversation-handover/specs.md).

**Effort levels.** Claude Code 2.1.357 (`claude-opus-5-6`, `claude-sonnet-5-6`, `claude-haiku-5-5`) and Codex 0.180.0 (`gpt-6-luna`) were run against a stand-in server without a network. Each of `low`, `medium`, `high`, `xhigh` and `max` was in the request of the first run and of a resumed one. A resumed run without an effort sent `medium` again. How much a level changes an answer was not measured.

**Login formats.** For the five logins of the example's store, a program printed field names and yes or no, never a value: every secret matched a format that its adapter declares.

**One conversation with real logins**, through the HTTP API of the example:

| Message | Ran on | `history` | Result |
| --- | --- | --- | --- |
| Remember a word and a file name | Codex, `gpt-6-luna`, `low` | – | done |
| An arithmetic question | the same session, `high` | – | done |
| Which word? | the same session, `low` again | – | the right word |
| Which word, file and question? | Claude Code, `claude-haiku-5-5`, `low` | `complete` | all three right |
| Which word and file? | agy, `gemini-helium-low` | `complete` | both right |
| Which word? | the same agy session | – | right |

Asking for another login failed as it should: `login_unavailable` on Claude, which has only one, and `quota_exhausted` on agy, whose other login had used up its quota. No answer, event or export named an account.

Not covered: going on under another login with real logins, because no CLI had two that worked (simulated CLIs only); a summary and `partial` with real CLIs (tests only).

## Release checks (2026-12-25)

Commit `d84f550`, image `aicli/base:claude2.1.357-codex0.180.0-agy1.6.3-uid1000`, Docker server 29.10.2. No real login was used.

| Check | Result |
| --- | --- |
| `make verify` | pass |
| `make test-docker` | no failure, 2 skips: `TestDockerCrashWorker` (helper process of another test) and `TestDockerMountedTools` (needs a populated tools root) |

Both passed again later that day on `2fa50b5` with the uncommitted fixes for output on `SIGTERM`, `ReadonlyRootfs` and the note about installed CLIs, with the same two skips.

**`TestRuntime_PruneOrphaned` no longer depends on what else is on the daemon.** With one stopped aicli container of another run it failed (`PruneOrphaned = 2, want 1`) and removed that container. This confirms the cause that was inferred on 2026-12-23. The test now prunes only containers with a label of its own. Five runs beside such a container passed and left it alone.

## Upgrade and rollback with the released commands (2026-12-25)

`aicli-auth` built from the tag `v0.4.1` and from `d84f550`, a private `HOME` and a made-up Codex login.

| Step | Result |
| --- | --- |
| `v0.4.1` stores the login in `~/.aicli/accounts` | listed as `ok` |
| new version, default place | an empty list; it uses `~/.aicli/v2/accounts` |
| new version pointed at the old store, with `--store` and with `AICLI_ACCOUNT_STORE` | refused, exit 1 |
| signing in again on the new version | listed as `ok` |
| back to `v0.4.1` | its login is still listed as `ok` |
| `v0.4.1` pointed at the new store | an empty list, nothing changed |

The old store had the same files, modes, times and contents after each step of the new version. An old store that is **empty** is not refused: the new version takes it over and marks it.

Not covered: an application that embeds aicli, and conversations (`v0.4.1` has no command that stores them).

## The release gate on the pinned versions (2026-12-25)

Run with the owner's permission and the stored logins, through `aicli-run` built from `d84f550` with uncommitted changes that do not touch these paths. Same image as above. The configuration had the example's `model_rules`, no provider list, no settings, no `allow_unverified_jobs` and **no `static_models`**, and a new state directory.

| Step, Codex 0.180.0 with a file login | Result |
| --- | --- |
| `models refresh`, then `models list` | the account's own list; the classified models are offered |
| `ask "Reply with exactly: pong"` | `pong` from `gpt-6.2-sol`, one attempt |
| the same with `--tier low` | `pong` from `gpt-6-luna`, one attempt |
| the same with `--provider agy`, whose model list had just been refreshed | refused before a start: `unsupported_capability` |
| afterwards | the stored login has the same revision and is usable; no container left |

The tool-free evidence for this version is the 5/5 run of `verify-notools` on [2026-12-24](#the-newest-cli-versions-2026-12-24); it was not repeated. The login was stored earlier.

- **A tool installed on the host replaces the one of the image.** The first try was refused, because `~/.aicli/tools` had Codex 0.175.0, which has no record. The run above used an empty `AICLI_TOOLS_ROOT`. The terminal now names the installed versions beside such an error.
- **Gemini on the agy login whose group rests was not started.** The attempt of 2026-12-24 had set `gemini-helium-low` itself to rest until 2026-12-25 08:43 UTC. `aicli-auth list` showed only the resting group; it shows every rest now. The group rests until 09:44 UTC, so the check is possible between these times.

## Still open

| Gate | Missing |
| --- | --- |
| 1 | Fixtures for a quota error on Claude and Codex (agy 1.6.3 has them: `agy-1.6.3-quota*.jsonl`); agy stream cut. |
| 1 | agy: record a `LoginCommand` for a machine with a browser (`agy login --no-browser` is recorded as `RemoteLoginCommand`); record a refused call of a tool other than the shell. `antigravity_notools` stays `NoTools: false`. |
| 4 | What Claude and Codex write when a token has expired. |
| All | Maintainer review of this record and approval. |

Mismatched host and image UIDs were not run again; [tasks.md](tasks.md) records them as unsupported (2026-12-19).
