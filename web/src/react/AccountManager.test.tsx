import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import axe from "axe-core";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createAccountsClient, type Account, type AccountList, type Provider } from "../client";
import { jsonResponse } from "../client/testutil";
import { AccountManager, formatRemaining } from "./index";

afterEach(cleanup);

const providers: Provider[] = [
  {
    provider: "cli:claude", label: "claude", profiles: ["claude_code"], credentialFiles: [".claude/.credentials.json"],
    methods: { pty: true, import: true, apiKey: true }, models: ["sonnet", "opus"], efforts: ["low", "high"],
    signInHosts: ["claude.ai"],
  },
  {
    provider: "cli:antigravity", label: "antigravity", profiles: ["antigravity"], credentialFiles: [".gemini/token"],
    methods: { pty: true, import: true, apiKey: false }, models: [], efforts: [],
    signInHosts: ["accounts.google.com"],
  },
];

const mk = (a: Partial<Account> & { id: string }): Account => ({
  priority: 10, state: "ok", canManage: true, canUse: true, mine: true, provider: "cli:claude", scope: "private", ...a,
});

/** An account API in memory; `calls` records method, path and body. */
function fakeApi(list: Partial<AccountList> = {}) {
  const state: AccountList = {
    items: [
      mk({ id: "a1", label: "Work", priority: 10 }),
      mk({ id: "a2", priority: 20, state: "cooldown", cooldownUntil: new Date(Date.now() + 90_000).toISOString() }),
      mk({ id: "team", scope: "group", groups: ["team"], mine: false, canManage: false, provider: "cli:antigravity" }),
      mk({ id: "pool", scope: "global", mine: false, canManage: false }),
    ],
    subject: { userId: "alice", groups: ["team"], isAdmin: false },
    policy: { allowUserPublish: false },
    ...list,
  };
  const calls: { method: string; path: string; body?: unknown }[] = [];
  const fetchFn = (async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const path = String(input).replace("/api/pool", "");
    const method = init.method ?? "GET";
    const body = typeof init.body === "string" ? (JSON.parse(init.body) as unknown) : undefined;
    calls.push({ method, path, ...(body !== undefined ? { body } : {}) });
    if (path === "/providers") return jsonResponse({ items: providers });
    if (path === "/models") {
      return jsonResponse({
        items: [
          { accountId: "a1", available: false, lastError: "unverified", version: "2.1.0", models: [] },
          { accountId: "a2", available: false, lastError: "unverified", models: [] },
          { accountId: "pool", available: false, lastError: "unverified", models: [] },
        ],
      });
    }
    if (path.endsWith("/discovery")) {
      return jsonResponse({ accountId: "a1", available: false, lastError: "unverified", version: "2.1.0", models: [] });
    }
    if (path === "/accounts" && method === "GET") return jsonResponse(state);
    if (path === "/accounts" && method === "POST") {
      const a = mk({ id: "new", label: (body as { label?: string }).label ?? "" });
      state.items.push(a);
      return jsonResponse(a, 201);
    }
    if (path === "/accounts/reorder") {
      const ids = (body as { ids: string[] }).ids;
      ids.forEach((id, i) => {
        const a = state.items.find((x) => x.id === id);
        if (a) a.priority = (i + 1) * 10;
      });
      return jsonResponse({ items: [] });
    }
    if (path === "/login/ticket") return jsonResponse({ ticket: "tk-1", accountId: "claude-1" });
    if (path.endsWith("/check")) return jsonResponse({ status: "auth_invalid" });
    if (method === "DELETE") {
      state.items = state.items.filter((a) => !path.endsWith("/" + a.id));
      return new Response(null, { status: 204 });
    }
    return jsonResponse(state.items[0]);
  }) as typeof fetch;
  return { client: createAccountsClient({ baseUrl: "/api/pool", fetch: fetchFn }), calls, state };
}

