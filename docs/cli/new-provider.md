---
name: cli-new-provider
description: Research sheet and work order for adding a new agent CLI (provider) to aicli - what to find out about it, where each answer goes, and what stops working without it.
category: internal-skill
tags:
  - adapter
  - provider
  - research
  - checklist
---

# Adding a new provider

A provider is one agent CLI, such as `claude`, `codex` or `agy`. This page says what to find out about a
new one before writing code, and where each answer goes. [adapters.md](adapters.md) describes the
interfaces themselves.

## How a provider plugs in

| Part | What it is | Where |
| --- | --- | --- |
| Profile | Data: command, arguments, login files, state directories | `cli/<name>/<name>profile` |
| Adapter | Behavior: three required methods, plus one small interface per feature | `cli/<name>` |
| Stream decoder | Turns the CLI's output lines into aicli events | `cli/<name>/<name>stream` |
| Login probes | Ask the CLI for models and quota without running a model | `cli/<name>/<name>models` |

There is no base class to inherit from. The three required methods are `Name`, `OutputFormat` and
`ParseVersion`. For everything else, an adapter implements the interface of each feature that its CLI
really has. A feature whose interface is missing is refused before anything starts.

```go
type Adapter struct{}

var (
    _ cli.Adapter       = Adapter{} // required
    _ cli.ModelSelector = Adapter{} // one line per feature that this CLI has
)
```

## What each feature needs

There are two ways to run a CLI. `run.Runner` starts a profile that you name. `aicli.Client` (behind the
page, `aicli-run ask` and the HTTP API) chooses the login and model, so it needs more.

| Feature | Adapter and profile | Recorded for the exact version | Model list and rules | Sheet |
| --- | --- | --- | --- | --- |
| `run.Runner`, plain text at the end | the three required methods | nothing | no | A, B, C |
| `run.Runner` with live output | + `Streamer`, `OutputDecoder` | nothing | no | + D |
| Job through the client | + `ModelSelector` | `Agent`, `Stream` | yes | + E (models) |
| Chat through the client | + `Resumer` | + `Resume` (`ResumeModel` to change model) | yes | same |
| Answer in a JSON Schema | + `SchemaDeliverer`, `OutputSchemaFlag` | + `Schema` | as the feature it is used with | C |
| Ask through the client | `ModelSelector`, a `RoleText` profile with `NoTools` and `PinnedVersion` | `Text` | yes | + F |
| Model list of a login | `ModelLister` | `ModelEvidence` | it is the list | E |
| Quota of a login | `QuotaReader` | `QuotaVerified` | no | E |

- Every profile has a `Role`: `RoleAgent` for jobs and chats, `RoleText` for prompts without tools. The role says
  what a profile is for, `NoTools` that it was proven to run no tool. `routing.Operation` has the needs of each feature.
- A job always needs the event stream, even when nobody listens: plain text does not tell the answer from
  the rest.
- The host can let jobs and chats run without the record (`AllowUnverifiedJobs`). Ask has no such switch.
- "Model list" can be the login's own or a static one from the host. "Rules" say which tier a model is.
- Model list and quota depend on neither jobs nor each other. A useful order is job, chat, account, Ask.

## Research sheet

Copy this section into `docs/openspecs/<name>-provider/` and fill it in. Answer from the real binary and
note its exact version. `--help` (including subcommands such as `exec resume`, `auth status`, `mcp add`,
`acp`) and vendor documentation say what to try; they are not an answer.

### A. Program and version

| Find out | Goes to | Without it |
| --- | --- | --- |
| Command name, the name to show on a page, and the output of `--version` | `Profile.Command`, `DisplayName`, `ParseVersion` | no adapter |
| How it is installed: npm package, or a download with a checksum | `Installer` (`ToolSpec.NPMPackage` or `Manifest`), `docker/base/Dockerfile` | cannot be installed |
| How to switch its self-update off | `ToolSpec.Env`, `ENV` in the Dockerfile | the version changes by itself |

### B. Login

