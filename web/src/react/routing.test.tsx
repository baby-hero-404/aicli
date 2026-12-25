import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import axe from "axe-core";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createClient, type RoutingSettings } from "../client";
import { choiceList, ev, fakeServer, jsonResponse, type FakeServerOptions } from "../client/testutil";
import { AicliProvider, AskPanel, Conversation, ConversationList, RoutingSettingsEditor } from "./index";

afterEach(cleanup);

const failure = (code: string, status: number, headers = {}) => jsonResponse({ error: { code, message: `server says ${code}` } }, status, headers);
const models = { "GET /models": () => jsonResponse(choiceList()) };

function mount(ui: React.ReactNode, opts: FakeServerOptions = {}) {
  const server = fakeServer({ ...opts, on: { ...models, ...opts.on } });
  const view = render(<AicliProvider client={createClient({ baseUrl: "/api", fetch: server.fetch })}>{ui}</AicliProvider>);
  return { server, user: userEvent.setup(), ...view };
}

const select = (name: string) => screen.getByRole<HTMLSelectElement>("combobox", { name });
const options = (name: string) => within(select(name)).getAllByRole("option").map((o) => o.textContent);
const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>("button", { name });
const radio = (name: string) => screen.getByRole<HTMLInputElement>("radio", { name });
const openAdvanced = async (user: UserEvent) => {
  await user.click(radio("Advanced"));
  await screen.findByRole("group", { name: "Model choice" });
};
const chooseQuality = async (user: UserEvent, tier: string) => {
  await user.click(radio("By quality"));
  await user.click(await screen.findByRole("radio", { name: tier }));
};
const alertText = async () => (await screen.findByRole("alert")).textContent;
const answer = { text: "42", requested: {}, route: { provider: "codex", model: "brook", rawModel: "brook", effort: "low" }, dispatches: 1, elapsedMs: 5 };

