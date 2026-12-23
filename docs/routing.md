# Prompts without naming a CLI: the client

`aicli.Client` answers a prompt, runs a job or keeps a conversation on whichever of the host's CLIs,
models and logins may serve it. The caller sends the prompt alone, or adds what must hold. The same client
is behind the Go calls, the [terminal commands](#terminal), the [HTTP API](#http) and the
[web components](#web), so all of them choose, refuse and explain alike.

> **What works with a real CLI today.** Only what was recorded on that exact CLI version, and all records
> are of logins kept in files: an API key has none.
>
> - Prompts: Claude Code 2.1.348 only. They run on the one version their profile is pinned to, and the
>   version that Codex is pinned to (0.177.3) has no tool-free check on record.
> - Jobs: Claude Code 2.1.353, Codex 0.179.0, agy 1.6.1; a job with a schema on the first two. Others, and
>   API keys, need `AllowUnverifiedJobs`. A schema is never sent to agy, whose profile has no option for it.
> - Conversations: continuing one after its first message has no record on any CLI, so it needs
>   `AllowUnverifiedJobs`. Moving one to another login is refused for lack of a record; moving it to another
>   provider works, except after its login changed.
> - No CLI has a recorded way to prove its model list, so a host must supply [a static
>   list](models.md#a-static-list) and the rules that classify it; without them every call fails with
>   `catalog_unavailable`.
>
> No run with a real login has been recorded for this client yet.

## Set-up

```go
models, err := discovery.New(discovery.Config{Accounts: store, Cache: cache, Runner: runner, Rules: rules, Static: lists})
client, err := aicli.NewClient(aicli.Config{
    Runner:   runner,               // *run.Runner
    Accounts: models.Watch(store),  // account.Store
    Models:   models,
    Providers: []aicli.Provider{    // in the host's order of preference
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
- A free login on another permitted model of the same provider is used before waiting for a busy one. A
  lower quality is used only when it was allowed and quota, not a busy login, is the reason.
- A read-only task gets its files at `/source`, mounted read-only, and an empty directory to work in; one
  sentence about that is added to the prompt. Such a task cannot be a conversation.
- `Result.Route` says what served the call and `Result.Requested` what was asked for.

`Ask`, `Run` and the rest return `*routing.Error`. `Kind` is stable, `Detail` a fixed sentence that is
safe to show, and `Err` for your logs only. The [table of kinds](openspecs/prompt-routing/specs.md#error-kinds)
gives the HTTP status and exit code of each.

## Conversations

```go
c, err := client.NewConversation(ctx, aicli.ConversationSettings{Task: "repo"}, aicli.WithProvider("codex"))
turn, repeated, err := c.Send(ctx, "Start with the tests", messageID) // returns when the turn is recorded
turn, err = c.Wait(ctx, turn.ID)                                      // aicli.TurnError(turn) says why it failed
route, err := c.SwitchProvider(ctx, aicli.WithProvider("claude"))     // the next message goes there
```

- The options at creation bind the conversation. A message may choose another model or effort of the same
  provider, for itself only, unless `LockModel` or `LockEffort` was set.
- `Send` with a message ID that was used before returns that turn and starts nothing. This is checked
  before the options, so a repeated message never fails because a choice expired meanwhile.
- A caller who may no longer use the route gets `forbidden`; somebody else's conversation is `not_found`.
- **Another login** of the same provider takes over (`Routing.MoveLogins`) only with a record that the CLI
  can continue a session that way, and after the copied session files were searched for secrets.
- **Another provider** gets a summary, the latest messages (5 exchanges, 8000 bytes) and access to the
  workspace; never the old session. `Transfer.Grant` decides whether it may, when the switch is asked for
  and again before anything is sent. Every known secret and session ID is removed from the text, and if that cannot be
  guaranteed the switch fails with `transfer_refused` and the conversation stays where it is.
- With the `auto_switch` setting a conversation moves by itself when no login of its provider has quota or
  works any more, unless its provider was chosen strictly or the host's `ForbidProviderFallback` is on.
- If the new provider fails on the first message before it used a tool (the text is too long for it, it has
  no quota), the conversation goes back to where it was. The turn is kept as failed and is not sent again.
- Run `client.ConversationService()` in the [janitor](../README.md#automatic-background-housekeeping--janitor)
  as `Conversations` and `Sessions`. Do not make the session directory a root of `Filesystem`: a session
  can hold the only valid copy of a login's token.

A store of your own implements `conversation.RoutingStore` and passes `storetest.Run` and
`storetest.RunRouting`. `conversation/filestore` serves one machine with several processes and keeps the
history as plain text, readable by its user only.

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
  "static_models": [{"cli": "codex", "version": "0.179.0", "models": [{"id": "MODEL-ID"}]}]
}
```

```bash
export AICLI_CONFIG=/etc/aicli/me.json
aicli-auth --models /var/lib/aicli-me/models login --profile openai_codex --id codex-1
aicli-run models list
aicli-run ask --tier high "Summarize: ..."        # or pipe the prompt
aicli-run run --task repo "Fix the failing test"
id=$(aicli-run conversation create --task repo)
aicli-run conversation send "$id" "Start with the tests"   # waits; Ctrl-C cancels the turn
aicli-run preferences set tier=high tier_fallback=true
aicli-run preferences set --reset tier
```

- `state` must lie outside your home directory: it holds CLI sessions, and nothing from a home is ever
  mounted. It must be new, or one that these commands made.
- `aicli-auth --models` tells the model lists about a sign-in. Without it a new login is not offered the
  `static_models`.
- `policy set` and `models refresh` of shared accounts need `"admin": true`.
- Exit status: 0; 2 for `invalid_request`, `selection_conflict` and mistakes in the command or the
  configuration; 1 for everything else. The answer goes to stdout, the route and errors to stderr;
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
| `GET /models` | `for=ask` (default) or `jobs` | what the caller may choose, with keys |
| `POST /ask` | `{prompt, profile?, selection?}` | `{text, requested, route, dispatches, elapsedMs, ...}` |
| `POST /runs` | `{task, prompt, profile?, selection?}` | the same |
| `GET`, `PATCH /routing/preferences`, `/routing/policy` | `{revision, set?, reset?}` | `{revision, settings, effective, sources, editable}` |
| `POST /conversations` | `{task, title?, profile?, selection?, lockModel?, lockEffort?}` | `201` conversation with its `route` |
| `POST /conversations/{id}/messages` | `{message, clientMessageId, profile?, selection?}` | `202` turn; `200` if it was sent before |
| `POST /conversations/{id}/switch` | `{selection}` | `202` conversation with `switchTo` |

Listing, reading, cancelling, events, the stream and the export are those of
[conversation.md](conversation.md#http-api).

`selection` is `{provider, model, tier, effort, rawEffort, fallbacks[]}`, and its values are **keys** from
`GET /models`, never names. A key is good for the caller it was made for, for 15 minutes, and until a
model list, setting or permission changes; then it is `choice_expired` and the client fetches new ones. Set
the same `Config.ChoiceKey` on every instance. Unknown fields are refused, and nothing else that a client
sends reaches a CLI. Errors are `{"error": {"code", "message"}}` with the kind as the code, and
`Retry-After` when somebody said when quota returns. Besides the kinds there is only `origin_not_allowed`.

`Config.Service` with `Authenticate` still serves conversations with a fixed profile; a handler has one or
the other.

## Web

`@aicli/ui/react` has `AskPanel`, `RoutePicker` with `useChoices`, `RoutingSettingsEditor`
(`scope="preferences"` or `"policy"`), and routed forms of the components there were: give
`ConversationList` the `tasks` that can be worked on, and `Conversation` shows the route, the choice for the next
message and the provider switch by itself. `@aicli/ui/client` has the calls: `choices`, `ask`, `run`,
`settings`, `conversations.switchProvider`, and `selectKeys`, which turns remembered names into current keys.
The components only filter what the server offers; the rules stay on the server.

Use `<AskPanel />` for a single question, `<AskPanel task={{ key: "workspace", label: "Workspace" }} />`
for a dedicated job on that host task, or pass `tasks` for a choice between answers and jobs.
An optional `examplePrompt` offers an editable draft without sending it.

`AskPanel` starts on **Prompt only**; a new routed conversation starts on **Automatic**.
Neither needs to load the list of choices. **By quality** sends only the tier you select.
**Advanced** starts with that tier, then keeps its own draft for provider, model or quality,
reasoning effort and permitted fallbacks. Only the active mode applies. The answer shows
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
