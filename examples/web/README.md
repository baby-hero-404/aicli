# examples/web

This React app uses `@aicli/ui` against [the Go example](../go-server), both routed through `aicli.Client`. Run it from the repository root with Go, Node.js and pnpm installed.

## Try it without an account

```sh
make run
```

Open [Sign in](http://127.0.0.1:8799). Choose a demo identity and continue to **Accounts**. The **Simulated** badge means the server uses a disposable directory with simulated accounts, models and replies. No real sign-in, Docker, terminal or vendor CLI is involved. Press Ctrl+C to stop the server and discard the demo. To build only, run `make example-build`. Restart an existing build with `./bin/aicli-example -demo -web` from the repository root.

## Try it with your own logins

```sh
make try
```

This runs the real CLIs in Docker through `aicli.Client` and spends the quota of the logins you add. The first run builds an image with the pinned CLI versions (`claude` 2.1.357, `codex` 0.180.0, `agy` 1.6.3). The page starts with no account:

1. Open [Sign in](http://127.0.0.1:8799) and choose the local user who should own the login. This identity switch is not authentication; keep the example on loopback.
2. Click **Sign in** beside the CLI, then **Open the sign-in page**. For Codex, first copy the one-time code shown and enter it on that page before it expires (15 minutes); after that, click **Get a new code**. For Claude Code and Antigravity, paste the code that the page gives you into the window.
3. The login is saved by itself when the CLI accepts it. Continue to **Accounts**. For other sign-in methods or access controls use **Add account** there. **Terminal** in the sign-in window shows the CLI's own output and takes what it asks for. The server runs the login command.
4. Check **Models** before trying **Ask**, **Run task** or **Chat**. The server needs both a usable login and a model list.

Logins, model caches, routing settings, conversations and routed CLI sessions stay in `/var/tmp/aicli-try-<uid>` (readable by your user only, outside `$HOME`, not encrypted) for the next `make try`:

- `data/models`: persistent model cache (`discovery/filestore`)
- `data/routing`: policy and per-user preferences (`routing/filestore`)
- `data/conversations`: conversations (`conversation/filestore`)
- `data/routed-sessions`: CLI sessions of routed conversations (kept out of the age-based filesystem janitor)
- `data/workspaces`: one directory per conversation or single job (`workspace` task)

`make try-clean` deletes `/var/tmp/aicli-try-<uid>`; it does not sign you out at the provider.

Options: `PORT=N`, `IMAGE=NAME`, `ROUTING=FILE` (default `examples/go-server/routing.example.json`), and `ACCOUNT_STORE=DIR` to use an existing store such as `~/.aicli/v2/accounts`.

### Model lists and current CLI limits

Codex 0.180.0 and `agy` 1.6.3 list the models of their login themselves. Claude Code needs a static list, and every CLI needs classification rules, both via `-routing FILE` (JSON with `static_models` and `model_rules`, same shape as `cmd/aicli-run`). Without them calls return `catalog_unavailable`.

The sample file [routing.example.json](../go-server/routing.example.json) contains:

- `claude` **2.1.357**: IDs that this version lists. Fable runs only when a call names it: choose the provider `claude`, then **Fable (only when chosen)**. Auto, a quality or a fallback never picks it. This holds for every `claude-fable-*`, so a new one only needs its entry in `static_models`.
- `codex` **0.180.0**: IDs built into this version, the same as in `cli/codex/codexmodels/testdata/signedout-0.177.3.jsonl`.
- `agy` **1.6.3**: rules only; the models come from `agy models`. Effort is part of its model names, such as `-low` and `-high`.

**The model list, canonical names, tiers and priorities in `routing.example.json` belong to this example only** — review and supply your own for a real deployment.

With the current pinned image:

- **Conversations** and **jobs** work on `claude`, `codex` and `agy`.
- **Effort** offers `low` to `max` on `claude` and `codex`. `agy` has no separate effort: choose a model whose name ends in the one you want.
- **Ask** (no-tools) works on **Claude** and **Codex**; `agy` has no tool-free mode, and errors are returned as-is.

## The demo in detail

Open **Feature checks** and click **Run feature checks**. The table compares expected and observed outcomes from the Go runner and account pool. Fixtures supply CLI output and runtime failures, including timeout and output-limit signals.

## Browser walkthrough

Follow **Continue** or jump to any step from the sidebar (the menu on small screens). Step links support browser Back and Forward.

1. **Sign in** — select `alice`, `bob`, `admin` or **Custom user**. The simulated example already has accounts.
2. **Accounts** — compare personal, group and global logins. Use the arrows to change priority.
3. **Models** — compare model lists by login. Refresh one you manage.
4. **Ask** — enter a question or click **Use example** to fill in an editable draft. Try the same prompt three ways:
   - **Prompt only** sends just the text. Compare **Requested** and **Used** under the answer.
   - **By quality** selects a model tier without choosing a provider, model or reasoning effort.
   - **Advanced** lets you pick a provider, model or quality, effort and, per fallback, Default, Allow or Never. Try high quality with low effort. Switching back to **Prompt only** keeps the draft but sends none of these settings.
5. **Run task** — give the CLI a single job in a fresh workspace. Unlike Ask, this allows tools.
6. **Chat** — choose an optional route and click **New conversation**. Use **Send** or Ctrl/Command+Enter. In the demo a second message should show **Session resumed**. Try the commands below, **Model for the next message**, **Switch provider…**, **Use another login…**, **Export JSON** and **Export Markdown**. Reopen a conversation from History.
7. **Routing settings** — edit and reset **My preferences** or view **Routing policy** (only `admin` can change it).
8. **Feature checks** — run the simulated checks. This step is absent in Docker mode.

| Message | Expected result |
| --- | --- |
| `/tools` | Simulated tool call with a README result and token usage |
| `/denied` on Claude | Tool marked denied |
| `/slow` | Click **Cancel** during the 15-second delay and check for **Cancelled** |
| `/broken` | Failed turn after malformed output |
| `/auth`, `/quota` | Simulated error messages, no actual sign-in or spending |
| `/expire` after a successful turn | Failed turn: the CLI did not continue its session. Switch provider or start a new conversation |

## Accounts and the three demo identities

Use the user menu to switch identities or return to **Sign in** to enter a custom name. `alice` and `bob` share the group `team`. `admin` manages every account. Conversations and personal preferences are isolated by `X-Demo-User`. The example decodes percent escapes once: `Jane Doe` and `Jane%20Doe` identify the same user. Use `%25` for a literal percent sign; `+` stays a plus.

In **Ask**, **Run task** and **Chat**, the model picker shows only choices the server permits. Hidden demo models are excluded.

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
