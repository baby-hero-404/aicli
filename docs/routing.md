# Prompts without naming a CLI: the client

`aicli.Client` answers a prompt, runs a job or keeps a conversation on whichever of the host's CLIs,
models and logins may serve it. The caller sends the prompt alone, or adds what must hold. The same client
is behind the Go calls, the [terminal commands](#terminal), the [HTTP API](#http) and the
[web components](#web), so all of them choose, refuse and explain alike.

> **What works with a real CLI today.** Only what was recorded on that exact CLI version, and all records
> are of logins kept in files: an API key has none.
>
> - Prompts: Claude Code 2.1.357 and Codex 0.180.0, the one version that each profile is pinned to. agy
>   has no tool-free mode.
> - Jobs: Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3; a job with a schema on the first two CLIs.
>   Other versions, older ones too, and API keys need `AllowUnverifiedJobs`. A schema is never sent to
>   agy, whose profile has no option for it.
> - Conversations: continuing one after its first message is recorded on the same versions, also with
>   another model, and on the first two CLIs with another effort. Everything else needs `AllowUnverifiedJobs`.
>   Going on under another login or provider starts a new session that is told the history.
> - Effort: `low` to `max` on Claude Code 2.1.357 and Codex 0.180.0. Every level was seen in the request; how
>   much it changes the answer was not measured. agy has no separate effort: its models carry it in their
>   names, such as `-low` and `-high`, so choose another model instead.
> - Model lists: Codex 0.180.0 and agy 1.6.3 with a login file list their own models. For every other
>   CLI, version and API keys a host must supply [a static list](models.md#a-static-list). The rules that classify the models
>   always come from the host. Without a list, or without rules, a call fails with `catalog_unavailable`.
>
> With real logins this client was run on Claude Code 2.1.357, Codex 0.180.0 and agy 1.6.3 (2026-12-24):
> prompts (not on agy), jobs, and conversations that were continued, given another model or effort, and moved
> from one provider to the next. Moving one to another login was run only with simulated CLIs. See
> [the evidence](openspecs/aicli-v0.4/evidence.md#handing-a-conversation-over-2026-12-24).

## Set-up

```go
models, err := discovery.New(discovery.Config{Accounts: store, Cache: cache, Runner: runner, Rules: rules, Static: lists})
client, err := aicli.NewClient(aicli.Config{
    Runner:   runner,               // *run.Runner
    Accounts: models.Watch(store),  // account.Store
    Models:   models,
    Providers: []aicli.Provider{    // in the host's order of preference; aicli.BuiltinProviders() has all
        {Name: "claude", Text: "claude_code_notools", Agent: "claude_code"},
        {Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"},
    },
    Identity:    whoCalls,          // from ctx, on every call; see aicli.ContextWithSubject
    Permissions: whatTheyMayUse,    // nil: every provider with its reviewed models
    Policy:      policy,            // routing/filestore: the policy and callers' preferences; nil: none are saved
    Workspace:   taskOf,            // task key -> workspace, image, network, time limits
    Conversations: &conversation.Config{
        Store:   conversations,     // conversation/filestore, memstore or your own RoutingStore
        Routing: &conversation.Routing{StateRoot: "/var/lib/myapp/sessions", Transfer: transfer},
    },
})
defer client.Close(ctx)
```

`aiclimock` gives tests a client whose CLIs are fakes.

## Asking

```go
res, err := client.Ask(ctx, prompt)
res, err = client.Ask(ctx, prompt, aicli.WithTier(model.High))
res, err = client.Ask(ctx, prompt, aicli.WithModel("atlas"), aicli.WithEffort(model.EffortHigh))
res, err = client.Ask(ctx, prompt, aicli.WithProvider("codex"), aicli.WithProviderFallback(true))
res, err = client.RunTask(ctx, "repo", "Fix the failing test", onEvent)
```

- **An option binds.** The call uses exactly that or fails, unless the matching fallback is allowed. Two
  options that cannot hold together are a `selection_conflict`.
- **Saved settings only order what is left.** From the strongest: the call, the conversation, the caller's
  preferences, the administrator's policy, the host's `Settings`, the library (medium quality, then high,
  then low). A preference that does not fit the call is dropped and named in `Result.Dropped`.
- **`Ask` goes on** to another login, model or provider only after a quota limit or a login that is surely
  dead, at most 16 times. Any other failure is returned, because the prompt may have been worked on.
  **A job is never started twice.**
- **Some models run only when a call names them**, today `claude-fable-*`: see
  [models](models.md#models-that-run-only-when-named).
- **A limit that models share rests all of them.** When agy says that the limit of its Claude and GPT models is used up,
  none of them is started on that login until the reset, and its Gemini models go on. The Gemini models rest together in the same way.
- A free login on another permitted model of the same provider is used before waiting for a busy one. A
  lower quality is used only when it was allowed and quota, not a busy login, is the reason.
- A read-only task gets its files at `/source`, mounted read-only, and an empty directory to work in; one
  sentence about that is added to the prompt. Such a task cannot be a conversation.
- `Result.Route` says what served the call and `Result.Requested` what was asked for.

`Ask`, `Run` and the rest return `*routing.Error`. `Kind` is stable, `Detail` a fixed sentence that is
safe to show, and `Err` for your logs only. The [table of kinds](openspecs/prompt-routing/specs.md#error-kinds)
gives the HTTP status and exit code of each.

### What was tried

`Result.Attempts` lists every start of a CLI in order: provider, model, when, how long, and the kind of error
that made the call move on. It is complete beside an error too. It names no account.

`Config.Logger` gets the same with the account, and discards by default. The records of one `Ask`, `Run` or
turn share a `run_id`, and over HTTP also the [request ID](conversation.md#request-ids):

| Record | Level | Says |
|---|---|---|
| `routing: planned` | debug | how many `candidates`, the `fallbacks` with the settings layer that allowed each, why logins were `skipped`; or the `reason` why there is no plan |
| `dispatch: attempt` | info, warn if it failed | `attempt`, `provider`, `model`, `cli_version`, `account_id`, `lease_id`, `duration_ms`, `lease_wait_ms`; `reason`, `detail` and `err` of a failure |
| `dispatch: passed over` | info | the `provider` whose logins were left without starting a CLI, and the `reason`: `busy`, `quota_exhausted` (they rest), `login_unavailable`, ... |

What a run did to its login (a cooldown, a quarantine, a refresh) is in
[`account: state`](accounts.md#records-of-a-logins-state), with the same `run_id`.

`lease_id` is the label `aicli.lease` of the Docker container that ran the attempt. No record holds a prompt, an
answer, CLI output or a session ID.

## Conversations

```go
c, err := client.NewConversation(ctx, aicli.ConversationSettings{Task: "repo"}, aicli.WithProvider("codex"))
turn, repeated, err := c.Send(ctx, "Start with the tests", messageID) // returns when the turn is recorded
turn, err = c.Wait(ctx, turn.ID)                                      // aicli.TurnError(turn) says why it failed
route, err := c.SwitchProvider(ctx, aicli.WithProvider("claude"))     // the next message goes there
route, err = c.SwitchLogin(ctx, "")                                   // or to another login of the provider
```

- The options at creation bind the conversation. A message may choose another model or effort of the same
  provider, for itself only, unless `LockModel` or `LockEffort` was set.
- `Send` with a message ID that was used before returns that turn and starts nothing. This is checked
  before the options, so a repeated message never fails because a choice expired meanwhile.
- A caller who may no longer use the route gets `forbidden`; somebody else's conversation is `not_found`.
- **Another provider** (`SwitchProvider`) starts a new session with [the history](#what-a-new-session-is-told)
  and access to the workspace. `Transfer.Grant` decides whether it may, when the switch is asked for and again
  before anything is sent.
- **Another login** of the same provider (`SwitchLogin`) works the same way and needs `Transfer.Logins`. It
  happens only when somebody asks for it, never because a limit was reached: vendors restrict working around
  their limits, so that decision is a person's. `""` takes any other login that is free; an account ID takes that one
  or fails. The provider, model and effort stay.
- `Routing.MoveLogins` is something else: it copies the CLI's own session files to another login without
  being asked. It needs a record that the CLI can continue a session that way, and no CLI has one.
- With the `auto_switch` setting a conversation moves by itself when no login of its provider has quota or
  works any more, unless its provider was chosen strictly or the host's `ForbidProviderFallback` is on.
- If the new provider or login fails on the first message before it used a tool (the text is too long for it,
  it has no quota), the conversation goes back to where it was. The turn is kept as failed and is not sent again.
- Run `client.ConversationService()` in the [janitor](../README.md#automatic-background-housekeeping--janitor)
  as `Conversations` and `Sessions`. Do not make the session directory a root of `Filesystem`: a session
  can hold the only valid copy of a login's token.

A store of your own implements `conversation.RoutingStore` and passes `storetest.Run` and
`storetest.RunRouting`. `conversation/filestore` serves one machine with several processes and keeps the
history as plain text, readable by its user only.

### What a new session is told

The history is the text that aicli stored: what the user wrote and what the assistant answered. The old CLI
session is never handed over, and neither is a model's reasoning, which aicli does not store. The last event of
the first turn says in `meta.history` what was sent:

| `history` | When | What the new session gets |
|---|---|---|
| `complete` | Everything fits into `Transfer.MaxBytes` (default 64 KiB) | Every message, word for word. No model is called for it. |
| `summary` | It does not fit | A summary of the oldest part, made by the provider the conversation was on, and the latest messages word for word |
| `partial` | It does not fit and there is no summary: the call failed, or the CLI has no tool-free mode (agy) | The latest messages that fit, and a sentence that older ones are missing |

- A turn that failed or was cancelled is included and marked as not finished.
- `Transfer.NeedSummary` fails the message with `summary_unavailable` instead of sending `partial`.
- `Transfer.MaxTurns` also limits how many turns are sent word for word (default: no limit).
- `Transfer.IncludeTools` adds one short line for each use of a tool. It is off because such a line can quote a file.
- `Transfer.Summarize` replaces the built-in summary, for example with a model of your own.
- Every known secret and session ID is removed from the text. If that cannot be guaranteed, nothing is sent:
  the message fails with `transfer_refused` and the conversation stays where it is. This happens when a login
  is gone or was refreshed and held something in a format that its CLI's adapter does not know.

## Terminal

`aicli-run` has the commands `ask`, `run`, `conversation create|send|switch`, `models list|refresh`,
`policy show|set` and `preferences show|set`. They take everything else from a configuration file
(`--config` or `AICLI_CONFIG`), which says as whom the terminal acts and what it may use. Whoever can write
that file decides this, so keep it in the administrator's hands.

```json
{
  "subject": {"user": "me", "admin": true},
  "account_store": "/home/me/.aicli/v2/accounts",
  "state": "/var/lib/aicli-me",
  "image": "aicli/base:latest",
  "providers": [{"name": "codex"}, {"name": "claude"}],
  "tasks": {"repo": {"workspace": "/srv/repo", "timeout": "30m"}},
  "switch_to": ["claude"],
  "allow_unverified_jobs": true,
  "model_rules": [{"cli": "codex", "id": "MODEL-ID", "canonical": "NAME", "tier": "high"}],
  "static_models": [{"cli": "codex", "version": "0.180.0", "models": [{"id": "MODEL-ID"}]}]
}
```

```bash
export AICLI_CONFIG=/etc/aicli/me.json
aicli-auth --models /var/lib/aicli-me/models login --profile openai_codex --id codex-1
aicli-run models list                             # for ask; --for jobs or --for chat for the others
aicli-run ask --tier high "Summarize: ..."        # or pipe the prompt
aicli-run run --task repo "Fix the failing test"
id=$(aicli-run conversation create --task repo)
aicli-run conversation send "$id" "Start with the tests"   # waits; Ctrl-C cancels the turn
aicli-run conversation switch --provider claude "$id"      # the next message goes to claude
aicli-run conversation switch --login other "$id"          # or to another login; or name the account
aicli-run preferences set tier=high tier_fallback=true
aicli-run preferences set --reset tier
```

- `state` must lie outside your home directory: it holds CLI sessions, and nothing from a home is ever
  mounted. It must be new, or one that these commands made.
- `aicli-auth --models` tells the model lists about a sign-in. Without it a new login is not offered the
  `static_models`.
- `switch_to` lists the providers that a conversation may move to. `--login` needs no setting: the accounts are
  your own. `send` says on stderr what a new session was told, and `send --json` has it as `history`.
- `policy set` and `models refresh` of shared accounts need `"admin": true`.
- Exit status: 0; 2 for `invalid_request`, `selection_conflict` and mistakes in the command or the
  configuration; 1 for everything else. A failed `ask` or `run` lists its attempts, and `-v` logs to stderr. The answer goes to stdout, the route and errors to stderr;
  `--json` prints one object.

`aicli-run --profile ... -- ARGS`, which runs one CLI with the login in your home, works as before: see
[aicli-run.md](aicli-run.md). It knows nothing of the policy.

## HTTP

```go
h, err := httpapi.NewHandler(httpapi.Config{Client: client, Subject: subjectOfRequest, AllowedOrigins: origins})
```

The client's `Identity` is then `aicli.SubjectFromContext`. A subject without `UserID` is `unauthenticated`.

| Method and path | Body or query | Result |
|---|---|---|
| `GET /models` | `for=ask` (default), `jobs` or `chat` | what the caller may choose for that kind of call, with keys |
| `POST /ask` | `{prompt, profile?, selection?}` | `{text, requested, route, attempts, dispatches, elapsedMs, ...}` |
| `POST /runs` | `{task, prompt, profile?, selection?}` | the same |
| `GET`, `PATCH /routing/preferences`, `/routing/policy` | `{revision, set?, reset?}` | `{revision, settings, effective, sources, editable}` |
| `POST /conversations` | `{task, title?, profile?, selection?, lockModel?, lockEffort?}` | `201` conversation with its `route` |
| `POST /conversations/{id}/messages` | `{message, clientMessageId, profile?, selection?}` | `202` turn; `200` if it was sent before |
| `POST /conversations/{id}/switch` | `{selection}` or `{anotherLogin: true}` | `202` conversation with `switchTo` or `anotherLogin` |

Listing, reading, cancelling, events, the stream and the export are those of
[conversation.md](conversation.md#http-api).

With `anotherLogin` the server picks the login: no answer, event or error names an account. A conversation has
`canSwitchLogin` when the host allows the request and a first message was sent; it does not say that another login exists. If
none does, the request fails with `login_unavailable`, and with `quota_exhausted` when the others rest.

`selection` is `{provider, model, tier, effort, rawEffort, fallbacks[]}`, and its values are **keys** from
`GET /models`, never names. A key is good for the caller it was made for, for 15 minutes, and until a
model list, setting or permission changes; then it is `choice_expired` and the client fetches new ones. Set
the same `Config.ChoiceKey` on every instance. Unknown fields are refused, and nothing else that a client
sends reaches a CLI. Each fallback in the list has a `key` that allows it for the request and a `denyKey` that
forbids it; put at most one of the two in `fallbacks`. With neither, the saved settings decide. A fallback that
the host forbids is not listed. Errors are `{"error": {"code", "message", "requestId"}}` with the kind as the code, and
`Retry-After` when somebody said when quota returns. Besides the kinds there is only `origin_not_allowed`.
A failed `/ask` or `/runs` that started a CLI also has `attempts` beside `error`.
[Request IDs](conversation.md#request-ids) lead from an answer to the server's log.

`Config.Service` with `Authenticate` still serves conversations with a fixed profile; a handler has one or
the other.

## Web

`@aicli/ui/react` has `AskPanel`, `RoutePicker` with `useChoices`, `RoutingSettingsEditor`
(`scope="preferences"` or `"policy"`), and routed forms of the components there were: give
`ConversationList` the `tasks` that can be worked on, and `Conversation` shows the route, the choice for the next
message, the switch to another provider or login, and what a new session was told. `@aicli/ui/client` has the
calls: `choices`, `ask`, `run`, `settings`, `conversations.switchProvider`, `conversations.switchLogin`, and
`selectKeys`, which turns remembered names into current keys.
The components only filter what the server offers; the rules stay on the server.

Use `<AskPanel />` for a single question, `<AskPanel task={{ key: "workspace", label: "Workspace" }} />`
for a dedicated job on that host task, or pass `tasks` for a choice between answers and jobs.
An optional `examplePrompt` offers an editable draft without sending it.

`AskPanel` lists what was tried, collapsed, when a request failed after a start or needed more than one.
`AskPanel` starts on **Prompt only**; a new routed conversation starts on **Automatic**.
Neither needs to load the list of choices. **By quality** sends only the tier you select.
**Advanced** starts with that tier, then keeps its own draft for provider, model or quality,
reasoning effort and fallbacks, each on **Default** (the saved settings), **Allow** or **Never**. Only the active mode applies. The answer shows
**Requested** and **Used** from the server, even if you have since changed the form.

## Moving an installation

Accounts, model lists, settings, conversations and sessions live in directories with a marker of their
format. A directory from an older version, or with anything else in it, is refused before it is changed.

1. Stop taking requests; let running turns end or mark them interrupted; stop the old processes and their
   cleanup jobs.
2. Start the new binaries and web assets together, with new directories. Leave the old ones as they are.
3. Sign in again, then check one prompt and one job.

To go back, stop the new processes and start the old binaries on the old directories. Logins that the CLIs
have renewed since may need a new sign-in there. New conversations stay in the new directories and are not
readable by the old version.
