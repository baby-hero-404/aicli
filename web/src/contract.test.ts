// @vitest-environment node
// The server's own tests write and check these files (transport/internal/contracttest).
import { describe, expect, it } from "vitest";
import accounts from "../../transport/testdata/contract/accounts.json";
import catalogs from "../../transport/testdata/contract/catalogs.json";
import choices from "../../transport/testdata/contract/choices.json";
import conversations from "../../transport/testdata/contract/conversations.json";
import error from "../../transport/testdata/contract/error.json";
import events from "../../transport/testdata/contract/events.sse?raw";
import names from "../../transport/testdata/contract/names.json";
import providers from "../../transport/testdata/contract/providers.json";
import result from "../../transport/testdata/contract/result.json";
import settings from "../../transport/testdata/contract/settings.json";
import turn from "../../transport/testdata/contract/turn.json";
import {
  type AccountList,
  type AccountState,
  type AskResult,
  type ChoiceList,
  type ConversationEvent,
  type ConversationPage,
  type Distribution,
  type EventKind,
  type ModelCatalogList,
  type Operation,
  type Provider,
  type RoutingSettings,
  type Turn,
  ApiError,
  createAccountsClient,
  createClient,
  selectKeys,
  streamEvents,
} from "./client";
import { jsonResponse, sseResponse } from "./client/testutil";
import { describeRequest } from "./react/describe";
import { buildTurns, describeRoute } from "./react/model";

/** T as an imported JSON file has it: a union of strings is only known as a string. */
type Json<T> = T extends string
  ? string
  : T extends number
    ? number
    : T extends boolean
      ? boolean
      : T extends readonly (infer U)[]
        ? Json<U>[]
        : { [K in keyof T]: Json<T[K]> };

/** The keys anywhere in J that T does not declare. */
type Unknown<J, T> = J extends readonly (infer A)[]
  ? NonNullable<T> extends readonly (infer B)[]
    ? Unknown<A, B>
    : never
  : J extends object
    ? { [K in keyof J]-?: K extends keyof NonNullable<T> ? Unknown<J[K], NonNullable<T>[K]> : K }[keyof J]
    : never;

/**
 * Fails to compile when the example lacks something that T requires, has another type for it, or has a
 * field that T does not know; the error then names that field as `unknownField`.
 */
const typed =
  <T>() =>
  <J extends Json<T>>(example: J & ([Unknown<J, T>] extends [never] ? unknown : { unknownField: Unknown<J, T> })): T =>
    example as unknown as T;

const list = typed<ChoiceList>()(choices);
const answer = typed<AskResult>()(result);
const saved = typed<RoutingSettings>()(settings);
const page = typed<ConversationPage>()(conversations);
const sent = typed<Turn>()(turn);
const accountList = typed<AccountList>()(accounts);
const catalogList = typed<ModelCatalogList>()(catalogs);
const providerList = typed<{ items: Provider[] }>()(providers);

const serve = (body: unknown, status = 200) => ({ baseUrl: "/api", fetch: (async () => jsonResponse(body, status)) as typeof fetch });
/** The keys of an object that has to name every member of a union, in the order of the example. */
const sorted = (of: object | readonly string[]) => (Array.isArray(of) ? [...of] : Object.keys(of)).sort();