describe("<AskPanel>", () => {
  it("sends only the prompt without loading a catalog and shows which model answered", async () => {
    const { server, user, container } = mount(<AskPanel />, { on: { "POST /ask": () => jsonResponse(answer) } });
    expect(screen.queryByRole("combobox")).toBeNull();
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "why?");
    await user.click(button("Ask"));
    await screen.findByText("42");
    expect(screen.getByText("Automatic")).toBeTruthy();
    expect(screen.getByText("Provider: codex · Model: brook · Effort: low")).toBeTruthy();
    expect(screen.getByText("5 ms · 1 dispatch")).toBeTruthy();
    expect(server.callsTo("/models")).toEqual([]);
    expect(server.callsTo("/ask")[0]?.body).toEqual({ prompt: "why?" });
    expect((await axe.run(container, { rules: { "color-contrast": { enabled: false } } })).violations).toEqual([]);
  });

  it("marks a model that only runs when chosen, and offers its effort only then", async () => {
    const list = choiceList();
    const k = (name: string) => ({ key: `1:${name}`, name });
    list.efforts.push(k("max"));
    list.models.push(k("dear"));
    list.providers[0]!.models.push({ ...k("dear-1"), id: "dear", rawId: "dear-1", tier: "high", onlyNamed: true, efforts: ["max"] });
    const { server, user } = mount(<AskPanel />, { on: { "GET /models": () => jsonResponse(list), "POST /ask": () => jsonResponse(answer) } });
    await openAdvanced(user);
    expect(options("Effort")).toEqual(["Auto", "low", "high"]);
    await user.selectOptions(select("Model"), "dear");
    expect(options("Effort")).toEqual(["Auto", "max"]);
    await user.selectOptions(select("Model"), "");
    await user.selectOptions(select("Provider"), "codex");
    expect(options("Model")).toEqual(["Auto", "brook", "atlas", "dear-1 (only when chosen)"]);
    expect(options("Effort")).toEqual(["Auto", "low", "high"]);
    await user.selectOptions(select("Model"), "dear-1");
    await user.selectOptions(select("Effort"), "max");
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "why?");
    await user.click(button("Ask"));
    await screen.findByText("42");
    expect(server.callsTo("/ask")[0]?.body).toEqual({ prompt: "why?", selection: { provider: "1:codex", model: "1:dear-1", effort: "1:max" } });
  });

  it("shows the model that answered when the CLI reports another one", async () => {
    const { user } = mount(<AskPanel />, { on: { "POST /ask": () => jsonResponse({ ...answer, route: { ...answer.route, reportedModel: "brook-mini" } }) } });
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "why?");
    await user.click(button("Ask"));
    await screen.findByText("Provider: codex · Model: brook, answered by brook-mini · Effort: low");
  });

  describe("what was tried", () => {
    const quota = { provider: "codex", rawModel: "brook", reason: "quota_exhausted", startedAt: "2026-12-23T03:00:00Z", elapsedMs: 1240 };
    const good = { provider: "claude", rawModel: "spring", startedAt: "2026-12-23T03:00:02Z", elapsedMs: 300 };
    const ask = async (body: unknown, status = 200) => {
      const view = mount(<AskPanel />, { on: { "POST /ask": () => jsonResponse(body, status) } });
      await view.user.type(screen.getByRole("textbox", { name: "Prompt" }), "why?");
      await view.user.click(button("Ask"));
      return view;
    };
    const items = () => within(screen.getByRole("list", { name: "What was tried" })).getAllByRole("listitem").map((i) => i.textContent);

    it("is listed with an answer that needed more than one start", async () => {
      const { user, container } = await ask({ ...answer, dispatches: 2, attempts: [quota, good] });
      await user.click(await screen.findByText("What was tried (2)"));
      expect(items()).toEqual(["codex · brook: The AI usage quota is used up. (1.2 s)", "claude · spring: answered (0.3 s)"]);
      expect((await axe.run(container, { rules: { "color-contrast": { enabled: false } } })).violations).toEqual([]);
    });

    it("is not worth a list when the first start answered", async () => {
      await ask({ ...answer, attempts: [good] });
      await screen.findByText("42");
      expect(screen.queryByText(/What was tried/)).toBeNull();
    });

    it("is listed beside an error, even for one start, and goes away with the next prompt", async () => {
      let status = 502;
      const { user } = mount(<AskPanel />, {
        on: {
          "POST /ask": () =>
            status === 200 ? jsonResponse(answer) : jsonResponse({ error: { code: "cli_failed", message: "x" }, attempts: [{ ...good, reason: "cli_failed" }] }, status),
        },
      });
      await user.type(screen.getByRole("textbox", { name: "Prompt" }), "why?");
      await user.click(button("Ask"));
      expect(await alertText()).toBe("The AI tool failed. Its output is not shown here.");
      await user.click(screen.getByText("What was tried (1)"));
      expect(items()).toEqual(["claude · spring: The AI tool failed. Its output is not shown here. (0.3 s)"]);
      status = 200;
      await user.click(button("Ask"));
      await screen.findByText("42");
      expect(screen.queryByText(/What was tried/)).toBeNull();
    });

    it("is left out when no CLI was started", async () => {
      await ask({ error: { code: "no_eligible_route", message: "x" } }, 404);
      await screen.findByRole("alert");
      expect(screen.queryByText(/What was tried/)).toBeNull();
    });
  });

  it("answers instead of running a task that the host took away", async () => {
    const on = { "POST /ask": () => jsonResponse(answer), "POST /run": () => jsonResponse(answer) };
    const server = fakeServer({ on: { ...models, ...on } });
    const client = createClient({ baseUrl: "/api", fetch: server.fetch });
    const ui = (tasks: { key: string; label: string }[]) => <AicliProvider client={client}><AskPanel tasks={tasks} /></AicliProvider>;
    const user = userEvent.setup();
    const { rerender } = render(ui([{ key: "a", label: "A" }, { key: "b", label: "B" }]));
    await user.selectOptions(select("Work on"), "b");
    expect(button("Run")).toBeTruthy();
    rerender(ui([{ key: "a", label: "A" }]));
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "go");
    await user.click(button("Ask"));
    await screen.findByText("42");
    expect(server.callsTo("/ask")).toHaveLength(1);
  });

  it("never offers Ask as a substitute for a workspace missing its key", async () => {
    const { server, user } = mount(<AskPanel task={{ key: "", label: "Workspace" }} />);
    const job = await screen.findByRole("region", { name: "Run task" });
    expect(within(job).getByRole("alert").textContent).toMatch(/task key/);
    expect(button("Run").disabled).toBe(true);
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "work{Control>}{Enter}{/Control}");
    expect(screen.queryByRole("button", { name: "Ask" })).toBeNull();
    expect(server.calls.filter((c) => c.method === "POST")).toEqual([]);
  });

  it("leaves composing keystrokes to the IME and reports dispatches and tokens on the actual send", async () => {
    const { user, server } = mount(<AskPanel />, {
      on: { "POST /ask": () => jsonResponse({ ...answer, dispatches: 2, usage: { tokens: 81, costUsd: 0 } }) },
    });
    const prompt = screen.getByRole("textbox", { name: "Prompt" });
    await user.type(prompt, "draft");
    await act(async () => { fireEvent.keyDown(prompt, { key: "Enter", ctrlKey: true, isComposing: true }); });
    expect(server.callsTo("/ask")).toHaveLength(0);
    await user.keyboard("{Control>}{Enter}{/Control}");
    await screen.findByText("5 ms · 2 dispatches · 81 tokens");
    expect(server.callsTo("/ask")).toHaveLength(1);
    expect(document.activeElement).toBe(prompt);
  });

  it("keeps focus on the primary action while working and after cancelling", async () => {
    const user = userEvent.setup();
    const client = createClient({
      baseUrl: "/api",
      fetch: async (_url, init) => new Response(new ReadableStream({
        start(controller) {
          init?.signal?.addEventListener("abort", () => controller.error(new DOMException("Cancelled", "AbortError")));
        },
      })),
    });
    render(<AicliProvider client={client}><AskPanel /></AicliProvider>);
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "slow");
    await user.click(button("Ask"));
    expect(document.activeElement).toBe(button("Cancel"));
    await user.keyboard("{Enter}");
    await screen.findByText("Cancelled.");
    expect(document.activeElement).toBe(button("Ask"));
  });

  it("keeps the same prompt but sends only the active level's choices, even after configuring fallbacks", async () => {
    const { user, server } = mount(<AskPanel examplePrompt="Compare stacks and queues" />, { on: { "POST /ask": () => jsonResponse(answer) } });
    await user.click(button("Use example"));
    const prompt = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Prompt" });
    expect(prompt).toBe(document.activeElement);
    await user.type(prompt, ".");
    await chooseQuality(user, "High");
    expect(screen.queryByRole("combobox")).toBeNull();
    await openAdvanced(user);
    expect(select("Quality").value).toBe("high");
    await user.selectOptions(select("Provider"), "codex");
    await user.selectOptions(select("Model"), "brook");
    await user.selectOptions(select("Effort"), "raw:ultra");
    await user.click(screen.getByText("Fallback options"));
    expect(options("Another model")).toEqual(["Default", "Allow", "Never"]);
    await user.selectOptions(select("Another model"), "Never");
    await user.selectOptions(select("Another provider"), "Allow");
    expect(screen.getByText("Fallback options (2 set)")).toBeTruthy();
    await user.selectOptions(select("Another provider"), "Default");
    expect(screen.getByText("Fallback options (1 set)")).toBeTruthy();
    expect(server.callsTo("/ask")).toHaveLength(0);

    await user.click(radio("Prompt only"));
    await user.click(button("Ask"));
    await screen.findByText("42");
    await user.click(radio("By quality"));
    expect((await screen.findByRole<HTMLInputElement>("radio", { name: "High" })).checked).toBe(true);
    await user.click(button("Ask"));
    await screen.findByText("42");
    await openAdvanced(user);
    expect(select("Effort").value).toBe("raw:ultra");
    await user.click(button("Ask"));
    await screen.findByText("42");
    const text = "Compare stacks and queues.";
    expect(server.callsTo("/ask").map((c) => c.body)).toEqual([
      { prompt: text },
      { prompt: text, selection: { tier: "1:high" } },
      { prompt: text, selection: { provider: "1:codex", model: "1:brook", rawEffort: "1:ultra", fallbacks: ["1:no-model"] } },
    ]);
  });

  it("keeps model quality separate from reasoning effort and compares the request with the returned route", async () => {
    const { user, server } = mount(<AskPanel />, {
      on: { "POST /ask": () => jsonResponse({ ...answer, requested: { tier: "high", effort: "low" }, route: { provider: "codex", rawModel: "atlas", tier: "high", effort: "low" } }) },
    });
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "compare");
    await user.click(radio("By quality"));
    await screen.findByRole("radio", { name: "High" });
    expect(screen.queryByRole("radio", { name: "Low" })).toBeNull();
    expect(button("Ask").disabled).toBe(true);
    await user.click(radio("High"));
    await openAdvanced(user);
    await user.selectOptions(select("Effort"), "low");
    await user.click(button("Ask"));
    await screen.findByText("Quality: high · Effort: low");
    expect(screen.getByText("Provider: codex · Model: atlas · Quality: high · Effort: low")).toBeTruthy();
    expect(server.callsTo("/ask")[0]?.body).toEqual({ prompt: "compare", selection: { tier: "1:high", effort: "1:low" } });
  });

  it("offers only what goes with the earlier choices, and keeps a shared model across providers", async () => {
    const { server, user } = mount(<AskPanel />, { on: { "POST /ask": () => jsonResponse(answer) } });
    await openAdvanced(user);
    expect(options("Provider")).toEqual(["Auto", "codex", "claude", "agy (unavailable)"]);
    expect(screen.getByText(/agy: There is no usable list of models yet/)).toBeTruthy();
    expect(screen.getByText(/out of date/)).toBeTruthy();
    await user.selectOptions(select("Provider"), "codex");
    expect(options("Model")).toEqual(["Auto", "brook", "atlas"]);
    await user.selectOptions(select("Model"), "brook");
    expect(options("Effort")).toEqual(["Auto", "low", "ultra (codex only)"]);
    expect(select("Quality").disabled).toBe(true);
    await user.selectOptions(select("Model"), "atlas");
    await user.selectOptions(select("Provider"), "claude");
    expect(select("Model").value).toBe("atlas-v2");
    expect(options("Effort")).toEqual(["Auto", "high"]);
    await user.click(screen.getByText("Fallback options"));
    await user.selectOptions(select("Another provider"), "Allow");
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask"));
    await screen.findByText("42");
    expect(server.callsTo("/ask")[0]?.body).toEqual({ prompt: "x", selection: { provider: "1:claude", model: "1:atlas-v2", fallbacks: ["1:provider"] } });
  });

  it("fetches new keys when the old ones expired, and keeps the prompt and the choice", async () => {
    let generation = 1;
    const { server, user } = mount(<AskPanel />, {
      on: {
        "GET /models": () => jsonResponse(choiceList(String(generation))),
        "POST /ask": (body) => ((body as { selection: { tier: string } }).selection.tier.startsWith("2:") ? jsonResponse(answer) : (generation++, failure("choice_expired", 409))),
      },
    });
    await chooseQuality(user, "High");
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask"));
    expect(await alertText()).toMatch(/have changed/);
    await waitFor(() => expect(server.callsTo("/models")).toHaveLength(2));
    expect(radio("High").checked).toBe(true);
    await user.click(button("Ask"));
    await screen.findByText("42");
  });

  it("sends nothing while the list is gone and something was chosen, and keeps the choice", async () => {
    let lists = 0;
    const { server, user } = mount(<AskPanel />, {
      on: {
        "GET /models": () => (++lists === 2 ? failure("internal", 500) : jsonResponse(choiceList(String(lists)))),
        "POST /ask": (body) => ((body as { selection: { tier?: string } }).selection.tier === "3:high" ? jsonResponse(answer) : failure("choice_expired", 409)),
      },
    });
    await chooseQuality(user, "High");
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask")); // refused, and the refresh fails
    await screen.findByRole("button", { name: "Reload models" });
    expect(button("Ask").disabled).toBe(true);
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "{Control>}{Enter}{/Control}");
    expect(server.callsTo("/ask")).toHaveLength(1);
    await user.click(button("Reload models"));
    expect((await screen.findByRole<HTMLInputElement>("radio", { name: "High" })).checked).toBe(true);
    await user.click(button("Ask"));
    await screen.findByText("42");
  });

  it("still sends a prompt without choices while the list is gone", async () => {
    const { server, user } = mount(<AskPanel />, { on: { "GET /models": () => failure("internal", 500), "POST /ask": () => jsonResponse(answer) } });
    await user.click(radio("By quality"));
    await screen.findByRole("button", { name: "Reload models" });
    await user.click(radio("Prompt only"));
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask"));
    await screen.findByText("42");
    expect(server.callsTo("/ask")[0]?.body).toEqual({ prompt: "x" });
  });

  it("says why there is nothing to choose, and tries again", async () => {
    let broken = true;
    const { user } = mount(<AskPanel />, { on: { "GET /models": () => (broken ? failure("internal", 500) : jsonResponse(choiceList())) } });
    await user.click(radio("Advanced"));
    expect(await alertText()).toMatch(/server had a problem/);
    broken = false;
    await user.click(button("Reload models"));
    await screen.findByRole("group", { name: "Model choice" });
  });

  it.each([
    ["quota_exhausted", 429, { "Retry-After": "7200" }, /2 hours/],
    ["no_eligible_route", 404, {}, /matches these choices/],
    ["forbidden", 403, {}, /not allowed/],
    ["cli_failed", 502, {}, /AI tool failed/],
    ["internal", 500, {}, /server had a problem/],
  ])("explains %s", async (code, status, headers, want) => {
    const { user } = mount(<AskPanel />, { on: { "POST /ask": () => failure(code, status, headers) } });
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask"));
    expect(await alertText()).toMatch(want);
  });

  it.each([
    ["internal", 500, "The server had a problem. Try again in a moment. (Request ID: r1)"],
    ["cli_failed", 502, "The AI tool failed. Its output is not shown here. (Request ID: r1)"],
    ["quota_exhausted", 429, "The AI usage quota is used up. (Request ID: r1)"],
    ["message_too_large", 413, "That message is too long."],
    ["forbidden", 403, "You are not allowed to do this."],
  ])("shows the request ID with %s only when it helps", async (code, status, want) => {
    const { user } = mount(<AskPanel />, {
      on: { "POST /ask": () => jsonResponse({ error: { code, message: "x", requestId: "r1" } }, status) },
    });
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "x");
    await user.click(button("Ask"));
    expect(await alertText()).toBe(want);
  });

  it("uses only job choices and the assigned task when submitting a dedicated workspace prompt by keyboard", async () => {
    const { server, user } = mount(<AskPanel task={{ key: "repo", label: "My project" }} />, {
      on: { "POST /runs": () => jsonResponse(answer) },
    });
    await chooseQuality(user, "High");
    expect(screen.getByText("My project")).toBeTruthy();
    expect(screen.queryByRole("combobox", { name: "Work on" })).toBeNull();
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "inspect{Control>}{Enter}{/Control}");
    await screen.findByText("42");
    expect(server.callsTo("/models").map((c) => c.url)).toEqual(["/api/models?for=jobs"]);
    expect(server.callsTo("/ask")).toEqual([]);
    expect(server.callsTo("/runs").map((c) => c.body)).toEqual([{ task: "repo", prompt: "inspect", selection: { tier: "1:high" } }]);
  });

  it("runs a job on a task with the choices for jobs", async () => {
    const { server, user } = mount(<AskPanel tasks={[{ key: "repo", label: "My project" }]} />, { on: { "POST /runs": () => jsonResponse(answer) } });
    await user.selectOptions(screen.getByRole("combobox", { name: "Work on" }), "My project");
    await openAdvanced(user);
    expect(server.callsTo("/models").map((c) => c.url)).toEqual(["/api/models?for=jobs"]);
    await user.type(screen.getByRole("textbox", { name: "Prompt" }), "fix");
    await user.click(button("Run"));
    await screen.findByText("42");
    expect(server.callsTo("/runs")[0]?.body).toEqual({ task: "repo", prompt: "fix", selection: {} });
  });
});