| Find out | Goes to | Without it |
| --- | --- | --- |
| Login command, and the one for a machine without a browser | `LoginCommand`, `RemoteLoginCommand` | no sign-in from the page |
| Does it print a link, show a code, or ask for one? Which host is the link on? How long is a code valid? | `Profile.SignInHosts`, exact host names; `web/src/client/login.ts` if the wording is new | the link is not offered |
| Which files hold the login? Does it use the system keyring instead? | `CredentialFiles`, `CredentialAliases` | a login cannot be reused |
| Every directory it writes to, and the variable that moves them | `StateDirs`, `StateEnv` | accounts can leak into each other |
| Which variable takes an API key | `CredentialEnv` | login files only |
| Does it refresh the token during a run, and into which file? | `CredentialFiles`, `CredentialAliases` | the stored login goes stale |
| A command that fails when signed out, and its exact text and exit code (also check whether it always exits `0`, or ignores the API-key env var) | `AuthCheckCommand`, `AuthClassifier` | a dead login stays in use |

### C. Running a task

| Find out | Goes to | Without it |
| --- | --- | --- |
| Arguments for a run that asks nothing, and any flag-ordering rules (e.g. a print flag that consumes the next token) | `Profile.Args` | the run hangs |
| How the prompt goes in on stdin; does a prompt starting with `/` run as a command? | `StdinPrompter` | the prompt must be read from a file |
| Does its own sandbox work inside a container? | `Profile.Args` | tool calls fail |
| Does the account bring connected apps, plugins or tool servers along? | `Profile.Args` (switch them off) | actions outside the sandbox |
| Flag for the model, and exact spelling of the names | `ModelSelector` | default model only |
| Flag and levels for effort, and whether each level reaches the request of a first and of a resumed run | `EffortSelector`, `ModelEvidence.Efforts` | no effort choice |
| Flag for a JSON Schema: a file or inline text? | `OutputSchemaFlag`, `OutputSchemaMode`, `SchemaDeliverer` | no structured answers |

### D. Output and conversations

| Find out | Goes to | Without it |
| --- | --- | --- |
| Flags for one JSON event per line | `StreamArgs`, `Streamer` | no live output |
| The event for: text, tool call, tool result, refused tool, end, error (note whether errors are strings or objects, and any pseudo-tool used for structured output) | `OutputDecoder` | plain text only |
| Is there an event that proves the answer is complete? | the decoder | a cut-off answer looks finished |
| Token counts: per turn or for the whole session? Is cached input included? | the decoder | wrong usage numbers |
| Does it report the cost and the model that really ran? | the decoder | not shown |
| Where the session ID is, how to continue one, and which flags `resume` rejects | `Resumer` | every message starts anew |
| What happens with an unknown session ID? Some CLIs silently start a new one. | the decoder (session ID) | lost context goes unnoticed |
| Can a session continue with another model or effort? | `Evidence.ResumeModel`, `ResumeEffort` | refused |
| What the secrets in the login file look like, and which of its fields are not secret | `SecretDescriber` (`cli.JSONSecrets` reads a JSON file) | a conversation cannot leave a login that was refreshed |
| Which files hold a session | `SessionKeeper` | the CLI's own session stays with its login; another one is told the history instead |
| Can one process serve several turns? | `WarmStarter`, `ReadySignaler`, `SessionArgs` | a new process per turn |

### E. The account: plan, models and quota

None of these may run a model or spend quota. Check each one signed in, signed out and without a network.
An answer that is the same in all three cases says nothing about the account.