describe("the examples of the server", () => {
  it("are what the client returns", async () => {
    expect(await createClient(serve(choices)).choices("chat")).toEqual(list);
    expect(await createClient(serve(result)).ask({ prompt: "x" })).toEqual(answer);
    expect(await createClient(serve(settings)).settings.get("preferences")).toEqual(saved);
    expect(await createClient(serve(conversations)).conversations.list()).toEqual(page);
    expect((await createClient(serve(turn)).messages.send("c", { message: "x" })).turn).toEqual(sent);
    expect(await createAccountsClient(serve(accounts)).list()).toEqual(accountList);
    expect(await createAccountsClient(serve(catalogs)).models()).toEqual(catalogList);
    expect(await createAccountsClient(serve(providers)).providers()).toEqual(providerList.items);
  });

  it("give keys for a choice by names", () => {
    const { selection, missing } = selectKeys(list, { provider: "codex", rawModel: "big-2", rawEffort: "xhigh", fallbacks: { provider: "never" } });
    expect(missing).toEqual([]);
    expect(selection).toEqual({ provider: "key-codex", model: "key-Big 2", rawEffort: "key-xhigh", fallbacks: ["deny-provider"] });
  });

  it("name the route of an answer", () => {
    expect(describeRoute(answer.route)).toBe("codex · vendor/big (big-2), answered by big-2-0101 · high");
  });

  it("carry the reason, the request and the attempts of an error", async () => {
    const err = await createClient(serve(error, 429))
      .ask({ prompt: "x" })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 429, code: "quota_exhausted", message: "the quota is used up", requestId: "req-1" });
    expect((err as ApiError).attempts).toEqual(typed<NonNullable<AskResult["attempts"]>>()(error.attempts));
    expect(describeRequest(err)).toBe("The AI usage quota is used up. (Request ID: req-1)");
  });

  it("stream the turns of a conversation", async () => {
    const stop = new AbortController();
    const got: ConversationEvent[] = [];
    const client = createClient({ baseUrl: "/api", fetch: (async () => sseResponse([events])) as typeof fetch });
    await streamEvents(client, "c", {
      signal: stop.signal,
      onEvent: (e) => {
        got.push(e);
        if (e.kind === "turn.cancelled") stop.abort();
      },
    });
    const kinds: Record<EventKind, true> = {
      "user.message": true,
      "turn.started": true,
      "assistant.text": true,
      "tool.use": true,
      "tool.result": true,
      "turn.completed": true,
      "turn.failed": true,
      "turn.cancelled": true,
    };
    expect(sorted([...new Set(got.map((e) => e.kind))])).toEqual(sorted(kinds));
    expect(buildTurns(got)).toEqual([
      {
        id: "turn-1",
        user: "Run the tests",
        assistant: "I will run them.\nOne moment — đợi chút.",
        tools: [{ name: "Bash", summary: "exit 1", done: true, isError: true, denied: true }],
        status: "completed",
        requestId: "req-1",
        usage: { inputTokens: 100, outputTokens: 20, totalTokens: 120 },
        route: { provider: "codex", model: "vendor/big", rawModel: "big-2", tier: "high", rawEffort: "xhigh", reportedModel: "big-2-0101" },
        history: "partial",
      },
      { id: "turn-2", user: "Again", assistant: "", tools: [], status: "failed", failure: "quota_exhausted", reason: "the quota is used up", retryAfterSeconds: 90 },
      { id: "turn-3", user: "Stop", assistant: "", tools: [], status: "cancelled" },
    ]);
  });
});

describe("the names of the server", () => {
  it("are the ones the types list", () => {
    const operations: Record<Operation, true> = { ask: true, jobs: true, chat: true };
    const modes: Record<Distribution["mode"], true> = { fixed: true, round_robin: true, weighted: true };
    const states: Record<AccountState, true> = { ok: true, busy: true, cooldown: true, auth_invalid: true, uncertain: true, disabled: true, corrupt: true };
    expect(sorted(names.operations)).toEqual(sorted(operations));
    expect(sorted(names.modes)).toEqual(sorted(modes));
    expect(sorted([...new Set(accountList.items.map((a) => a.state))])).toEqual(sorted(states));
  });

  it.each(Object.entries(names.errorStatus))("%s has a sentence of the page", (code, status) => {
    const text = describeRequest(new ApiError(status, code, "raw message"));
    // Only what is wrong with a request is best said by the server.
    if (code === "invalid_request") expect(text).toBe("raw message");
    else expect(text).not.toBe("raw message");
  });
});
