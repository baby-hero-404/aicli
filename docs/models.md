# Which models a login can use

`discovery` asks each stored login's CLI which models it offers, keeps the answer and shows it. The
values (model IDs, tiers, effort levels, rules) are in `model`.

> **Current state.** Two CLIs are recorded, both with a login file, and aicli asks them by default:
> Codex 0.180.0 and agy 1.6.3. `agy models` fails without a login and without a network, so what it
> prints comes from its backend. Codex answers with a list built into it when nobody is signed in, or when its backend fails, and
> does not say so. aicli therefore also reads the file in which codex keeps what its backend sent, and
> takes the list as the account's own only if both name the same models. Every other CLI and version is not
> asked unless the host allows it, and its answer proves nothing: claude 2.1.348 prints its list with no
> login at all.
>
> An answer kept from before an upgrade of aicli stays as it was judged then, until the next refresh.

```go
cache, _ := filestore.New("/var/lib/myapp/models") // discovery/filestore; or memstore.New()
svc, _ := discovery.New(discovery.Config{
    Accounts: store, Cache: cache, Runner: runner, // *run.Runner
    Rules: rules, // which model is which tier; a model without a rule is "pending"
})
store = svc.Watch(store)                 // notes every new sign-in and removal
janitor.New(janitor.Config{Models: svc}) // refreshes what is due

err := svc.Refresh(ctx, "codex-1")       // now, on request
catalog, err := svc.View(ctx, "codex-1") // reads only
```

Give the watched `store` to everything that stores accounts. A login stored by another program (for
example `aicli-auth` without `--models`) is refreshed too, but gets no static list until its first live
list or a sign-in through a watched store.

## What counts

| The CLI's answer | Effect |
| --- | --- |
| Complete, and a recorded signal proves that it is the account's own (`live`) | Replaces the list. Models it leaves out are gone for this login at once. |
| Complete, but cached, built in or of unknown origin | Kept as `Catalog.Weak` for diagnosis. It changes nothing else. |
| Timeout, error, malformed, repeated or cut-off list, too large, unexplained empty list | `Catalog.LastError` gets a class such as `timeout`. The last list and its age stay. |

- A list belongs to one CLI, exact CLI version, account and sign-in. A new sign-in or another version
  starts over; a token refresh does not.
- After 24 hours a list is stale and refreshed; a failure is retried after an hour. After 72 hours
  without a new live list it is no longer used. All three are settings.
- A refresh holds the login exclusively and stores a refreshed token even when the list is unusable. A
  login in use is left for the next pass.
- A probe sends no prompt and runs no model. Limits: 60 seconds, 2 MiB, 20 pages (`Config.Limits`).
- Reading may run `<cli> --version` once per installation to know the exact version. A runtime that
  cannot identify its binary is asked every time.

`Config.AllowUnverified` also asks versions without a record. Use it with test logins only: nobody has
checked that the probe leaves the login usable. The answer is never `live`.

## Reading a catalog

`CatalogModel.Class` is nil for a pending model. `Hidden` marks a model the CLI does not mean to offer: it runs only when a
call names it with `WithRawModel` and `ProviderPermission.Hidden` permits it.
`Routable` is what automatic selection may consider. `Efforts` maps the shared scale (low, medium,
high, xhigh, max) to the CLI's own words; levels that nobody verified, such as codex's `ultra`, only
appear in `Entry.Efforts`. Every fact says whether the CLI reported it, a verified record supplied it,
or it is unknown.

For claude the ID is the concrete model and `opus` is only a label. `CheckAlias` and `AliasMoved` are
for a CLI version that would accept nothing but aliases.

Names and labels come from the CLI: treat them as text, not markup.

## Models that run only when named

A provider can have models that nothing but a call that names them should start. `CatalogModel.OnlyNamed` marks them;
today these are claude's `claude-fable-*`, which need usage credits that a login may not have. Automatic selection,
a tier, a fallback, a saved preference and `conversation.Routing.Replace` never lead to such a model.

- Such a model needs no rule: `WithRawModel("claude", "claude-fable-5-2")` runs it, also in a version that is newer than
  your configuration. A rule gives it a canonical ID and a tier to show. No rule lifts the restriction.
- It must still be on the login's list, and it needs every other permission. To forbid it, list the permitted models in
  `ProviderPermission.Models`, or restrict the account to some models. If the CLI also hides it, a call needs
  `ProviderPermission.Hidden`.
- A conversation created with its name keeps it for all messages, also after a restart. Named in one message, it answers
  that message only.
- `"only_named": true` in a model rule says the same of any other model.

The family names are in the adapter ([`cli.ModelPolicer`](cli/adapters.md)), not in your configuration.

## A static list

`Config.Static` offers a list you verified yourself, for one exact CLI version, when a login has no
usable live list. It needs a persistent cache. A login that ever had a live list is only offered the
static models that were on the latest one, so a model taken away does not come back. A model that the
latest list hid stays hidden, and the effort levels it reported stay in force.

## Your own store

Implement `discovery.ModelCacheStore`, let `discovery.NextRecord` decide each write, and run
`discovery/storetest`. Records hold no login contents and no CLI output.
