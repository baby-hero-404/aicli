# examples/web

This React app uses `@aicli/ui` against [the Go example](../go-server). Run it from the repository root with Go, Node.js and pnpm installed.

## Try it without an account

```sh
make run
```

Open [the example](http://127.0.0.1:8799). The **Simulated** badge means the server uses a disposable directory and never starts Docker, a terminal or a vendor CLI. Login is disabled. Press Ctrl+C to stop the server and discard the demo. To build only, run `make example-build`. Restart an existing build with `./bin/aicli-example -demo -web` from the repository root.
`make run REAL=1` uses Docker and the accounts in `~/.aicli/accounts` (override with `ACCOUNT_STORE=DIR`, port with `PORT=N`); it runs real CLIs and spends quota.


Click **Run feature checks**. The table compares expected and observed outcomes from the Go runner and account pool. Fixtures supply CLI output and runtime failures, including timeout and output-limit signals. The checks cover classification, version gating, schema configuration, redaction, no-tools enforcement, network policy, account rotation and cooldown. They do not measure a real process or validate a provider's schema support.

## Browser walkthrough

1. Select `antigravity`, `claude_code` or `openai_codex` and click **New conversation**. Send a message with **Send** or Ctrl/Command+Enter. A second message should show **Session resumed**.
2. Try the messages below one at a time. Each uses the normal HTTP API, event stream and provider decoder.
3. Use **Export JSON** and **Export Markdown** and check the previous messages. Reopen a conversation from the list. Long transcripts follow the latest output until you scroll up.
4. Change **User** (or press **alice**, **bob**, **admin**) and check that the conversation list changes. Restore the original name to see its history. This is a demo identity header that anyone can set. Keep the server on loopback.
5. Click **Feature checks** to see the test panel again. The conversation API accepts 10 sends per user per minute. If rate limited, wait before retrying.

| Message | Expected result |
| --- | --- |
| `/tools` | Simulated tool call with a README result and token usage |
| `/denied` on Claude | Tool marked denied |
| `/slow` | Click **Cancel** during the 15-second delay and check for **Cancelled** |
| `/broken` | Failed turn after malformed output |
| `/auth`, `/quota` | Simulated error messages, no actual sign-in or spending |
| `/expire` after a successful turn | Read-only conversation with export still available |

## Accounts and the three demo identities

The header has three buttons, **alice**, **bob** and **admin**, plus the free **User** field. alice and bob are both in the group `team`. `admin` manages every account. With `-demo`, or with `-account-store`, an **Accounts** view shows `AccountManager`:

- **My accounts**: private accounts you own. **Groups** and **Global pool**: shared accounts you may use but, unless you own them or are admin, not change. admin also gets **Other users**.
- Reorder with the arrows to change priority. **Check**, **Clear cooldown**, **Enable/Disable**, **Models** and **Delete** appear only on accounts you manage. Delete asks for confirmation.
- **Add account** imports login files or stores an API key. In Docker mode, **Sign in in a terminal** opens a login terminal that stores the result in the pool.
- Access (private, group, global) can be changed by admin only, unless the server runs with `-allow-user-publish`.
- In chat, pick a **Model** (the demo offers `sonnet` and `opus` for `claude_code`; set your own with `-models claude_code=sonnet|opus`) and an **Effort** (hidden when the CLI has no levels). Run a turn as alice, then as bob: each uses only the accounts it may use. A failed turn says `no_account` when nothing is usable.

The demo account store lives in memory and is discarded on exit.

## Other checks

- `make verify` runs Go race tests, vet, formatting checks, web tests, lint and builds. `make example-build` also builds `bin/aicli-run`, `bin/aicli-auth`, `bin/aicli-tools` and the example server.
- For live editing, run `go run ./examples/go-server -demo -origin http://localhost:5173` and start `pnpm dev` in `examples/web` after the first build. Vite proxies the API to port 8787.
- Docker lifecycle, mounts, warm sessions and cleanup need a Docker host for integration testing with `make test-docker`. See [runtime options](../../docs/aicli-run.md). Live tool verification, [account management](../../docs/accounts.md) and vendor behavior require separate setup.
- For a local Docker host with a prepared base image, omit `-demo` and run `./bin/aicli-example -web`. This can run real commands, access the network and incur costs. Docker mode supports CLI Login with file credentials or a separate `-account-store` managed by `aicli-auth`. With a store, every turn leases its login from the account pool for the current demo user. Use dedicated test accounts.

## Notes

- `@aicli/ui` is a `link:` dependency because the package is not published yet. It has its own
  copy of React, so `vite.config.ts` sets `resolve.dedupe` to keep one copy in the bundle; without
  it, hooks fail with "Invalid hook call".
- The pnpm settings in `pnpm-workspace.yaml` match `web/` (7-day minimum release age, exact
  versions, no dependency build scripts). Keep them.
- To use a Bearer token or a cookie instead of the demo header, change `createClient` in
  `src/App.tsx`: `getHeaders: async () => ({ Authorization: … })`, or `credentials: "include"`.
