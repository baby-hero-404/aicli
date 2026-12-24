"use client";

import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { ApiError, type Account, type AccountList, type AccountScope, type AccountsClient, type ModelCatalog, type Provider } from "../client";
import { AccountModels, formatProbeReason } from "./AccountModels";
import { describe } from "./describe";
import { cls } from "./MessageList";

export interface AccountManagerProps {
  /** A client for the host's account API (createAccountsClient). */
  client: AccountsClient;
  /**
   * Opens the host's login terminal with a ticket from the account API. Without it, browser
   * login is not offered; import and API key still are.
   */
  onStartLogin?: (login: { ticket: string; accountId: string; profile: string; provider: Provider }) => void;
  /** Change it to reload the list, for example after a terminal login ended. */
  refreshKey?: number;
  /** Omit actions the host does not offer, or the catalog when shown separately. */
  hide?: readonly ("login" | "check" | "catalog")[];
  className?: string;
}

type Tab = "mine" | "groups" | "global" | "others";
const TAB_LABELS: Record<Tab, string> = { mine: "My accounts", groups: "Groups", global: "Global pool", others: "Other users" };

const STATE_LABELS: Record<Account["state"], string> = {
  ok: "Ready",
  busy: "In use",
  cooldown: "Cooling down",
  auth_invalid: "Sign-in needed",
  uncertain: "Sign-in needed (a run was cut off)",
  disabled: "Disabled",
  corrupt: "Unreadable",
};

function tabOf(a: Account): Tab {
  if (a.mine) return "mine";
  if (a.scope === "group") return "groups";
  if (a.scope === "global") return "global";
  return "others";
}

function byPriority(a: Account, b: Account): number {
  return a.priority - b.priority || a.id.localeCompare(b.id);
}

/** "1 h 5 min", "3 min 20 s", "12 s". */
export function formatRemaining(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (h > 0) return `${h} h ${m} min`;
  if (m > 0) return `${m} min ${s % 60} s`;
  return `${s} s`;
}

/** The access choices a subject may give an account. */
function scopeChoices(list: AccountList, account?: Account): { value: string; label: string }[] {
  const canPublish = list.subject.isAdmin || list.policy.allowUserPublish;
  const out = [{ value: "private", label: "Private" }];
  if (!canPublish) return out;
  const groups = new Set(list.subject.groups);
  if (list.subject.isAdmin) for (const g of account?.groups ?? []) groups.add(g);
  for (const g of groups) out.push({ value: "group:" + g, label: "Group " + g });
  out.push({ value: "global", label: "Everyone" });
  return out;
}

function scopeValue(a: Account): string {
  if (a.scope === "group") return "group:" + (a.groups?.[0] ?? "");
  return a.scope ?? "global";
}

function parseScope(v: string): { scope: AccountScope; groups?: string[] } {
  if (v.startsWith("group:")) return { scope: "group", groups: [v.slice(6)] };
  return { scope: v as AccountScope };
}

/**
 * Lists the accounts the caller may see, by tab (their own, group, global, and for an
 * administrator other users' private ones) and by provider, with their state and the actions
 * the caller is allowed: reorder, check, re-login, clear cooldown, enable or disable, change
 * access, restrict models, delete, and add an account.
 */
