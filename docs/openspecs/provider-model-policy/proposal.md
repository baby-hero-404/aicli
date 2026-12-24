# Proposal: Let each provider state its own rules about its models

Status: approved by the maintainer on 2026-12-24

**Problem:** aicli knows only "one model" and "the whole login". A provider cannot say that a family of models must be asked for by name, or that several models share one limit. So every new Fable version must be configured again on each host, and when Opus runs out on agy, aicli starts the CLI once more for every other Claude model that shares the same limit.
**Proposal:** An adapter may answer two questions about a model ID: does it run only when a call names it, and which limit does it share with other models. The shared code applies the answers without knowing any vendor.
**Decision:** approved as a whole on 2026-12-24, including these three points:

1. **Nothing lifts "only when named".** A host that wants automatic selection to use Fable must change the adapter. This follows the maintainer's words, "only when a call names it", and protects paid usage credits.
2. **Naming such a model needs no reviewed rule.** Every other permission still applies.
3. **On agy, `gpt-*` is put in one group with `claude-*` because agy's own label says so** ("Claude and GPT models"). No login at hand listed a `gpt-*` model, so this was never seen in a run. If it is wrong, a healthy GPT model rests until the reset time agy named, or until someone clears the cooldown. agy's longest window is a week.

## Already chosen

- `claude-fable-*` runs only when a call names it. This holds for versions that do not exist yet.
- On agy, a limit that Opus reached must not stop the Gemini models of the same login.
- On agy, the Gemini models rest together when their own limit is reached (decided on 2026-12-24, once the message was recorded and agy 1.6.3 had listed the members).
- Rules about a vendor live in the adapter of that vendor.

## Proposed

- **A small optional interface, `cli.ModelPolicer`.** An adapter without it behaves as today. Rejected: name patterns in the host's configuration, because every host would repeat them and `model.Rule` deliberately never interprets a name.
- **"Only when named" replaces the reviewed rule and nothing else.** The adapter vouches for the family, and nothing selects the model by itself. The login's model list, the host's permitted models, the account's own list, the permission for hidden models and the check right before the CLI starts all stay. Rejected: demanding a rule or a hidden-model permission per version, which is the repetition this removes.
- **A rule can add the restriction, not remove it**: `"only_named": true` in `model_rules` keeps any other model for calls that name it. Rejected: `false` to lift what the provider says, because one line of configuration could then spend usage credits that nobody asked to spend.
- **Naming a model when a conversation is created names it for the whole conversation**, also after a restart. Naming it in one message holds for that message. Rejected: asking for the name in every message, because the conversation shows its model and was created with it on purpose.
- **A group rests only when agy uses one of the two recorded wordings**, "Third-party quota reached" and "Individual quota reached". Any other wording, "too many requests" included, rests the one model that ran. Rejected: always resting the group, because one overloaded model would stop its neighbours.
- **The group's rest is stored beside the model's**, in a new field of the account. Rejected: copying the rest to every model listed today, which misses a model that is listed tomorrow.

## What changes

| Case | Before | After |
| --- | --- | --- |
| New `claude-fable-6` in the static list | Hidden flag plus permission on each host | Can be named at once, never selected by itself |
| agy: Opus Low reaches its limit | Only Opus Low rests; Medium, High and Sonnet are each started and fail | The Claude and GPT models rest; Gemini models go on |
| agy: a Gemini model reaches its limit | Only that model rests; every other Gemini model is started and fails | All Gemini models rest; Claude and GPT models go on |
| agy: "too many requests" | That model rests | The same |
| Codex, or a provider without a policy | One model rests | The same |

## Risks

- **A group is wrong.** Healthy models would rest until the reset time. "Clear cooldown" ends the rest. See point 3 above.
- **agy changes its wording.** Then only the model that ran rests, as before this change.
- **An older binary reads the account file.** It ignores the new field and tries the models again, as today. If it writes the file, the group's rest is lost.

## Non-goals

- Resting a whole Claude or Codex login when its general limit is reached: no real message of either is recorded.
- Choosing models by quota that was read earlier: the numbers can be old.
- Fallback settings per provider: nobody needs them yet.
- Adding agy's Claude models to `routing.example.json`: that is the example's choice of models, not a provider rule.

## Details

Behavior: [specs.md](specs.md). Structure: [design.md](design.md). Work order: [tasks.md](tasks.md).
