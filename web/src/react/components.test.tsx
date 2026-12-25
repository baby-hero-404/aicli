import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import axe from "axe-core";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createClient } from "../client";
import { ev, fakeServer, jsonResponse, type FakeServerOptions } from "../client/testutil";
import { AicliProvider, Conversation, ConversationList, MessageInput, TurnStatus } from "./index";

afterEach(cleanup);

function mount(opts: FakeServerOptions = {}, ui?: (id: string) => React.ReactNode) {
  const server = fakeServer(opts);
  const client = createClient({ baseUrl: "/api", fetch: server.fetch, getHeaders: () => ({ Authorization: "Bearer test" }) });
  const view = render(<AicliProvider client={client}>{ui ? ui("c1") : <Conversation conversationId="c1" />}</AicliProvider>);
  return { server, client, ...view };
}

const isDisabled = (el: HTMLElement): boolean => (el as HTMLButtonElement | HTMLTextAreaElement | HTMLSelectElement).disabled;
const textbox = () => screen.getByRole("textbox", { name: "Message" });
const sendButton = () => screen.getByRole("button", { name: "Send" });
const open = () => waitFor(() => expect(isDisabled(textbox())).toBe(false));

const history = [
  ev(1, "user.message", { text: "hello there" }),
  ev(2, "turn.started"),
  ev(3, "assistant.text", { text: "Hi! " }),
  ev(4, "assistant.text", { text: "How can I help?" }),
  ev(5, "turn.completed"),
];

describe("<MessageInput>", () => {
  it("shows each suggestion once and disables only those over maxLength", async () => {
    const user = userEvent.setup();
    render(<MessageInput maxLength={4} suggestions={["List", "List", "Build"]} onSend={vi.fn()} />);
    const tooLong = screen.getByRole("button", { name: "Build" });
    expect(isDisabled(tooLong)).toBe(true);
    await user.click(tooLong);
    expect((textbox() as HTMLTextAreaElement).value).toBe("");
    await user.click(screen.getByRole("button", { name: "List" }));
    expect((textbox() as HTMLTextAreaElement).value).toBe("List");
  });

  it("hides suggestions while disabled or while the user has a typed draft", async () => {
    const user = userEvent.setup();
    const props = { suggestions: ["Inspect files"], onSend: vi.fn() };
    const { rerender } = render(<MessageInput {...props} disabled />);
    const suggestion = () => screen.queryByRole("button", { name: "Inspect files" });
    expect(suggestion()).toBeNull();
    rerender(<MessageInput {...props} />);
    expect(suggestion()).not.toBeNull();
    await user.type(textbox(), "My draft");
    expect(suggestion()).toBeNull();
    await user.clear(textbox());
    expect(suggestion()).not.toBeNull();
  });
});

describe("<TurnStatus>", () => {
  afterEach(() => vi.useRealTimers());

  const status = () => screen.getByRole("status").textContent;
  const props = { connection: "open", working: true, cancelling: false, onCancel: vi.fn() } as const;

  it("says so when the CLI has shown nothing for a while", () => {
    vi.useFakeTimers();
    const { rerender } = render(<TurnStatus {...props} silent />);
    act(() => vi.advanceTimersByTime(14_000));
    expect(status()).toMatch("Working…");
    act(() => vi.advanceTimersByTime(2_000));
    expect(status()).toMatch("No output from the CLI yet");
    expect(screen.getByRole("button", { name: "Cancel" })).not.toBeNull();

    rerender(<TurnStatus {...props} silent={false} />); // the first output arrived
    expect(status()).toMatch("Working…");
    rerender(<TurnStatus {...props} silent />); // the next turn starts counting again
    expect(status()).toMatch("Working…");
  });

  it("does not say so while output arrives or nothing runs", () => {
    vi.useFakeTimers();
    const { rerender } = render(<TurnStatus {...props} />);
    act(() => vi.advanceTimersByTime(60_000));
    expect(status()).toMatch("Working…");
    rerender(<TurnStatus {...props} working={false} silent />);
    act(() => vi.advanceTimersByTime(60_000));
    expect(status()).toBe("");
  });
});

