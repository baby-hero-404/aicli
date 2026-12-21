# Proposal: Multi-account management, model and effort choices

Status: approved in chat on 2026-12-21 (decisions below). Size: Large (proposal, specs, design, tasks).

## Problem

aicli can store several logins (`account.Store`) and lease them (`account.Pool`), but:

- An account has no owner and no visibility: every caller can lease every account. A host that
  wants "A's accounts, B's accounts, a shared pool run by an admin" has to build it outside aicli.
- `conversation.Service` does not use `account.Pool`. `examples/go-server` picks the first usable
  account itself (`host.pickAccount`), records no cooldown and never fails over.
- Accounts are managed only from a terminal (`aicli-auth`). There is no HTTP API, no UI, and the
  web login (PTY capture) writes loose files to `-credentials`, never to the store.
- Model and reasoning effort cannot be chosen per conversation. `run.Request.Model` works only for
  codex (`WithModel` is unimplemented for claude and agy), there is no effort setting at any layer,
  `conversation` and `httpapi` accept no model, and the UI has no picker.

## Goal

One model from core to UI: **Owner + Scope + Policy** on accounts, one `account.Pool` used by
`OneShot`, `aicli-run` and `conversation.Service`, an embeddable account HTTP API, an
`AccountManager` React component, and server-side allowlisted model and effort choices per
profile that the UI renders without hardcoding any vendor.

## Success

- A host gets private, group and global accounts by passing a `Subject` per request; it never
  hands aicli a user database. Records written before this change behave exactly as before
  (no scope = global, no subject = no visibility check).
- A conversation turn leases its account through the pool: a quota error puts that account on
  cooldown and the next turn uses another one, preferring the previous account while it is healthy.
- A user adds, re-logs, checks, reorders, disables and deletes their accounts from the browser
  (PTY login, file import or API key, as the provider allows); an admin manages all of them.
- The conversation UI shows a model and an effort selector that list exactly what the server
  allows for the chosen profile, and hides effort for a CLI that has none.
- `make verify` passes; the security tests show a client cannot pass a model, effort, flag,
  credential or account outside the allowlists, nor read or change an account it does not manage.

## Decisions (settled)

| # | Decision |
|---|---|
| D1 | Implement all phases in this change: capabilities, account core, pool in conversation, account API, UI. |
| D2 | Account switch between turns is **sticky + resume**: the pool prefers the previous account; when it must switch, the CLI session is still resumed. If the CLI cannot resume on the new account, the existing `session_expired` path applies. |
| D3 | **Smart retry** in the same turn ships now, opt-in (`RetryBeforeOutput`, default off), and only when the turn produced no `assistant.text` and no `tool.use`. |
| D4 | `aicli-auth` gets `--owner`, `--scope`, `--groups`, `--label` and shows them in `list`. |
| D5 | The host passes identity as `account.Subject{UserID, Groups, IsAdmin}`; aicli stores only the opaque owner string. |
| D6 | Usage (lease) and management are separate rights. An admin manages everything but leases by the same rules as a user (private of their own, their groups, global), so admins do not burn other users' private quota. |
| D7 | `Policy.AllowUserPublish` (default false) decides whether a non-admin may move their account to `group`/`global`. A user may publish only to groups they belong to. |
| D8 | Ranking with a subject: preferred account, then tier (own private, group, global), then `Priority`, last selection, ID. `RoutingFlat` drops the tier. Without a subject ranking is unchanged. |
| D9 | Provider fallback stays where it is: `Pool.OneShot` `Targets`. An agentic conversation never switches CLI (its session belongs to one CLI). |
| D10 | Model and effort are client choices **from a server allowlist**: models per profile from host config, effort levels declared by the CLI adapter. Raw CLI flags (`ExtraArgs`) stay server-only. |
| D11 | The account API is a separate package, `transport/accountapi`, so a host can mount conversations, accounts, or both. The WebSocket terminal stays in `capture/wsgorilla`; `accountapi` exposes the completion hook. |
| D12 | No new Go or npm dependencies. Reordering uses buttons (up/down), not drag and drop. |

## Assumptions

- Effort levels: agy documents `low, medium, high, xhigh, max` (`docs/cli/antigravity.md`). For
  claude (`--effort`) and codex (`-c model_reasoning_effort=...`) the repo docs name the flag but not
  the levels; the adapters declare `low, medium, high`, accepted by both. A host can narrow the list.
- Model lists are host configuration. Discovering models from a CLI (`agy models`) needs a login
  and a container per call; it is out of scope (see Non-goals).
- A store has no cross-account transaction, so a reorder is applied account by account with a
  revision check, and is idempotent; a conflict returns 409 and the client resubmits.

## Non-goals

- Model discovery from the CLI, per-account effort, custom tier orders beyond tiered/flat.
- Switching provider (CLI) inside a conversation.
- Changing `CLAUDE.md`: its rule "nothing a client sends may reach `run.Request` except the prompt
  and an allowlisted profile name" must be widened to "and an allowlisted model and effort". The
  agent does not edit that file; the owner updates it (tasks.md T6.4).
