// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { createAccountsClient } from "./accounts";
import { ApiError } from "./types";
import { jsonResponse } from "./testutil";

function setup(handler: (url: string, init: RequestInit) => Response) {
  const calls: { url: string; method: string; body?: unknown; headers: Headers }[] = [];
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    calls.push({
      url: String(input),
      method: init.method ?? "GET",
      headers: new Headers(init.headers),
      ...(typeof init.body === "string" ? { body: JSON.parse(init.body) as unknown } : {}),
    });
    return handler(String(input), init);
  }) as unknown as typeof fetch;
  const client = createAccountsClient({ baseUrl: "/api/pool/", fetch: fetchFn, getHeaders: () => ({ Authorization: "Bearer t" }) });
  return { client, calls };
}

const acc = { id: "a1", priority: 10, state: "ok", canManage: true, mine: true };

describe("createAccountsClient", () => {
  it("maps every call to its route, method and body, with the host's headers", async () => {
    const { client, calls } = setup((url, init) => {
      if (url.endsWith("/check")) return jsonResponse({ status: "ok" });
      if (init.method === "DELETE") return new Response(null, { status: 204 });
      if (url.endsWith("/reorder")) return jsonResponse({ items: [acc] });
      if (url.endsWith("/login/ticket")) return jsonResponse({ ticket: "tk", accountId: "a1" });
      return jsonResponse(acc);
    });
    await client.create({ profile: "claude_code", label: "Work", apiKey: "k" });
    await client.update("a 1", { priority: 3 });
    await client.replaceCredentials("a1", { files: { ".x": "y" } });
    await client.reorder(["b", "a"]);
    await client.remove("a1", { force: true });
    expect(await client.check("a1")).toBe("ok");
    await client.clearCooldown("a1");
    expect(await client.loginTicket({ profile: "antigravity" })).toEqual({ ticket: "tk", accountId: "a1" });
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/pool/accounts",
      "PATCH /api/pool/accounts/a%201",
      "PUT /api/pool/accounts/a1/credentials",
      "POST /api/pool/accounts/reorder",
      "DELETE /api/pool/accounts/a1?force=1",
      "POST /api/pool/accounts/a1/check",
      "POST /api/pool/accounts/a1/clear-cooldown",
      "POST /api/pool/login/ticket",
    ]);
    expect(calls[0]!.body).toEqual({ profile: "claude_code", label: "Work", apiKey: "k" });
    expect(calls[3]!.body).toEqual({ ids: ["b", "a"] });
    for (const c of calls) expect(c.headers.get("Authorization")).toBe("Bearer t");
  });

  it("lists and refreshes model catalogs", async () => {
    const { client, calls } = setup((url) => {
      if (url.endsWith("/models")) return jsonResponse({ items: [{ accountId: "a1", available: false, lastError: "unverified", models: [] }], simulated: false });
      return jsonResponse({ accountId: "a1", available: false, lastError: "unverified", models: [] });
    });
    const list = await client.models();
    expect(list.items[0]?.lastError).toBe("unverified");
    const refreshed = await client.refreshModels("a 1");
    expect(refreshed.accountId).toBe("a1");
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "GET /api/pool/models",
      "POST /api/pool/accounts/a%201/discovery",
    ]);
  });

  it("turns an error envelope into an ApiError", async () => {
    const { client } = setup(() => jsonResponse({ error: { code: "forbidden", message: "only the owner" } }, 403));
    const err = await client.update("a1", { scope: "global" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe("forbidden");
  });
});
