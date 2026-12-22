# examples/web

This React app uses `@aicli/ui` against [the Go example](../go-server), both routed through `aicli.Client`. Run it from the repository root with Go, Node.js and pnpm installed.

## Try it without an account

```sh
make run
```

Open [the example](http://127.0.0.1:8799). The **Simulated** badge means the server uses a disposable directory and a fake `aicli.Runner` (`demoRunner` + `demoRuntime`) with simulated accounts, models, and replies. It never starts Docker, a terminal or a vendor CLI. Login is disabled. Press Ctrl+C to stop the server and discard the demo. To build only, run `make example-build`. Restart an existing build with `./bin/aicli-example -demo -web` from the repository root.

## Try it with your own logins

```sh
make try
```

This runs the real CLIs in Docker through `aicli.Client` and spends the quota of the logins you add. The first run builds an image with the pinned CLI versions (`claude` 2.1.348, `codex` 0.177.3, `agy` 1.6.1). The page starts with no account:

1. Open [the example](http://127.0.0.1:8799). The empty state directs you to **Accounts**.
2. Go to **Accounts**, click **Add account**, pick a CLI, choose **Sign in in a terminal** and run the command the terminal shows (`claude auth login`, `codex login --device-auth` or `agy login --no-browser`).
3. Open the link it prints in your browser, finish signing in, then type `exit`. The login is saved for the user named in the header.
4. Go back to **Chat** (or **Ask**) and start a conversation or prompt.

Logins, model caches, routing settings, conversations and routed CLI sessions stay in `/var/tmp/aicli-try-<uid>` (readable by your user only, outside `$HOME`, not encrypted) for the next `make try`:

- `data/models`: persistent model cache (`discovery/filestore`)
- `data/routing`: policy and per-user preferences (`routing/filestore`)
- `data/conversations`: conversations (`conversation/filestore`)
- `data/routed-sessions`: CLI sessions of routed conversations (kept out of the age-based filesystem janitor)
- `data/workspaces`: one directory per conversation or single job (`workspace` task)

`make try-clean` deletes `/var/tmp/aicli-try-<uid>`; it does not sign you out at the provider.

Options: `PORT=N`, `IMAGE=NAME`, `ROUTING=FILE` (default `examples/go-server/routing.example.json`), and `ACCOUNT_STORE=DIR` to use an existing store such as `~/.aicli/v2/accounts`.

### Static model list and current CLI limits

No built-in CLI currently has a recorded way to prove its live model list, so the server needs a static list and classification rules via `-routing FILE` (JSON with `static_models` and `model_rules`, same shape as `cmd/aicli-run`). Without them every call returns `catalog_unavailable`.

The sample file [routing.example.json](../go-server/routing.example.json) contains:

- `claude` **2.1.348**: IDs taken from `cli/claude/claudemodels/testdata/signedout-2.1.348.jsonl`.
- `codex` **0.177.3**: IDs taken from `cli/codex/codexmodels/testdata/signedout-0.177.3.jsonl`.
- `agy` **1.6.1**: intentionally omitted (no recorded model list exists yet).

**The model list, canonical names, tiers and priorities in `routing.example.json` belong to this example only** — review and supply your own for a real deployment.

With the current pinned image:

- **Conversations** work on providers that have a model list in `ROUTING` (`claude` and `codex`).
- **Ask** (no-tools) works on **Claude** only; `codex` 0.177.3 and `agy` 1.6.1 have no recorded no-tools check yet, and errors are returned as-is.

## The demo in detail

Click **Checks** and then **Run feature checks**. The table compares expected and observed outcomes from the Go runner and account pool. Fixtures supply CLI output and runtime failures, including timeout and output-limit signals.

## Browser walkthrough

1. In **Chat**, optionally pick a quality, provider, model or effort in the `RoutePicker`, then click **New conversation**. Send a message with **Send** or Ctrl/Command+Enter. A second message should show **Session resumed**.
2. Open **Model for the next message** to override the model/effort for one turn, or click **Switch provider…** to move the conversation to another provider (transfers a summary and latest messages; enabled for this example).
3. In **Ask**, send a single prompt (no conversation) or pick **Work on: Workspace** for a single job.
4. In **Settings**, edit and reset **My preferences** (all users) and view or edit **Routing policy** (`admin` only).
5. Try the messages below one at a time in Chat. Each uses the normal HTTP API, event stream and provider decoder.
6. Use **Export JSON** and **Export Markdown**. Reopen a conversation from the list.
7. Switch between **alice**, **bob** and **admin** (or type a custom name in **User**). Conversations and preferences are isolated per `X-Demo-User`; keep the server on loopback.

| Message | Expected result |
| --- | --- |
| `/tools` | Simulated tool call with a README result and token usage |
| `/denied` on Claude | Tool marked denied |
| `/slow` | Click **Cancel** during the 15-second delay and check for **Cancelled** |
| `/broken` | Failed turn after malformed output |
| `/auth`, `/quota` | Simulated error messages, no actual sign-in or spending |
| `/expire` after a successful turn | Read-only conversation with export still available |

## Accounts and the three demo identities

The header has three buttons, **alice**, **bob** and **admin**, plus the free **User** field. `alice` and `bob` share the group `team`. `admin` manages every account and is the only user who can edit **Routing policy**.

- **Accounts** shows `AccountManager` for managing private, group and global logins. Reorder with the arrows to change priority.
- **Models** shows `ModelCatalogView` for per-account model catalogs and refresh.
- After signing in or returning to **Chat** / **Ask** from **Accounts** or **Models**, the app reloads route choices automatically (by changing the React `key`).
- In **Chat** and **Ask**, `RoutePicker` shows only choices the server permits. Hidden demo models are excluded.

The demo account store, routing settings and conversations live in memory and are discarded on exit.

## Other checks

- `make verify` runs Go race tests, vet, formatting checks, web tests, lint and builds. `make example-build` also builds `bin/aicli-run`, `bin/aicli-auth`, `bin/aicli-tools` and the example server.
- For live editing, run `go run ./examples/go-server -demo -origin http://localhost:5173` and start `pnpm dev` in `examples/web` after the first build. Vite proxies the API to port 8787.
- Docker lifecycle, mounts, warm sessions and cleanup need a Docker host for integration testing with `make test-docker`. Do not run `TestRuntime_PruneOrphaned` on a shared Docker daemon.
- To use a real login store created outside the UI (with `aicli-auth`), pass `-account-store DIR` and `-routing FILE`. Logins created via `aicli-auth` without `--models` do not receive `static_models` until signed in again through a watched store or refreshed via a live list.

## Notes

- `@aicli/ui` is a `link:` dependency because the package is not published yet. It has its own
  copy of React, so `vite.config.ts` sets `resolve.dedupe` to keep one copy in the bundle; without
  it, hooks fail with "Invalid hook call".
- The pnpm settings in `pnpm-workspace.yaml` match `web/` (7-day minimum release age, exact
  versions, no dependency build scripts). Keep them.
- To use a Bearer token or a cookie instead of the demo header, change `createClient` in
  `src/App.tsx`: `getHeaders: async () => ({ Authorization: … })`, or `credentials: "include"`.
