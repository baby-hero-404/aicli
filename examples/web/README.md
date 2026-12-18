# examples/web

A standalone Vite + React app that uses `@aicli/ui` (the API client and React components) against
`examples/go-server`. It shows the whole web side of a host: a client with `getHeaders`, the
provider, a conversation list and a conversation view.

Like the Go example, it is a demo: identity is a plain `X-Demo-User` header anyone can set.

## Run

```sh
make image-base                                                            # build aicli/base:latest once
make web-build                                                             # @aicli/ui is linked from ../../web
go run ./examples/go-server -login -profile openai_codex -credentials /tmp/aicli-creds
go run ./examples/go-server -origin http://localhost:5173 -credentials /tmp/aicli-creds
cd examples/web && pnpm install --frozen-lockfile --ignore-scripts && pnpm dev
```

Open http://localhost:5173. Vite forwards `/api` to `127.0.0.1:8787`, so the browser sees one
origin and no CORS is involved. You can pick between `antigravity`, `claude_code`, and
`openai_codex` (`-profiles` on `examples/go-server`). The `-login` flag opens an interactive
container shell (`capture.Session`) so you can log in inside Docker and save the resulting files
into `-credentials`; alternatively pass `-account-store ~/.aicli/accounts` to use logins managed
with `aicli-auth`.

`make web-example` type-checks and builds the app; it is part of `make verify`.

## Notes

- `@aicli/ui` is a `link:` dependency because the package is not published yet. It has its own
  copy of React, so `vite.config.ts` sets `resolve.dedupe` to keep one copy in the bundle; without
  it, hooks fail with "Invalid hook call".
- The pnpm settings in `pnpm-workspace.yaml` match `web/` (7-day minimum release age, exact
  versions, no dependency build scripts). Keep them.
- To use a Bearer token or a cookie instead of the demo header, change `createClient` in
  `src/App.tsx`: `getHeaders: async () => ({ Authorization: … })`, or `credentials: "include"`.
