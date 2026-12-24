# Expected behavior: provider rules about models

Status: approved by the maintainer on 2026-12-24

"Only-named" is a model that its provider, or a rule of the host, keeps for calls that name it.

## Models that run only when named

| When | Then |
| --- | --- |
| A call names no model and every other model has reached its limit. | The only-named model is not started. The call fails with `quota_exhausted`. |
| A call names another model and allows a model fallback. | The fallback never picks the only-named model. |
| A saved preference names it as the preferred model. | It is not selected: a preference is not a call. |
| A call names it by its raw ID, and no rule exists for it. | It runs. |
| A call names it by its canonical ID, and a rule gives it one. | It runs. |
| A rule says `"only_named": true` for a model its provider does not mark. | It runs only when named. |
| A rule says `"only_named": false` for a model its provider marks. | Nothing changes: it still runs only when named. |
| A new `claude-fable-*` appears in a model list. | The same rules hold without any configuration. |
| The model lists for a page or the terminal are read. | A caller who may use it sees it, marked as only running when chosen. It adds no quality level of its own. |

## What naming does not grant

| When | Then |
| --- | --- |
| It is not on the login's model list. | `no_eligible_route`. |
| The host lists permitted models and leaves it out, or the account's own list does. | It is not shown, and a call that names it gets `no_eligible_route`. |
| It is also hidden, and the caller has no permission for that hidden model. | The same, also when the host lists it among the normal models. |
| It is also hidden, and the caller has that permission. | It is shown, marked as both, and runs when named by its raw ID. |
| Its permission is withdrawn after the plan and before the CLI starts. | `forbidden`, and no CLI is started. |

## Conversations

| When | Then |
| --- | --- |
| A conversation is created with an only-named model, and later messages name no model. | They run on it. The name given at creation holds for the conversation. |
| The same, after the server restarted. | The same: the choice is stored with the conversation. |
| Its permission is withdrawn between two messages. | `model_unavailable`, and no CLI is started. |
| One message of a conversation with another model names it. | That message runs on it. The next one without a name runs on the conversation's own model. |
| A conversation is created without a model, and a saved preference names it. | It is not selected. |
| The conversation's model is gone, and the host's `Routing.Replace` names an only-named model as its successor. | `model_unavailable`: no message named it. A message that names it runs. |

## Limits that models share

| When | Then |
| --- | --- |
| agy answers "Third-party quota reached … Resets in 23h53m46s" for `claude-opus-5-5-low`. | That model and its group rest for 23h53m46s. |
| Another Claude model of that login is requested before then. | It is passed over without starting the CLI. |
| A Claude model is listed for that login only after the refusal. | It rests with the group. |
| A Gemini model of that login is requested. | It runs. |
| agy answers "Individual quota reached … Resets in 22h11m47s" for `gemini-helium-low`. | All Gemini models of that login rest for 22h11m47s. Its Claude models go on, unless their own group rests. |
| Both groups of a login rest. | Each ends at its own reset time. |
| No call names a model, automatic selection picks Opus, and agy refuses it like this. | The same as if Opus had been named: the group rests, and the next automatic call uses a Gemini model of that login. |
| A conversation uses the resting model and the next message names no model. | `quota_exhausted`, with the reset time. |
| That message names a Gemini model. | It runs on the same login. |

## Rests that overlap

A model rests until the latest of three times: the rest of its login, its own, and its group's.

| When | Then |
| --- | --- |
| The group's rest ends before the model's own. | The group's other models run again; that model waits for its own time. |
| The whole login rests longer than the group. | No model of the login runs before the login's time. |
| A later refusal names an earlier end than the one already known. | The known end stays. |
| Someone clears the cooldown. | All three end at once. |

## Failure scenarios

| When | Then |
| --- | --- |
| agy answers "too many requests", a bare 429, or a quota message in other words than the two above. | Only the model that ran rests. |
| The adapter has no policy, or the model that ran belongs to no group. | Only that model rests, whatever the message says. |
| The CLI was started without a model name. Routing always names one, so only a direct `account.Pool` call can do this. | The whole login rests, as today: nobody knows which limit it was. |
| The login is replaced while the run is going on. | The new login does not rest. |

## Rules

- The shared packages name no vendor and no model family.
- A group belongs to one account. It never affects another login.
- A store that never saw a group behaves as before; the field is absent from its records.
