# Design: provider rules about models

Status: approved by the maintainer on 2026-12-24

## Approach

The adapter answers for one model ID, without a CLI version: these are terms of the vendor, not of a release.

```go
type ModelPolicy struct {
	OnlyNamed  bool   // automatic selection never picks it
	QuotaGroup string // the limit it shares; "" when it shares none that is known
}
type ModelPolicer interface{ ModelPolicy(id string) ModelPolicy }
```

`cli.QuotaScope` gets the value `group`, which an adapter returns from the existing `QuotaScoper`.

## Parts and how they connect

| Part | Does |
| --- | --- |
| `cli/claude`, `cli/agy` | Hold the family names. |
| `discovery` | Puts the answers on each `CatalogModel`; a rule's `only_named` can add the mark, not remove it. |
| `routing` | Skips an only-named model unless the call's selection has its raw or canonical ID. Carries the mark and the group on each candidate. |
| `account.Pool` | Finds the adapter through the runner's `Adapter` method, if it has one, and asks it for the group when it leases and when a run ends with a limit of scope `group`. |
| `account` stores | Keep `GroupCooldowns` and check it in `Acquire` through `AcquireRequest.QuotaGroup`. |
| `internal/dispatch`, `conversation` | Ask `Account.RestsUntil(model, group)`, the latest of the three rests, instead of comparing the maps themselves. |
| `conversation` | Puts the bound model into the selection of a message that names none, so the name given at creation counts as a name. Refuses an only-named successor from `Routing.Replace`. |
| `transport`, `web`, `aicli-auth`, `aicli-run` | Show both facts and clear the group's rest with the others. |

The list of choices names the efforts of an only-named model, because a client needs their keys once it has chosen the
model. It leaves out its quality level, and the page offers those efforts only for the chosen model.

## The groups of agy

| Group | IDs | What it rests on |
| --- | --- | --- |
| `third-party` | `claude-*` | The refusal of `claude-opus-5-5-low`, recorded on 1.6.3. On 2026-12-24 Opus Medium gave the same reset time. |
| `third-party` | `gpt-*` | agy's name for the limit, "Claude and GPT models" (`agy usage --json`, seen on 1.6.3). No login at hand listed such a model. |
| `gemini` | `gemini-*` | The refusal of `gemini-helium-low`, recorded on 1.6.3: it names the reset time of the weekly limit "Gemini Models". `agy usage --json` lists Neon, Carbon, Helium, Hydrogen, Orchestrator (Neon) and Orchestrator (Carbon) under it. |

The refusal must contain "third-party quota reached" or "individual quota reached". Either one rests the group of the model that ran. If that model has no group, only it rests.

Still open: `agy usage --json` lists only Opus 5.5 and Sonnet 5.5 under "Claude and GPT models", so `gpt-*` rests on the label alone.