export function AccountManager({ client, onStartLogin, refreshKey = 0, hide = [], className }: AccountManagerProps) {
  const showCatalog = !hide.includes("catalog");
  const showLogin = !hide.includes("login");
  const [list, setList] = useState<AccountList | null>(null);
  const [providers, setProviders] = useState<Provider[]>([]);
  const [catalogs, setCatalogs] = useState<Record<string, ModelCatalog>>({});
  const [discoveryEnabled, setDiscoveryEnabled] = useState(false);
  const [discoverySimulated, setDiscoverySimulated] = useState(false);
  const [refreshingModels, setRefreshingModels] = useState<string | null>(null);
  const [tab, setTab] = useState<Tab>("mine");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [form, setForm] = useState<{ account?: Account } | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null);
  const [now, setNow] = useState(() => Date.now());

  // Bumped after every change, to load the list again.
  const [version, setVersion] = useState(0);
  const reload = useCallback(() => setVersion((v) => v + 1), []);

  useEffect(() => {
    const ac = new AbortController();
    Promise.all([
      client.list(ac.signal),
      client.providers(ac.signal),
      showCatalog
        ? client.models(ac.signal).catch((err: unknown) => {
            if (err instanceof ApiError && err.status === 501) return null;
            throw err;
          })
        : null,
    ]).then(
      ([l, p, m]) => {
        setList(l);
        setProviders(p);
        if (m) {
          setDiscoveryEnabled(true);
          setDiscoverySimulated(Boolean(m.simulated));
          const map: Record<string, ModelCatalog> = {};
          for (const c of m.items) map[c.accountId] = c;
          setCatalogs(map);
        } else {
          setDiscoveryEnabled(false);
          setDiscoverySimulated(false);
          setCatalogs({});
        }
      },
      (err: unknown) => {
        if (!ac.signal.aborted) setError(describe(err));
      },
    );
    return () => ac.abort();
  }, [client, refreshKey, version, showCatalog]);

  const cooling = list?.items.some((a) => a.cooldownUntil || a.modelCooldowns || a.groupCooldowns) ?? false;
  useEffect(() => {
    if (!cooling) return;
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [cooling]);

  const tabs = useMemo<Tab[]>(() => {
    const t: Tab[] = ["mine", "groups", "global"];
    if (list?.subject.isAdmin) t.push("others");
    return t;
  }, [list]);

  // Hiding login unmounts the credential fields; discard the open form's target too.
  if (!showLogin && form !== null) setForm(null);

  async function act(id: string, what: string, fn: () => Promise<unknown>) {
    setBusy(id);
    setError(null);
    setNotice(null);
    try {
      const res = await fn();
      if (typeof res === "string") setNotice(`${what}: ${res}`);
      reload();
    } catch (err) {
      setError(describe(err));
    } finally {
      setBusy(null);
    }
  }

  async function refreshAccountModels(a: Account) {
    const name = a.label || a.id;
    setRefreshingModels(a.id);
    setError(null);
    setNotice(null);
    try {
      const updated = await client.refreshModels(a.id);
      setCatalogs((prev) => ({ ...prev, [a.id]: updated }));
      if (updated.available) {
        setNotice(`Models ${name}: ${updated.source}`);
      } else if (updated.weak) {
        setNotice(`Models ${name}: ${updated.simulated || discoverySimulated ? "simulated" : "unverified"} observation`);
      } else {
        setNotice(`Models ${name}: ${formatProbeReason(updated.lastError)}`);
      }
    } catch (err) {
      setError(describe(err));
    } finally {
      setRefreshingModels(null);
    }
  }

  async function move(group: Account[], index: number, delta: number) {
    const ids = group.map((a) => a.id);
    const [moved] = ids.splice(index, 1);
    ids.splice(index + delta, 0, moved!);
    await act(group[index]!.id, "Reorder", () => client.reorder(ids));
  }

  if (!list) {
    return (
      <section className={cls("aicli-accounts", className)} aria-label="Accounts">
        {error ? (
          <p role="alert" className="aicli-error">
            {error}
          </p>
        ) : (
          <p>Loading accounts…</p>
        )}
      </section>
    );
  }

  const providerLabel = (id?: string) => providers.find((p) => p.provider === id)?.label ?? id ?? "unknown";
  const shown = list.items.filter((a) => tabOf(a) === tab);
  const byProvider = new Map<string, Account[]>();
  for (const a of [...shown].sort(byPriority)) {
    const key = a.provider ?? "";
    byProvider.set(key, [...(byProvider.get(key) ?? []), a]);
  }

  return (
    <section className={cls("aicli-accounts", className)} aria-label="Accounts">
      <div className="aicli-accounts-head">
        <div role="tablist" aria-label="Account groups">
          {tabs.map((t) => (
            <button
              key={t}
              type="button"
              role="tab"
              id={`aicli-tab-${t}`}
              aria-selected={t === tab}
              aria-controls="aicli-accounts-panel"
              onKeyDown={(e) => {
                const i = tabs.indexOf(t);
                let target: number;
                if (e.key === "ArrowLeft") target = (i + tabs.length - 1) % tabs.length;
                else if (e.key === "ArrowRight") target = (i + 1) % tabs.length;
                else if (e.key === "Home") target = 0;
                else if (e.key === "End") target = tabs.length - 1;
                else return;
                e.preventDefault();
                setTab(tabs[target]!);
                e.currentTarget.parentElement?.querySelectorAll("button")[target]?.focus();
              }}
              tabIndex={tab === t ? 0 : -1}
              onClick={() => setTab(t)}
            >
              {TAB_LABELS[t]} ({list.items.filter((a) => tabOf(a) === t).length})
            </button>
          ))}
        </div>
        {showLogin && (
          <button type="button" onClick={() => setForm({})}>
            Add account
          </button>
        )}
      </div>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
      {showLogin && form && (
        <AccountForm
          key={form.account?.id ?? "new"} // what was typed for one account must not reach another
          client={client}
          list={list}
          providers={providers}
          {...(form.account ? { account: form.account } : {})}
          {...(onStartLogin ? { onStartLogin } : {})}
          onDone={(message) => {
            setForm(null);
            if (message) setNotice(message);
            reload();
          }}
          onCancel={() => setForm(null)}
        />
      )}
      <div role="tabpanel" id="aicli-accounts-panel" aria-labelledby={`aicli-tab-${tab}`}>
        {byProvider.size === 0 && <p className="aicli-empty">No accounts here.</p>}
        {[...byProvider.entries()].map(([provider, accounts]) => {
          const movable = accounts.filter((a) => a.canManage);
          const prov = providers.find((p) => p.provider === provider);
          return (
            <section key={provider} aria-label={providerLabel(provider)} className="aicli-accounts-provider">
              <h2>{providerLabel(provider)}</h2>
              <ol>
                {accounts.map((a) => {
                  const name = a.label || a.id;
                  const mi = movable.indexOf(a);
                  const disabled = busy !== null;
                  const until = a.cooldownUntil ? Date.parse(a.cooldownUntil) - now : 0;
                  return (
                    <li key={a.id} className={cls("aicli-account", "aicli-state-" + a.state)}>
                      <div className="aicli-account-main">
                        <strong>{name}</strong>
                        {a.label && <code>{a.id}</code>}
                        <span className="aicli-badge" data-state={a.state}>
                          {STATE_LABELS[a.state]}
                          {a.state === "cooldown" && until > 0 && ` · ${formatRemaining(until)}`}
                        </span>
                        {a.scope && (
                          <span className="aicli-badge">
                            {a.scope === "group" ? `Group ${(a.groups ?? []).join(", ")}` : a.scope === "global" ? "Everyone" : "Private"}
                          </span>
                        )}
                        {a.owner && !a.mine && <span className="aicli-badge">Owner {a.owner}</span>}
                        {a.models && a.models.length > 0 && <span className="aicli-badge">Models {a.models.join(", ")}</span>}
                        {Object.entries(a.modelCooldowns ?? {}).map(([m, t]) => (
                          <span key={m} className="aicli-badge" data-state="cooldown">
                            {m} cooling · {formatRemaining(Date.parse(t) - now)}
                          </span>
                        ))}
                        {Object.entries(a.groupCooldowns ?? {}).map(([g, t]) => (
                          <span key={g} className="aicli-badge" data-state="cooldown">
                            {g} models cooling · {formatRemaining(Date.parse(t) - now)}
                          </span>
                        ))}
                      </div>
                      {a.canManage && a.state !== "corrupt" && (
                        <div className="aicli-account-actions" role="group" aria-label={`Actions for ${name}`}>
                          <button type="button" aria-label={`Move ${name} up`} disabled={disabled || mi <= 0} onClick={() => void move(movable, mi, -1)}>
                            ↑
                          </button>
                          <button
                            type="button"
                            aria-label={`Move ${name} down`}
                            disabled={disabled || mi < 0 || mi >= movable.length - 1}
                            onClick={() => void move(movable, mi, 1)}
                          >
                            ↓
                          </button>
                          {!hide.includes("check") && (
                            <button type="button" disabled={disabled} onClick={() => void act(a.id, `Check ${name}`, () => client.check(a.id))}>
                              Check
                            </button>
                          )}
                          {showLogin && (
                            <button type="button" disabled={disabled} onClick={() => setForm({ account: a })}>
                              Re-login
                            </button>
                          )}
                          {(a.cooldownUntil || a.modelCooldowns || a.groupCooldowns) && (
                            <button type="button" disabled={disabled} onClick={() => void act(a.id, "Clear cooldown", () => client.clearCooldown(a.id))}>
                              Clear cooldown
                            </button>
                          )}
                          <button
                            type="button"
                            disabled={disabled}
                            onClick={() => void act(a.id, a.state === "disabled" ? "Enable" : "Disable", () => client.update(a.id, { disabled: a.state !== "disabled" }))}
                          >
                            {a.state === "disabled" ? "Enable" : "Disable"}
                          </button>
                          {scopeChoices(list, a).length > 1 && (
                            <select
                              aria-label={`Access of ${name}`}
                              value={scopeValue(a)}
                              disabled={disabled}
                              onChange={(e) => void act(a.id, "Access", () => client.update(a.id, parseScope(e.target.value)))}
                            >
                              {scopeChoices(list, a).map((c) => (
                                <option key={c.value} value={c.value}>
                                  {c.label}
                                </option>
                              ))}
                            </select>
                          )}
                          {prov && prov.models.length > 0 && (
                            <details>
                              <summary>Models</summary>
                              <fieldset>
                                <legend>Models {name} may serve (none: any)</legend>
                                {prov.models.map((m) => (
                                  <label key={m}>
                                    <input
                                      type="checkbox"
                                      checked={a.models?.includes(m) ?? false}
                                      disabled={disabled}
                                      onChange={(e) => {
                                        const next = new Set(a.models ?? []);
                                        if (e.target.checked) next.add(m);
                                        else next.delete(m);
                                        void act(a.id, "Models", () => client.update(a.id, { models: [...next] }));
                                      }}
                                    />
                                    {m}
                                  </label>
                                ))}
                              </fieldset>
                            </details>
                          )}
                          {confirmDelete === a.id ? (
                            <>
                              <button
                                type="button"
                                className="aicli-danger"
                                disabled={disabled}
                                onClick={() => {
                                  setConfirmDelete(null);
                                  void act(a.id, "Delete", () => client.remove(a.id));
                                }}
                              >
                                Confirm delete
                              </button>
                              <button type="button" onClick={() => setConfirmDelete(null)}>
                                Keep
                              </button>
                            </>
                          ) : (
                            <button type="button" disabled={disabled} onClick={() => setConfirmDelete(a.id)}>
                              Delete
                            </button>
                          )}
                        </div>
                      )}
                      {a.state === "corrupt" && a.canManage && (
                        <button type="button" disabled={busy !== null} onClick={() => void act(a.id, "Delete", () => client.remove(a.id, { force: true }))}>
                          Remove unreadable record
                        </button>
                      )}
                      {showCatalog && discoveryEnabled && a.state !== "corrupt" && (catalogs[a.id] !== undefined || a.canManage) && (
                        <AccountModels
                          accountName={name}
                          {...(catalogs[a.id] ? { catalog: catalogs[a.id] } : {})}
                          simulated={discoverySimulated || Boolean(catalogs[a.id]?.simulated)}
                          canManage={a.canManage}
                          refreshing={refreshingModels === a.id}
                          onRefresh={() => void refreshAccountModels(a)}
                        />
                      )}
                    </li>
                  );
                })}
              </ol>
            </section>
          );
        })}
      </div>
    </section>
  );
}

