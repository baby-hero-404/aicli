import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import axe from "axe-core";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createAccountsClient, type Account, type ModelCatalog, type ModelCatalogList } from "../client";
import { jsonResponse } from "../client/testutil";
import { AccountModels, ModelCatalogView, formatProbeReason } from "./AccountModels";

afterEach(cleanup);

describe("<AccountModels>", () => {
  it("shows the reason when unavailable and calls onRefresh", async () => {
    const user = userEvent.setup();
    const onRefresh = vi.fn();
    const catalog: ModelCatalog = {
      accountId: "a1",
      provider: "cli:codex",
      version: "0.177.3",
      available: false,
      lastError: "unverified",
      models: [],
    };
    const { container } = render(
      <AccountModels accountName="Work Codex" catalog={catalog} canManage onRefresh={onRefresh} />,
    );
    expect(screen.getByText(/Unavailable · unverified/)).toBeTruthy();
    expect(screen.getByText(formatProbeReason("unverified"))).toBeTruthy();
    expect(screen.getByText("0.177.3")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Refresh models for Work Codex" }));
    expect(onRefresh).toHaveBeenCalledTimes(1);

    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });

  it("renders model names strictly as plain text, never HTML", () => {
    const xssName = '<img src=x onerror="window.__xss=1"><b>evil</b>';
    const catalog: ModelCatalog = {
      accountId: "a1",
      available: true,
      source: "live",
      models: [
        { id: "m-<script>", name: xssName, tier: "high", routable: true, rawEfforts: ["low", "high"] },
        { id: "m-pending", pending: true, restricted: true, routable: false },
        { id: "m-dear", onlyNamed: true, routable: false },
      ],
    };
    const { container } = render(<AccountModels accountName="Test" catalog={catalog} canManage={false} />);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("b")).toBeNull();
    expect(container.querySelector("script")).toBeNull();
    expect(screen.getByText(xssName)).toBeTruthy();
    expect(screen.getByText("m-<script>")).toBeTruthy();
    expect(screen.getByText("pending")).toBeTruthy();
    expect(screen.getByText("restricted")).toBeTruthy();
    expect(screen.getByText("only when chosen")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Refresh models/ })).toBeNull();
  });

  it("labels simulated observations clearly and keeps them distinct from live catalogs", () => {
    const catalog: ModelCatalog = {
      accountId: "alice-claude",
      available: false,
      simulated: true,
      version: "0.0.0-demo",
      models: [],
      weak: {
        at: new Date().toISOString(),
        source: "unknown",
        models: [{ id: "demo-claude-sonnet", name: "Demo Sonnet (simulated)", rawEfforts: ["low", "high"] }],
      },
    };
    render(<AccountModels accountName="Alice" catalog={catalog} simulated canManage onRefresh={vi.fn()} />);
    expect(screen.getByText("Simulated")).toBeTruthy();
    expect(screen.getByText(/Simulated discovery data/)).toBeTruthy();
    expect(screen.getByText(/not live, not used for routing/)).toBeTruthy();
    expect(screen.getByText("Demo Sonnet (simulated)")).toBeTruthy();
  });
});

describe("<ModelCatalogView>", () => {
  it("lists only accounts with catalogs, refreshes one, and passes accessibility checks", async () => {
    const user = userEvent.setup();
    const accounts: Account[] = [
      { id: "a1", label: "Alice Claude", provider: "cli:claude", scope: "private", priority: 10, state: "ok", canManage: true, canUse: true, mine: true },
      { id: "pool", label: "Shared Pool", provider: "cli:codex", scope: "global", priority: 20, state: "ok", canManage: false, canUse: true, mine: false },
      { id: "other", label: "Other Private", provider: "cli:claude", scope: "private", priority: 30, state: "ok", canManage: true, canUse: false, mine: false },
    ];
    const modelsRes: ModelCatalogList = {
      simulated: true,
      items: [
        { accountId: "a1", available: false, simulated: true, lastError: "unverified", models: [] },
        {
          accountId: "pool",
          available: false,
          simulated: true,
          models: [],
          weak: { at: new Date().toISOString(), source: "unknown", models: [{ id: "demo-codex", name: "Demo Codex" }] },
        },
      ],
    };
    const fetchFn = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
      const path = String(input).replace("/api/pool", "");
      if (path === "/accounts") return jsonResponse({ items: accounts, subject: { userId: "admin", groups: [], isAdmin: true }, policy: { allowUserPublish: false } });
      if (path === "/models") return jsonResponse(modelsRes);
      if (path === "/accounts/a1/discovery" && init.method === "POST") {
        return jsonResponse({
          accountId: "a1",
          available: false,
          simulated: true,
          models: [],
          weak: { at: new Date().toISOString(), source: "unknown", models: [{ id: "demo-claude", name: "Demo Claude" }] },
        });
      }
      return new Response(null, { status: 404 });
    }) as typeof fetch;

    const client = createAccountsClient({ baseUrl: "/api/pool", fetch: fetchFn });
    const { container } = render(<ModelCatalogView client={client} />);
    await screen.findByText("Alice Claude");
    expect(screen.getByText("Shared Pool")).toBeTruthy();
    expect(screen.queryByText("Other Private")).toBeNull();
    expect(screen.getByText("Demo Codex")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Refresh models for Shared Pool" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Refresh models for Alice Claude" }));
    await screen.findByText("Demo Claude");
    await waitFor(() => expect(screen.getByText(/Refreshed simulated model list for Alice Claude/)).toBeTruthy());

    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
  });

  it("handles 501 when discovery is not configured", async () => {
    const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input).replace("/api/pool", "");
      if (path === "/accounts") return jsonResponse({ items: [], subject: { userId: "alice", groups: [], isAdmin: false }, policy: { allowUserPublish: false } });
      return jsonResponse({ error: { code: "not_configured", message: "off" } }, 501);
    }) as typeof fetch;
    const client = createAccountsClient({ baseUrl: "/api/pool", fetch: fetchFn });
    render(<ModelCatalogView client={client} />);
    await screen.findByText("Model discovery is not configured on this server.");
  });
});

