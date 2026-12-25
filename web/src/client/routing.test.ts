// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createClient } from "./api";
import { selectKeys } from "./routing";
import { choiceList, fakeServer, jsonResponse } from "./testutil";
import { ApiError } from "./types";

describe("selectKeys", () => {
  const list = choiceList();
  it("turns names into keys, and a raw model into its provider's key", () => {
    expect(selectKeys(list, { tier: "high", effort: "low", fallbacks: { model: "allow", provider: "never" } })).toEqual({
      selection: { tier: "1:high", effort: "1:low", fallbacks: ["1:no-provider", "1:model"] },
      missing: [],
    });
    expect(selectKeys(list, { provider: "codex", rawModel: "brook", rawEffort: "ultra" }).selection).toEqual({
      provider: "1:codex",
      model: "1:brook",
      rawEffort: "1:ultra",
    });
    expect(selectKeys(list, {})).toEqual({ selection: {}, missing: [] });
  });
  it("names what is not offered instead of dropping it silently", () => {
    expect(selectKeys(list, { provider: "claude", rawModel: "brook", tier: "low" }).missing).toEqual(["brook", "low"]);
    expect(selectKeys(list, { provider: "codex", rawModel: "atlas", rawEffort: "ultra" }).missing).toEqual(["ultra"]);
  });
});

describe("selectKeys without a list", () => {
  it("offers nothing, so that a choice cannot turn into Auto", () => {
    expect(selectKeys(undefined, { provider: "codex", rawModel: "brook", rawEffort: "ultra", fallbacks: { model: "never" } })).toEqual({ selection: {}, missing: ["codex", "brook", "ultra"] });
    expect(selectKeys(undefined, { model: "atlas", tier: "high", effort: "low" }).missing).toEqual(["atlas", "high", "low"]);
    expect(selectKeys(undefined, {})).toEqual({ selection: {}, missing: [] });
  });
});

describe("routing requests", () => {
  it("uses the documented paths and bodies", async () => {
    const ok = () => jsonResponse({});
    const { fetch, calls } = fakeServer({
      on: { "GET /models": ok, "POST /ask": ok, "POST /runs": ok, "GET /routing/policy": ok, "PATCH /routing/preferences": ok, "POST /conversations/c1/switch": ok },
    });
    const c = createClient({ baseUrl: "/api", fetch });
    await c.choices("jobs");
    await c.ask({ prompt: "hi", selection: { tier: "k" } });
    await c.run({ task: "repo", prompt: "hi" });
    await c.settings.get("policy");
    await c.settings.update("preferences", { revision: 3, reset: ["tier"] });
    await c.conversations.switchProvider("c1", { provider: "k" });
    await c.conversations.switchLogin("c1");
    await c.messages.send("c1", { message: "hi", clientMessageId: "m", selection: {} });
    await c.messages.send("c1", { message: "hi", clientMessageId: "m", selection: { effort: "k" } });
    expect(calls.map((x) => [x.method, x.url, x.body])).toEqual([
      ["GET", "/api/models?for=jobs", undefined],
      ["POST", "/api/ask", { prompt: "hi", selection: { tier: "k" } }],
      ["POST", "/api/runs", { task: "repo", prompt: "hi" }],
      ["GET", "/api/routing/policy", undefined],
      ["PATCH", "/api/routing/preferences", { revision: 3, reset: ["tier"] }],
      ["POST", "/api/conversations/c1/switch", { selection: { provider: "k" } }],
      ["POST", "/api/conversations/c1/switch", { anotherLogin: true }],
      ["POST", "/api/conversations/c1/messages", { message: "hi", clientMessageId: "m" }],
      ["POST", "/api/conversations/c1/messages", { message: "hi", clientMessageId: "m", selection: { effort: "k" } }],
    ]);
  });

  it("keeps the wait that the server names", async () => {
    const { fetch } = fakeServer({ on: { "POST /ask": () => jsonResponse({ error: { code: "quota_exhausted", message: "x" } }, 429, { "Retry-After": "120" }) } });
    const err = await createClient({ baseUrl: "/api", fetch }).ask({ prompt: "x" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ code: "quota_exhausted", retryAfterSeconds: 120 });
  });
});