type Method = "pty" | "import" | "apiKey";
const METHOD_LABELS: Record<Method, string> = { pty: "Sign in in a terminal", import: "Paste login file", apiKey: "API key" };

interface AccountFormProps {
  client: AccountsClient;
  list: AccountList;
  providers: Provider[];
  /** Set for a re-login. */
  account?: Account;
  onStartLogin?: AccountManagerProps["onStartLogin"];
  onDone: (message?: string) => void;
  onCancel: () => void;
}

/** Adds an account, or re-logs one, with the methods its provider offers. */
function AccountForm({ client, list, providers, account, onStartLogin, onDone, onCancel }: AccountFormProps) {
  const [providerId, setProviderId] = useState(account?.provider ?? providers[0]?.provider ?? "");
  const provider = providers.find((p) => p.provider === providerId);
  const methods = (["pty", "import", "apiKey"] as Method[]).filter(
    (m) => provider?.methods[m] && (m !== "pty" || onStartLogin),
  );
  const [method, setMethod] = useState<Method | "">("");
  const activeMethod: Method | undefined = methods.includes(method as Method) ? (method as Method) : methods[0];
  const [label, setLabel] = useState("");
  const [id, setId] = useState("");
  const [scope, setScope] = useState("private");
  const [models, setModels] = useState<string[]>([]);
  const [apiKey, setApiKey] = useState("");
  const [files, setFiles] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const title = account ? `Re-login ${account.label || account.id}` : "Add account";
  const profile = account?.profile ?? provider?.profiles[0] ?? "";

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!provider || !activeMethod) return;
    setSending(true);
    setError(null);
    try {
      const fields = {
        ...(label ? { label } : {}),
        ...(id ? { id } : {}),
        ...parseScope(scope),
        ...(models.length ? { models } : {}),
      };
      if (activeMethod === "pty") {
        const t = await client.loginTicket(account ? { profile, accountId: account.id } : { profile, ...fields });
        onStartLogin?.({ ...t, profile, provider });
        onDone();
        return;
      }
      const login =
        activeMethod === "apiKey"
          ? { apiKey }
          : { files: Object.fromEntries(Object.entries(files).filter(([, v]) => v.trim() !== "")) };
      if (account) {
        await client.replaceCredentials(account.id, login);
        onDone(`Signed in again: ${account.label || account.id}`);
      } else {
        const created = await client.create({ profile, ...fields, ...login });
        onDone(`Added ${created.label || created.id}`);
      }
    } catch (err) {
      setError(describe(err));
    } finally {
      setSending(false);
    }
  }

  return (
    <form className="aicli-account-form" aria-label={title} onSubmit={(e) => void submit(e)}>
      <h2>{title}</h2>
      {!account && (
        <label>
          Provider
          <select value={providerId} onChange={(e) => setProviderId(e.target.value)}>
            {providers.map((p) => (
              <option key={p.provider} value={p.provider}>
                {p.label}
              </option>
            ))}
          </select>
        </label>
      )}
      {methods.length === 0 ? (
        <p>This provider offers no sign-in method here.</p>
      ) : (
        <fieldset>
          <legend>Sign-in method</legend>
          {methods.map((m) => (
            <label key={m}>
              <input type="radio" name="aicli-method" value={m} checked={m === activeMethod} onChange={() => setMethod(m)} />
              {METHOD_LABELS[m]}
            </label>
          ))}
        </fieldset>
      )}
      {!account && (
        <>
          <label>
            Name
            <input value={label} maxLength={64} onChange={(e) => setLabel(e.target.value)} />
          </label>
          <label>
            ID (optional)
            <input value={id} maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9._\-]*" onChange={(e) => setId(e.target.value)} />
          </label>
          {scopeChoices(list).length > 1 && (
            <label>
              Who may use it
              <select value={scope} onChange={(e) => setScope(e.target.value)}>
                {scopeChoices(list).map((c) => (
                  <option key={c.value} value={c.value}>
                    {c.label}
                  </option>
                ))}
              </select>
            </label>
          )}
          {provider && provider.models.length > 0 && (
            <fieldset>
              <legend>Models it may serve (none: any)</legend>
              {provider.models.map((m) => (
                <label key={m}>
                  <input
                    type="checkbox"
                    checked={models.includes(m)}
                    onChange={(e) => setModels((prev) => (e.target.checked ? [...prev, m] : prev.filter((x) => x !== m)))}
                  />
                  {m}
                </label>
              ))}
            </fieldset>
          )}
        </>
      )}
      {activeMethod === "apiKey" && (
        <label>
          API key
          <input type="password" autoComplete="off" required value={apiKey} onChange={(e) => setApiKey(e.target.value)} />
        </label>
      )}
      {activeMethod === "import" &&
        provider?.credentialFiles.map((f) => (
          <label key={f}>
            Content of ~/{f}
            <textarea
              spellCheck={false}
              autoComplete="off"
              value={files[f] ?? ""}
              onChange={(e) => setFiles((prev) => ({ ...prev, [f]: e.target.value }))}
            />
          </label>
        ))}
      {activeMethod === "pty" && <p>A terminal opens in a sandbox. Sign in there, then type exit to save the login.</p>}
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      <div className="aicli-account-form-actions">
        <button type="submit" disabled={sending || !activeMethod}>
          {activeMethod === "pty" ? "Open terminal" : "Save"}
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