describe("<AccountManager>", () => {
  it("can manage existing accounts without offering credentials, checks or loading a separate model catalog", async () => {
    const { client, calls } = fakeApi();
    render(<AccountManager client={client} hide={["login", "check", "catalog"]} />);
    await screen.findByText("Work");
    expect(screen.queryByRole("button", { name: /^(Add account|Re-login|Check)$/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Refresh models/ })).toBeNull();
    expect(calls.some((c) => c.path === "/models")).toBe(false);
    expect(screen.getByRole("button", { name: "Move Work down" })).toBeTruthy();
  });

  it.each(["login", "check", "catalog"] as const)("hides only %s and fetches models only for a visible catalog", async (hidden) => {
    const { client, calls } = fakeApi();
    render(<AccountManager client={client} hide={[hidden]} />);
    const work = within(await screen.findByRole("group", { name: "Actions for Work" }));
    expect(Boolean(screen.queryByRole("button", { name: "Add account" }))).toBe(hidden !== "login");
    expect(Boolean(work.queryByRole("button", { name: "Re-login" }))).toBe(hidden !== "login");
    expect(Boolean(work.queryByRole("button", { name: "Check" }))).toBe(hidden !== "check");
    expect(Boolean(screen.queryByRole("button", { name: "Refresh models for Work" }))).toBe(hidden !== "catalog");
    expect(calls.some((c) => c.path === "/models")).toBe(hidden !== "catalog");
    expect(work.getByRole("button", { name: "Delete" })).toBeTruthy();
  });

  it("moves focus and selection together, wrapping arrows across the available tabs", async () => {
    const user = userEvent.setup();
    const { client } = fakeApi();
    render(<AccountManager client={client} />);
    (await screen.findByRole("tab", { name: /My accounts/ })).focus();
    for (const [key, name, account] of [
      ["ArrowRight", /Groups/, "team"],
      ["ArrowLeft", /My accounts/, "Work"],
      ["ArrowLeft", /Global pool/, "pool"],
      ["ArrowRight", /My accounts/, "Work"],
      ["End", /Global pool/, "pool"],
      ["Home", /My accounts/, "Work"],
    ] as const) {
      await user.keyboard(`{${key}}`);
      const selected = screen.getByRole("tab", { name, selected: true });
      expect(document.activeElement).toBe(selected);
      expect(screen.getAllByRole("tab").filter((tab) => tab.tabIndex === 0)).toEqual([selected]);
      expect(within(screen.getByRole("tabpanel", { name })).getByText(account)).toBeTruthy();
    }
  });

  it.each(["Add account", "Re-login"])("discards an open %s form when login is hidden and re-enabled", async (action) => {
    const user = userEvent.setup();
    const { client } = fakeApi({ items: [mk({ id: "a1", label: "Work" })] });
    const { rerender } = render(<AccountManager client={client} />);
    const openKeyField = async () => {
      await user.click(await screen.findByRole("button", { name: action }));
      const form = within(screen.getByRole("form"));
      await user.click(form.getByRole("radio", { name: "API key" }));
      return form.getByLabelText<HTMLInputElement>("API key", { selector: "input[type=password]" });
    };
    await user.type(await openKeyField(), "draft-key");
    rerender(<AccountManager client={client} hide={["login"]} />);
    expect(screen.queryByRole("form")).toBeNull();
    rerender(<AccountManager client={client} />);
    expect(screen.queryByRole("form")).toBeNull();
    expect((await openKeyField()).value).toBe("");
  });

  it("starts an empty form when Re-login moves to another account", async () => {
    const user = userEvent.setup();
    const { client } = fakeApi({ items: [mk({ id: "a1", label: "Work" }), mk({ id: "a2", label: "Home" })] });
    render(<AccountManager client={client} />);
    const openKeyField = async (name: string) => {
      await user.click(within(await screen.findByRole("group", { name: `Actions for ${name}` })).getByRole("button", { name: "Re-login" }));
      const form = within(screen.getByRole("form"));
      await user.click(form.getByRole("radio", { name: "API key" }));
      return form.getByLabelText<HTMLInputElement>("API key", { selector: "input[type=password]" });
    };
    await user.type(await openKeyField("Work"), "key-of-work");
    expect((await openKeyField("Home")).value).toBe("");
  });

  it("sorts the user's accounts into tabs and shows state, countdown and only allowed actions", async () => {
    const user = userEvent.setup();
    const { client } = fakeApi();
    const { container } = render(<AccountManager client={client} />);
    await screen.findByText("Work");
    expect(screen.getByRole("tab", { name: "My accounts (2)" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.queryByRole("tab", { name: /Other users/ })).toBeNull();
    expect(screen.getByText(/Cooling down · 1 min 3\d s/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Clear cooldown" })).toBeTruthy();
    // Publishing is not allowed: no access selector.
    expect(screen.queryByRole("combobox", { name: /Access of/ })).toBeNull();
    let results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);

    await user.click(screen.getByRole("tab", { name: "Global pool (1)" }));
    expect(screen.getByText("pool")).toBeTruthy();
    expect(screen.queryByRole("group", { name: /Actions for/ })).toBeNull();
    results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });

  it("shows a limit that models share and can clear it", async () => {
    const user = userEvent.setup();
    const until = new Date(Date.now() + 90_000).toISOString();
    const { client, calls } = fakeApi({ items: [mk({ id: "a1", label: "Work", groupCooldowns: { "third-party": until } })] });
    render(<AccountManager client={client} />);
    expect(await screen.findByText(/third-party models cooling · 1 min \d+ s/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Clear cooldown" }));
    await waitFor(() => expect(calls.some((c) => c.path === "/accounts/a1/clear-cooldown")).toBe(true));
  });

  it("reorders with the arrows, checks, and deletes after a confirmation", async () => {
    const user = userEvent.setup();
    const { client, calls } = fakeApi();
    render(<AccountManager client={client} />);
    await screen.findByText("Work");
    expect((screen.getByRole("button", { name: "Move Work up" }) as HTMLButtonElement).disabled).toBe(true);
    await user.click(screen.getByRole("button", { name: "Move Work down" }));
    await waitFor(() => expect(calls.find((c) => c.path === "/accounts/reorder")?.body).toEqual({ ids: ["a2", "a1"] }));

    const work = within(await screen.findByRole("group", { name: "Actions for Work" }));
    await user.click(work.getByRole("button", { name: "Check" }));
    await screen.findByText("Check Work: auth_invalid");

    await user.click(screen.getByRole("button", { name: "Refresh models for Work" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path === "/accounts/a1/discovery")).toBe(true));

    await user.click(work.getByRole("button", { name: "Delete" }));
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
    await user.click(work.getByRole("button", { name: "Confirm delete" }));
    await waitFor(() => expect(screen.queryByText("Work")).toBeNull());
  });

  it("adds an account with an API key, and hands a terminal login to the host", async () => {
    const user = userEvent.setup();
    const { client, calls } = fakeApi();
    const onStartLogin = vi.fn();
    const { rerender } = render(<AccountManager client={client} />);
    await screen.findByText("Work");
    await user.click(screen.getByRole("button", { name: "Add account" }));
    let form = within(screen.getByRole("form", { name: "Add account" }));
    expect(form.queryByRole("radio", { name: "Sign in in a terminal" })).toBeNull(); // no host terminal
    await user.click(form.getByRole("radio", { name: "API key" }));
    await user.type(form.getByLabelText("Name"), "CI key");
    await user.type(form.getByLabelText("API key", { selector: "input[type=password]" }), "sk-123");
    await user.click(form.getByRole("checkbox", { name: "opus" }));
    await user.click(form.getByRole("button", { name: "Save" }));
    await screen.findByText("Added CI key");
    expect(calls.find((c) => c.method === "POST" && c.path === "/accounts")?.body).toEqual({
      profile: "claude_code", label: "CI key", scope: "private", models: ["opus"], apiKey: "sk-123",
    });

    rerender(<AccountManager client={client} onStartLogin={onStartLogin} />);
    await user.click(screen.getByRole("button", { name: "Add account" }));
    form = within(screen.getByRole("form", { name: "Add account" }));
    await user.selectOptions(form.getByLabelText("Provider"), "cli:antigravity");
    expect(form.queryByRole("radio", { name: "API key" })).toBeNull();
    await user.click(form.getByRole("button", { name: "Open terminal" }));
    await waitFor(() => expect(onStartLogin).toHaveBeenCalledWith({ ticket: "tk-1", accountId: "claude-1", profile: "antigravity", provider: providers[1] }));
  });

  it("offers access choices when publishing is allowed, and an admin tab for other users", async () => {
    const user = userEvent.setup();
    const { client, calls } = fakeApi({
      subject: { userId: "root", groups: ["team"], isAdmin: true },
      policy: { allowUserPublish: false },
    });
    render(<AccountManager client={client} />);
    await screen.findByText("Work");
    expect(screen.getByRole("tab", { name: /Other users/ })).toBeTruthy();
    await user.selectOptions(screen.getByRole("combobox", { name: "Access of Work" }), "global");
    await waitFor(() => expect(calls.find((c) => c.method === "PATCH")?.body).toEqual({ scope: "global" }));
  });
});

describe("formatRemaining", () => {
  it.each([
    [0, "0 s"],
    [12_000, "12 s"],
    [200_000, "3 min 20 s"],
    [3_900_000, "1 h 5 min"],
  ])("%i ms → %s", (ms, want) => expect(formatRemaining(ms)).toBe(want));
});