describe("<Conversation>", () => {
  it("says that the CLI is silent until its first output", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const { server } = mount({ history: [ev(1, "user.message", { text: "hi" }), ev(2, "turn.started")] });
      // Both the turn and the open connection: before that the line says "Connecting…".
      await waitFor(() => expect(screen.getByRole("status").textContent).toMatch("Working…"));
      await act(async () => {}); // the line is on the page before the effect that starts its timer
      act(() => vi.advanceTimersByTime(16_000));
      expect(screen.getByRole("status").textContent).toMatch("No output from the CLI yet");
      act(() => server.push(ev(3, "assistant.text", { text: "Hello." })));
      await screen.findByText("Hello.");
      expect(screen.getByRole("status").textContent).toMatch("Working…");
    } finally {
      vi.useRealTimers();
    }
  });

  it("follows new output unless the reader has scrolled up", async () => {
    const { server } = mount();
    await open();
    const log = screen.getByRole("log");
    Object.defineProperties(log, { scrollHeight: { value: 600 }, clientHeight: { value: 200 } });
    act(() => server.push(ev(1, "assistant.text", { text: "first" })));
    await screen.findByText("first");
    expect(log.scrollTop).toBe(400);
    log.scrollTop = 50;
    fireEvent.scroll(log);
    act(() => server.push(ev(2, "assistant.text", { text: " second" })));
    await screen.findByText("first second");
    expect(log.scrollTop).toBe(50);
    log.scrollTop = 399;
    fireEvent.scroll(log);
    act(() => server.push(ev(3, "assistant.text", { text: " third" })));
    await screen.findByText("first second third");
    expect(log.scrollTop).toBe(400);
  });

  it("shows the history the stream replays", async () => {
    mount({ history });
    await screen.findByText("hello there");
    expect(screen.getByText("Hi! How can I help?")).toBeTruthy();
    await open();
  });

  it("renders CLI output as text, never as HTML", async () => {
    const payload = '<img src=x onerror="window.__pwned=1"><script>window.__pwned=1</script>';
    const { container } = mount({ history: [ev(1, "user.message", { text: payload }), ev(2, "assistant.text", { text: payload }), ev(3, "turn.completed")] });
    await waitFor(() => expect(screen.getAllByText(payload)).toHaveLength(2));
    expect(container.querySelector("img, script")).toBeNull();
    expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined();
  });

  it("keeps Send disabled until the stream is open, and asks for all history first", async () => {
    const { server } = mount();
    expect(isDisabled(textbox())).toBe(true);
    await open();
    expect(server.streams[0]?.lastEventId).toBe("0");
    expect(server.callsTo("/stream")[0]?.headers.get("Authorization")).toBe("Bearer test");
  });

  it("sends a message with an idempotency key, then stays busy until the turn finishes", async () => {
    const user = userEvent.setup();
    const { server } = mount();
    await open();
    await user.type(textbox(), "build it");
    await user.click(sendButton());

    await waitFor(() => expect(server.callsTo("/messages")).toHaveLength(1));
    const body = server.callsTo("/messages")[0]?.body as { message: string; clientMessageId: string };
    expect(body.message).toBe("build it");
    expect(body.clientMessageId).toMatch(/^[A-Za-z0-9_-]{1,64}$/);
    expect((textbox() as HTMLTextAreaElement).value).toBe("");

    // Accepted, but no event yet: still busy.
    expect(isDisabled(textbox())).toBe(true);
    expect(screen.getByRole("status").textContent).toMatch("Working…");

    act(() => {
      server.push(ev(1, "user.message", { turnId: "t-new", text: "build it" }));
      server.push(ev(2, "turn.started", { turnId: "t-new" }));
      server.push(ev(3, "assistant.text", { turnId: "t-new", text: "Done." }));
    });
    await screen.findByText("Done.");
    expect(isDisabled(textbox())).toBe(true); // the turn is still running

    act(() => server.push(ev(4, "turn.completed", { turnId: "t-new" })));
    await waitFor(() => expect(isDisabled(textbox())).toBe(false));
  });

  it("sends with Ctrl+Enter and ignores blank messages", async () => {
    const user = userEvent.setup();
    const { server } = mount();
    await open();
    expect(isDisabled(sendButton())).toBe(true);
    await user.type(textbox(), "   ");
    expect(isDisabled(sendButton())).toBe(true);
    await user.clear(textbox());
    await user.type(textbox(), "go{Control>}{Enter}{/Control}");
    await waitFor(() => expect(server.callsTo("/messages")).toHaveLength(1));
  });

  it("fills a suggestion for editing without sending it or overwriting a draft", async () => {
    const user = userEvent.setup();
    const { server } = mount({}, (id) => <Conversation conversationId={id} suggestions={["Inspect files", "List changes"]} />);
    await open();
    await user.click(screen.getByRole("button", { name: "Inspect files" }));
    expect(document.activeElement).toBe(textbox());
    expect(screen.queryByRole("button", { name: "List changes" })).toBeNull();
    expect(server.callsTo("/messages")).toEqual([]);
    await user.keyboard(" first");
    await user.click(sendButton());
    await waitFor(() => expect(server.callsTo("/messages").map((c) => c.body)).toEqual([expect.objectContaining({ message: "Inspect files first" })]));
    expect(screen.queryByRole("button", { name: "Inspect files" })).toBeNull();
  });

  it("shows an error and keeps the text when sending fails", async () => {
    const user = userEvent.setup();
    mount({ sendError: { status: 409, code: "turn_in_progress", message: "x" } });
    await open();
    await user.type(textbox(), "my long message");
    await user.click(sendButton());
    expect((await screen.findByRole("alert")).textContent).toMatch(/already being processed/i);
    expect((textbox() as HTMLTextAreaElement).value).toBe("my long message");
    expect(isDisabled(textbox())).toBe(false);
  });

  it("cancels a running turn and shows Cancelling until the server confirms", async () => {
    const user = userEvent.setup();
    const { server } = mount({ history: [ev(1, "user.message", { text: "slow" }), ev(2, "turn.started")] });
    await screen.findByText("slow");
    await user.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(server.callsTo("/cancel")).toHaveLength(1));
    expect(server.callsTo("/cancel")[0]?.url).toBe("/api/conversations/c1/turns/t1/cancel");
    expect(screen.getByRole("status").textContent).toMatch("Cancelling…");
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();

    act(() => server.push(ev(3, "turn.cancelled")));
    await waitFor(() => expect(isDisabled(textbox())).toBe(false));
    expect(screen.getByText("Cancelled.")).toBeTruthy();
  });

  it("explains a quota failure and lets the user try again", async () => {
    mount({
      history: [ev(1, "user.message", { text: "x" }), ev(2, "turn.failed", { meta: { failure: "quota_exceeded", retry_after_seconds: "7200" } })],
    });
    expect((await screen.findByRole("alert")).textContent).toMatch(/quota.*2 hours/i);
    await open();
  });

  it.each([
    ["cli_failed", "The AI tool failed. Its output is not shown here. (Request ID: r1)"],
    ["interrupted", "The turn was interrupted. Send your message again. (Request ID: r1)"],
    [undefined, "The run failed. (Request ID: r1)"],
    ["awaiting_input", "The assistant stopped to ask a question that cannot be answered here. Try rephrasing your request."],
    ["session_expired", "This conversation can no longer be continued. You can still read and export it."],
  ])("shows the request ID with a turn that failed with %s only when it helps", async (code, want) => {
    mount({
      history: [ev(1, "user.message", { text: "x", meta: { request_id: "r1" } }), ev(2, "turn.failed", { meta: code ? { failure: code } : {} })],
    });
    await waitFor(() => expect(document.querySelector(".aicli-failure")?.textContent).toBe(want));
  });

  it("shows no request ID when a turn went well", async () => {
    mount({ history: [ev(1, "user.message", { text: "fine", meta: { request_id: "r1" } }), ev(2, "turn.completed")] });
    await screen.findByText("fine");
    expect(screen.queryByText(/r1/)).toBeNull();
  });

  it("turns read-only when the CLI session expired, but history stays visible", async () => {
    mount({ history: [ev(1, "user.message", { text: "old question" }), ev(2, "turn.failed", { meta: { failure: "session_expired" } })] });
    await screen.findByText("old question");
    await waitFor(() => expect(screen.getByText(/can no longer be continued/i, { selector: ".aicli-hint" })).toBeTruthy());
    expect(isDisabled(textbox())).toBe(true);
  });

  it("is read-only from the start for a conversation the server says is not resumable", async () => {
    mount({ info: { resumable: false }, history });
    await screen.findByText("hello there");
    await waitFor(() => expect(screen.getByText(/can no longer be continued/i, { selector: ".aicli-hint" })).toBeTruthy());
    expect(isDisabled(textbox())).toBe(true);
  });

  it("reconnects after the stream drops, resumes from the last event and shows each event once", async () => {
    const { server } = mount({ history: history.slice(0, 3) });
    await screen.findByText("Hi!");
    act(() => server.drop());
    await waitFor(() => expect(server.streams.length).toBeGreaterThanOrEqual(2), { timeout: 5000 });
    expect(server.streams[1]?.lastEventId).toBe("3");
    expect(screen.getAllByText("hello there")).toHaveLength(1);
  });

  it("downloads an export through the authenticated client, using an object URL", async () => {
    const user = userEvent.setup();
    const create = vi.fn(() => "blob:mock");
    const revoke = vi.fn();
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke });
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.download).toBe("conversation-c1.md");
      expect(this.href).toBe("blob:mock");
    });
    const { server } = mount({ history });
    await screen.findByText("hello there");
    await user.click(screen.getByRole("button", { name: "Export Markdown" }));

    await waitFor(() => expect(click).toHaveBeenCalledTimes(1));
    const exportCall = server.callsTo("/export")[0];
    expect(exportCall?.url).toBe("/api/conversations/c1/export?format=md");
    expect(exportCall?.headers.get("Authorization")).toBe("Bearer test"); // sent, unlike a plain link
    expect(create).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(revoke).toHaveBeenCalledWith("blob:mock"));
  });

  it("starts over and closes the old stream when the conversation changes", async () => {
    const server = fakeServer({ history });
    const client = createClient({ baseUrl: "/api", fetch: server.fetch });
    const { rerender } = render(
      <AicliProvider client={client}>
        <Conversation conversationId="c1" />
      </AicliProvider>,
    );
    await screen.findByText("hello there");
    const first = server.streams[0]?.signal;
    rerender(
      <AicliProvider client={client}>
        <Conversation conversationId="c2" />
      </AicliProvider>,
    );
    await waitFor(() => expect(server.streams).toHaveLength(2));
    expect(first?.aborted).toBe(true);
    expect(server.callsTo("/stream").map((c) => c.url)).toEqual(["/api/conversations/c1/stream", "/api/conversations/c2/stream"]);
  });

  it("tells the user when they have no access", async () => {
    const fetchFn = (async () =>
      new Response(JSON.stringify({ error: { code: "not_found", message: "not found" } }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      })) as unknown as typeof fetch;
    render(
      <AicliProvider client={createClient({ baseUrl: "/api", fetch: fetchFn })}>
        <Conversation conversationId="nope" />
      </AicliProvider>,
    );
    expect((await screen.findByRole("alert")).textContent).toMatch(/does not exist, or you do not have access/i);
    expect(isDisabled(textbox())).toBe(true);
  });

  it("has no accessibility violations", async () => {
    const { container } = mount({ history });
    await screen.findByText("hello there");
    await open();
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });

  it("displays denied tool calls and token usage on completed turns", async () => {
    const { container } = mount({
      history: [
        ev(1, "user.message", { text: "run rm" }),
        ev(2, "turn.started"),
        ev(3, "tool.use", { tool: { name: "Bash", summary: "rm -rf /" } }),
        ev(4, "tool.result", { tool: { name: "Bash", summary: "Permission denied", isError: true, denied: true } }),
        ev(5, "assistant.text", { text: "Blocked." }),
        ev(6, "turn.completed", { meta: { input_tokens: "100", output_tokens: "25", total_tokens: "125" } }),
      ],
    });
    await screen.findByText("Blocked.");
    const toolItem = container.querySelector('.aicli-tool[data-denied="true"]');
    expect(toolItem).toBeTruthy();
    expect(toolItem?.textContent).toMatch(/Bash.*\(denied\)/);
    expect(container.querySelector(".aicli-usage")?.textContent).toBe("Tokens: 100 in · 25 out · 125 total");
  });
});