describe("routed conversations", () => {
  const route = { provider: "codex", model: "brook", rawModel: "brook", tier: "medium" };
  const info = { profile: undefined, task: "repo", route };

  it("starts one on a task with the chosen route", async () => {
    const onSelect = vi.fn();
    const { server, user } = mount(<ConversationList tasks={[{ key: "repo", label: "My project" }]} onSelect={onSelect} />, { info });
    await chooseQuality(user, "High");
    await user.click(button("New conversation"));
    await waitFor(() => expect(onSelect).toHaveBeenCalledWith("c-new"));
    expect(server.calls.find((c) => c.method === "POST")?.body).toEqual({ task: "repo", selection: { tier: "1:high" } });
    expect(server.callsTo("/profiles")).toHaveLength(0);
    expect(server.callsTo("/models")[0]?.url).toBe("/api/models?for=chat"); // not every model that does a job can continue
    expect(screen.getAllByText("My project").length).toBeGreaterThan(0);
  });

  it("lets one message choose among the models of its provider only", async () => {
    const { server, user } = mount(<Conversation conversationId="c1" />, { info: { ...info, locks: ["effort"] } });
    await user.click(await screen.findByText("Model for the next message"));
    await screen.findByRole("group", { name: "Model choice" });
    expect(screen.queryByRole("combobox", { name: "Provider" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Effort" })).toBeNull();
    await user.selectOptions(select("Model"), "atlas");
    const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Message" });
    await waitFor(() => expect(box.disabled).toBe(false));
    await user.type(box, "go");
    await user.click(button("Send"));
    await waitFor(() => expect(server.callsTo("/messages")).toHaveLength(1));
    expect(server.callsTo("/messages")[0]?.body).toMatchObject({ message: "go", selection: { provider: "1:codex", model: "1:atlas" } });
    expect(server.callsTo("/models")[0]?.url).toBe("/api/models?for=chat"); // not every model that does a job can continue
    // The choice was for that message: the next one is on Auto again.
    await waitFor(() => expect(select("Model").value).toBe(""));
  });

  it("keeps the choice for a message when sending it failed", async () => {
    const { server, user } = mount(<Conversation conversationId="c1" />, { info, on: { "POST /conversations/c1/messages": () => failure("busy", 503) } });
    await user.click(await screen.findByText("Model for the next message"));
    await screen.findByRole("group", { name: "Model choice" });
    await user.selectOptions(select("Model"), "atlas");
    const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Message" });
    await waitFor(() => expect(box.disabled).toBe(false));
    await user.type(box, "go");
    await user.click(button("Send"));
    await alertText();
    expect(server.callsTo("/messages")).toHaveLength(1);
    expect(select("Model").value).toBe("atlas");
    expect(box.value).toBe("go");
  });

  it("switches only after saying what the other provider gets, and follows the route afterwards", async () => {
    let now: object = info;
    const base = { id: "c1", resumable: true, createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z" };
    const { server, user } = mount(<Conversation conversationId="c1" />, {
      on: {
        "GET /conversations/c1": () => jsonResponse({ ...base, ...now }),
        "POST /conversations/c1/switch": () => jsonResponse({ ...base, ...(now = { ...info, switchTo: "claude" }) }, 202),
      },
    });
    await user.click(await screen.findByText("Model for the next message"));
    await user.click(await screen.findByRole("button", { name: "Switch provider…" }));
    const panel = within(screen.getByRole("group", { name: "Switch provider" }));
    expect(panel.getByRole("combobox", { name: "Provider" }).textContent).not.toMatch("codex");
    expect(panel.getByRole<HTMLButtonElement>("button", { name: "Switch" }).disabled).toBe(true);
    await user.selectOptions(panel.getByRole("combobox", { name: "Provider" }), "claude");
    expect(panel.getByText(/claude will get the messages of this conversation/)).toBeTruthy();
    // It is told apart from the choice for the next message.
    expect(panel.getByRole("group", { name: "Switch to" })).toBeTruthy();
    expect(screen.getAllByRole("group", { name: "Model choice" })).toHaveLength(1);
    await user.click(panel.getByRole("button", { name: "Switch" }));
    await screen.findByText("The next message goes to claude.");
    expect(server.callsTo("/switch")[0]?.body).toEqual({ selection: { provider: "1:claude" } });

    now = { ...info, route: { provider: "claude", model: "atlas", rawModel: "atlas-v2" } };
    act(() => {
      server.push(ev(1, "user.message", { text: "go" }));
      server.push(ev(2, "turn.completed", { meta: { provider: "claude", model: "atlas", raw_model: "atlas-v2", effort: "high" } }));
    });
    await screen.findByText("claude · atlas (atlas-v2) · high");
    await screen.findByText("claude · atlas (atlas-v2)");
  });

  it("forgets the choice for the next message once a switch was asked for", async () => {
    const { server, user } = mount(<Conversation conversationId="c1" />, {
      info,
      on: { "POST /conversations/c1/switch": () => jsonResponse({ id: "c1", resumable: true, createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z", ...info, switchTo: "claude" }, 202) },
    });
    await user.click(await screen.findByText("Model for the next message"));
    await screen.findByRole("group", { name: "Model choice" });
    await user.selectOptions(select("Model"), "atlas");
    await user.click(button("Switch provider…"));
    const panel = within(screen.getByRole("group", { name: "Switch provider" }));
    await user.selectOptions(panel.getByRole("combobox", { name: "Provider" }), "claude");
    await user.click(panel.getByRole("button", { name: "Switch" }));
    await screen.findByText("The next message goes to claude.");
    const box = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Message" });
    await waitFor(() => expect(box.disabled).toBe(false));
    await user.type(box, "go");
    await user.click(button("Send"));
    await waitFor(() => expect(server.callsTo("/messages")).toHaveLength(1));
    expect(server.callsTo("/messages")[0]?.body).toMatchObject({ message: "go" });
    expect(server.callsTo("/messages")[0]?.body).not.toHaveProperty("selection");
  });

  it("moves to another login of the provider only when asked to, and says what a new session was told", async () => {
    const base = { id: "c1", resumable: true, createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z" };
    let now: object = { ...info, canSwitchLogin: true };
    let refuse = true;
    const { server, user } = mount(<Conversation conversationId="c1" />, {
      on: {
        "GET /conversations/c1": () => jsonResponse({ ...base, ...now }),
        "POST /conversations/c1/switch": () =>
          refuse ? failure("login_unavailable", 409) : jsonResponse({ ...base, ...(now = { ...info, canSwitchLogin: true, anotherLogin: true }) }, 202),
      },
    });
    await user.click(await screen.findByText("Model for the next message"));
    await user.click(await screen.findByRole("button", { name: "Use another login…" }));
    const panel = within(screen.getByRole("group", { name: "Use another login" }));
    expect(panel.getByText(/new session under another codex login/)).toBeTruthy();
    expect(server.callsTo("/switch")).toHaveLength(0);
    await user.click(panel.getByRole("button", { name: "Use another login" }));
    expect(await alertText()).toMatch(/No other codex login can take this conversation/);
    refuse = false;
    await user.click(panel.getByRole("button", { name: "Use another login" }));
    await screen.findByText("The next message goes to another codex login.");
    expect(server.callsTo("/switch")[1]?.body).toEqual({ anotherLogin: true });

    now = { ...info, canSwitchLogin: true };
    act(() => {
      server.push(ev(1, "user.message", { text: "go" }));
      server.push(ev(2, "turn.completed", { meta: { provider: "codex", raw_model: "brook", history: "partial" } }));
    });
    await screen.findByText(/did not get the older messages/);
    await screen.findByRole("button", { name: "Use another login…" });
  });

  it("offers no other login where the server allows none", async () => {
    const { user } = mount(<Conversation conversationId="c1" />, { info });
    await user.click(await screen.findByText("Model for the next message"));
    await screen.findByRole("button", { name: "Switch provider…" });
    expect(screen.queryByRole("button", { name: "Use another login…" })).toBeNull();
  });

  it("keeps the conversation where it is when the switch is refused", async () => {
    const { user } = mount(<Conversation conversationId="c1" />, { info, on: { "POST /conversations/c1/switch": () => failure("forbidden", 403) } });
    await user.click(await screen.findByText("Model for the next message"));
    await user.click(await screen.findByRole("button", { name: "Switch provider…" }));
    await user.selectOptions(select("Provider"), "claude");
    await user.click(button("Switch"));
    expect(await alertText()).toMatch(/may not be shown to that provider/);
    await user.click(button("Stay with codex"));
    expect(button("Switch provider…")).toBeTruthy();
  });
});

describe("<RoutingSettingsEditor>", () => {
  const saved = (over: Partial<RoutingSettings> = {}): RoutingSettings => ({
    revision: 4,
    settings: { tier: "high" },
    effective: { tier: "high", provider_order: ["claude", "codex"], tier_fallback: false },
    sources: { tier: "personal", provider_order: "administrator", tier_fallback: "library" },
    editable: ["tier", "effort", "tier_fallback", "tier_effort"],
    ...over,
  });

  it("shows where values come from and saves only what changed", async () => {
    const { server, user, container } = mount(<RoutingSettingsEditor scope="preferences" />, {
      on: { "GET /routing/preferences": () => jsonResponse(saved()), "PATCH /routing/preferences": () => jsonResponse(saved({ revision: 5, settings: { effort: "low" } })) },
    });
    const row = (await screen.findByText("Order of providers")).closest("tr")!;
    expect(row.textContent).toMatch(/claude, codex.*set by an administrator/);
    expect(within(row).queryByRole("textbox")).toBeNull();
    expect(button("Save").disabled).toBe(true);
    await user.selectOptions(select("Effort"), "low");
    await user.selectOptions(select("Use a lower quality when quota is used up"), "false");
    await user.type(screen.getByRole("textbox", { name: "Effort by quality" }), '{{"high":"high"}');
    await user.click(button("Reset Quality"));
    await user.click(button("Save"));
    await screen.findByText("Saved.");
    expect(server.calls.find((c) => c.method === "PATCH")?.body).toEqual({
      revision: 4,
      set: { effort: "low", tier_fallback: false, tier_effort: { high: "high" } },
      reset: ["tier"],
    });
    expect((await axe.run(container, { rules: { "color-contrast": { enabled: false } } })).violations).toEqual([]);
  });

  it("keeps the changes beside the newer values after a conflict", async () => {
    let revision = 4;
    const { server, user } = mount(<RoutingSettingsEditor scope="preferences" />, {
      on: {
        "GET /routing/preferences": () => jsonResponse(saved({ revision })),
        "PATCH /routing/preferences": (b) => ((b as { revision: number }).revision === 9 ? jsonResponse(saved({ revision: 10 })) : ((revision = 9), failure("conflict", 409))),
      },
    });
    await screen.findByRole("button", { name: "Save" });
    await user.selectOptions(select("Effort"), "high");
    await user.click(button("Save"));
    expect(await alertText()).toMatch(/Somebody else changed/);
    expect(select("Effort").value).toBe("high");
    await user.click(button("Save"));
    await screen.findByText("Saved.");
    expect(server.calls.filter((c) => c.method === "PATCH")).toHaveLength(2);
  });

  it("does not send text that is no JSON, and offers nothing to change when all is read-only", async () => {
    const { server, user, unmount } = mount(<RoutingSettingsEditor scope="preferences" />, { on: { "GET /routing/preferences": () => jsonResponse(saved()) } });
    await user.type(await screen.findByRole("textbox", { name: "Effort by quality" }), "high");
    await user.click(button("Save"));
    expect(await alertText()).toMatch(/not valid JSON/);
    expect(server.calls.some((c) => c.method === "PATCH")).toBe(false);
    unmount();
    mount(<RoutingSettingsEditor scope="policy" />, { on: { "GET /routing/policy": () => jsonResponse(saved({ editable: [] })) } });
    await screen.findByText(/but not change them/);
    expect(screen.queryByRole("button")).toBeNull();
  });
});