| Find out | Goes to | Without it |
| --- | --- | --- |
| **Plan**: free, plus, pro, max, team or enterprise. Which command, which field, which values? | [not in aicli yet](#the-plan-is-not-in-aicli-yet) | the plan is unknown |
| **Models** that this account may use: command, IDs, names, hidden ones (watch for built-in fallback lists returned with exit `0` when signed out or offline) | `ModelLister` | a static list by hand |
| Does the list differ between plans? Are there models that need extra credits? | `ModelEvidence`, model rules | a listed model can still fail |
| Is there a model family that should never run unless someone asks for it, for example because it costs extra? | `ModelPolicer` (`OnlyNamed`) | automatic selection picks it as soon as a rule names it |
| Efforts, context window and input types per model | `ModelLister` | not shown |
| **Quota**: value unit (`remaining_fraction` `0..1` vs `usedPercent` `0..100`), period (5 hours, week), reset format (RFC3339 vs Unix timestamp) | `QuotaReader` | known only once it runs out |
| Does a limit cover one model, a group of models or the whole login? Does a used-up limit read differently from "too many requests"? | `QuotaLimit.Scope`, `QuotaScoper`, `ModelPolicer` (`QuotaGroup`) | only the model that ran rests, and its neighbours are started in vain |
| The exact message and exit code when quota runs out, and whether it names a reset time | `QuotaClassifier` | no switch to another login |
| May two runs use the login at the same time? | `MaxConcurrent` | always one at a time for login files |

What the built-in CLIs answer:

| | Claude Code | Codex | agy |
| --- | --- | --- | --- |
| Plan | `claude auth status`: `subscriptionType` (seen: `pro`) | `account/read` and `account/rateLimits/read` in `codex app-server`: `planType` (seen: `team`) | not found in `agy login --status` or `agy usage --json` |
| Models | answers the same signed out, so a static list is used | `model/list` in `codex app-server` | `agy models` |
| Quota | no command found | `account/rateLimits/read` | `agy usage --json` |

The plan row was read on 2026-12-24 with Claude Code 2.1.332, Codex 0.180.0 and agy 1.6.3, one account each.
These commands also print the email address and account IDs: never record or log their full output.

#### The plan is not in aicli yet

No interface reads the plan and `account.Account` has no field for it. Record the answer in the sheet all
the same. Keep the vendor's own word, as plan names differ between vendors and change. A plan is a label
to show; what a login may use is decided by its model list and its quota.

### F. No tools (needed for Ask)

| Find out | Goes to | Without it |
| --- | --- | --- |
| Arguments that switch off every tool, hook, plugin and tool server | a `<name>_notools` profile with `RoleText` | no Ask |
| Which project files it reads by itself: `AGENTS.md`, `CLAUDE.md`, `.mcp.json`, `mcp_config.json`, `config.toml`, skills (`.agents/skills/`, `.claude/skills/`), rules, hooks | decoys in `run/notoolstest` | the proof has a gap |
| Does `aicli-tools verify-notools` pass on this exact version? | `NoTools`, `PinnedVersion`, `Evidence.Text` | `NoTools` stays `false` |

"The model did not use a tool" is not proof. The CLI must make it impossible.

### G. Recordings

Save real output as test data, with IDs, emails, tokens and paths replaced:

- [ ] a successful run, and one that uses a tool
- [ ] a refused or failed tool call
- [ ] a run with a dead login, and the login check when signed out
- [ ] a run cut off by a timeout
- [ ] a continued session, and one with an unknown session ID
- [ ] the model list and the quota, signed in and signed out
- [ ] a message that quota has run out, when one turns up; do not use up an account for it

## Files to change

| File | Change |
| --- | --- |
| `cli/<name>/...` | the new packages |
| `cli/builtin/builtin.go`, `cli/profileset/profileset.go` | add the adapter and its profiles |
| `cli/registry_test.go`, `cli/profileset/profileset_test.go`, `cli/builtin/builtin_test.go`, `providers_test.go` | add rows for the new profiles, the version and the provider |
| `docker/base/Dockerfile`, `TRY_IMAGE` in the `Makefile` | install the CLI, pinned |
| `examples/go-server/demo.go`, `routing.example.json` | simulated output, model rules |
| `examples/web/src/Accounts.tsx` | only for an icon of its own |
| `docs/cli/<name>.md` | guide for the CLI |

The rest follows from the profiles and the adapter: the default providers (`aicli.BuiltinProviders`), the names
that the architecture test forbids elsewhere, the rules that `cli/builtin` checks for every adapter, and what
the page shows (name, sign-in hosts). The login terminal takes its command and environment from there too.

An upgrade changes the Dockerfile, `TRY_IMAGE`, `PinnedVersion`, the records in the adapter, the versions in
`routing.example.json`, and the tests about recorded versions. Other tests read the version from the profile.

Nothing in `run`, `rules`, `account`, `routing` or `conversation` should need the provider's name. If it
does, an interface is missing.

## Done when

- [ ] `make verify` passes.
- [ ] The page runs with the real CLI (`make try`): sign in, job, chat with a second message, another model.
- [ ] After a run there is no container left, and no login file in the workspace.
- [ ] `Evidence`, `ModelEvidence` and `QuotaVerified` name only the exact version that was run.
- [ ] `aicli-tools verify-notools` passes, or `NoTools` is `false`.
- [ ] Everything still unknown is written down as unknown.