describe("<ConversationList>", () => {
  it("can reopen history without asking for new routes when no account is available", async () => {
    const onSelect = vi.fn();
    const { server } = mount({}, () => <ConversationList canCreate={false} tasks={[{ key: "repo", label: "Repo" }]} onSelect={onSelect} />);
    await userEvent.setup().click(await screen.findByRole("button", { name: /My chat/ }));
    expect(onSelect).toHaveBeenCalledWith("c1");
    expect(screen.queryByRole("button", { name: "New conversation" })).toBeNull();
    expect(server.callsTo("/models")).toEqual([]);
  });

  it.each([
    { order: "without it", listed: false },
    { order: "with it", listed: true },
  ])("shows once a conversation created before the history arrives $order", async ({ listed }) => {
    const server = fakeServer();
    let release!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    const client = createClient({
      baseUrl: "/api",
      fetch: async (url, init) => {
        if (String(url).includes("/conversations?") && (init?.method ?? "GET") === "GET") {
          await gate;
          const page = (await (await server.fetch(url, init)).json()) as { items: { id: string }[] };
          const added = { ...page.items[0]!, id: "c-new", title: "" };
          return jsonResponse({ ...page, items: listed ? [added, ...page.items] : page.items });
        }
        return server.fetch(url, init);
      },
    });
    const onSelect = vi.fn();
    render(<AicliProvider client={client}><ConversationList profile="claude_code" onSelect={onSelect} /></AicliProvider>);
    await userEvent.setup().click(await screen.findByRole("button", { name: "New conversation" }));
    await waitFor(() => expect(onSelect).toHaveBeenCalledWith("c-new"));
    release();
    await screen.findByRole("button", { name: /My chat/ });
    expect(screen.getAllByRole("button", { name: /^Untitled/ })).toHaveLength(1);
  });

  it("skips profile discovery when creation is disabled even with a configured profile", async () => {
    const { server } = mount({}, () => <ConversationList profile="claude_code" canCreate={false} onSelect={vi.fn()} />);
    await screen.findByRole("button", { name: /My chat/ });
    expect(screen.queryByRole("button", { name: "New conversation" })).toBeNull();
    expect(server.callsTo("/profiles")).toEqual([]);
  });

  it.each([
    {
      mode: "profile",
      props: { profiles: ["claude_code", "antigravity"] },
      fields: [
        { name: "Model", initial: "", alternative: "opus" },
        { name: "Effort", initial: "", alternative: "high" },
        { name: "Profile", initial: "claude_code", alternative: "antigravity" },
      ],
    },
    {
      mode: "routed",
      props: { tasks: [{ key: "repo", label: "Repo" }, { key: "review", label: "Review" }] },
      fields: [{ name: "Task", initial: "repo", alternative: "review" }],
    },
  ])("prevents repeat creation and edits to $mode selectors until creation finishes", async ({ props, fields }) => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const server = fakeServer({ profiles: [{ profile: "claude_code", models: ["opus"], efforts: ["high"] }] });
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    const client = createClient({
      baseUrl: "/api",
      fetch: async (input, init) => {
        const response = await server.fetch(input, init);
        if (init?.method === "POST" && String(input).endsWith("/conversations")) await pending;
        return response;
      },
    });
    render(<AicliProvider client={client}><ConversationList {...props} onSelect={onSelect} /></AicliProvider>);
    await screen.findByRole("button", { name: /My chat/ });
    for (const { name } of fields) {
      expect(isDisabled(await screen.findByRole("combobox", { name }))).toBe(false);
    }
    await user.click(screen.getByRole("button", { name: "New conversation" }));
    const creating = await screen.findByRole("button", { name: "Creating…" });
    expect(isDisabled(creating)).toBe(true);
    await user.click(creating);
    for (const { name, initial, alternative } of fields) {
      const select = screen.getByRole("combobox", { name });
      expect(isDisabled(select)).toBe(true);
      await user.selectOptions(select, alternative);
      expect((select as HTMLSelectElement).value).toBe(initial);
    }
    expect(server.callsTo("/conversations").filter((c) => c.method === "POST")).toHaveLength(1);
    expect(onSelect).not.toHaveBeenCalled();
    release();
    await waitFor(() => expect(onSelect).toHaveBeenCalledWith("c-new"));
    expect(isDisabled(screen.getByRole("button", { name: "New conversation" }))).toBe(false);
    for (const { name } of fields) {
      expect(isDisabled(screen.getByRole("combobox", { name }))).toBe(false);
    }
  });

  it("lists conversations, pages, and creates a new one", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const { server } = mount({}, () => <ConversationList profile="antigravity" selectedId="c1" onSelect={onSelect} />);
    await screen.findByText("My chat");
    expect(screen.getByText("Second")).toBeTruthy();
    expect(screen.getByRole("button", { name: /My chat/ }).getAttribute("aria-current")).toBe("true");

    await user.click(screen.getByRole("button", { name: /Second/ }));
    expect(onSelect).toHaveBeenLastCalledWith("c2");

    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(server.callsTo("cursor=next")).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Load more" })).toBeNull());
    expect(screen.getByText("Third")).toBeTruthy();
    expect(screen.getByText("Fourth")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() => expect(onSelect).toHaveBeenLastCalledWith("c-new"));
    expect(server.callsTo("/conversations").find((c) => c.method === "POST")?.body).toEqual({ profile: "antigravity" });
    expect(within(screen.getByRole("navigation", { name: "Conversations" })).getByText("Untitled")).toBeTruthy();
  });

  it("has no accessibility violations", async () => {
    const { container } = mount({}, () => <ConversationList profile="antigravity" onSelect={() => {}} />);
    await screen.findByText("My chat");
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });

  it("offers the models and efforts the server allows for the chosen profile, and hides what a profile lacks", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const profiles = [
      { profile: "claude_code", models: ["sonnet", "opus"], efforts: ["low", "high"] },
      { profile: "antigravity", models: [], efforts: [] },
    ];
    const { server, container } = mount({ profiles }, () => (
      <ConversationList profiles={["claude_code", "antigravity"]} onSelect={onSelect} />
    ));
    const model = await screen.findByRole("combobox", { name: "Model" });
    await user.selectOptions(model, "opus");
    await user.selectOptions(screen.getByRole("combobox", { name: "Effort" }), "high");
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
    await user.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() => expect(onSelect).toHaveBeenLastCalledWith("c-new"));
    expect(server.callsTo("/conversations").find((c) => c.method === "POST")?.body).toEqual({
      profile: "claude_code",
      model: "opus",
      effort: "high",
    });
    await user.selectOptions(screen.getByRole("combobox", { name: "Profile" }), "antigravity");
    expect(screen.queryByRole("combobox", { name: "Model" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Effort" })).toBeNull();
  });

  it("lets the user pick a profile when multiple profiles are configured", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const { server, container } = mount({}, () => (
      <ConversationList profiles={["antigravity", "claude_code", "openai_codex"]} onSelect={onSelect} />
    ));
    await screen.findByText("My chat");
    const select = screen.getByRole("combobox", { name: "Profile" });
    await user.selectOptions(select, "claude_code");
    await user.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() => expect(onSelect).toHaveBeenLastCalledWith("c-new"));
    expect(server.callsTo("/conversations").find((c) => c.method === "POST")?.body).toEqual({ profile: "claude_code" });
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });
});
