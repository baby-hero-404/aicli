import type { Account, AccountsClient, Provider } from "@aicli/ui/client";
import { AccountManager, type AccountManagerProps } from "@aicli/ui/react";
import { useEffect, useId, useRef, useState } from "react";
import { Avatar, identities } from "./Avatar";
import { Icon } from "./Icon";
import { LoginModal } from "./LoginModal";

type StartLogin = NonNullable<AccountManagerProps["onStartLogin"]>;

export function IdentityPicker({ name, onUser }: { name: string; onUser: (name: string) => void }) {
  const custom = !identities.some((i) => i.name === name);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  return (
    <section aria-labelledby="identities">
      <div className="section-head">
        <h2 id="identities">Demo identity</h2>
        <button type="button" className="custom-toggle" aria-expanded={editing} onClick={() => { setDraft(custom ? name : ""); setEditing(!editing); }}>
          <Icon name="add" size={16} />{editing ? "Cancel" : "Custom user"}
        </button>
      </div>
      {editing && (
        <form className="custom-form" onSubmit={(e) => {
          e.preventDefault();
          if (!draft.trim()) return;
          onUser(draft.trim());
          setEditing(false);
        }}>
          <label>User<input autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} required /></label>
          <button type="submit" disabled={!draft.trim()}>Use name</button>
        </form>
      )}
      <div role="radiogroup" aria-labelledby="identities" className="identities">
        {(custom ? [...identities, { name, role: "Custom user" }] : identities).map((user) => (
          <label key={user.name} className="identity">
            <input type="radio" name="identity" value={user.name} checked={name === user.name} onChange={() => { setEditing(false); onUser(user.name); }} />
            <Avatar name={user.name} />
            <span className="identity-info"><strong>{user.name}</strong><span>{user.role}</span></span>
            <span className="radio-mark"><Icon name="check" size={14} /></span>
          </label>
        ))}
      </div>
    </section>
  );
}

function ProviderIcon({ provider }: { provider: string }) {
  const arc = useId();
  if (provider === "cli:claude") {
    return (
      <svg aria-hidden="true" width="28" height="28" viewBox="0 0 32 32" fill="#df7653">
        {Array.from({ length: 12 }, (_, i) => <path key={i} transform={`rotate(${i * 30} 16 16)`} d="M14 16 13 2l4-1 1 15Z" />)}
      </svg>
    );
  }
  if (provider === "cli:codex") {
    return (
      <svg aria-hidden="true" width="28" height="28" viewBox="0 0 32 32" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinejoin="round">
        {Array.from({ length: 6 }, (_, i) => <path key={i} transform={`rotate(${i * 60} 16 16)`} d="M11 19V9.5l8-4.6A7.5 7.5 0 0 1 30 13" />)}
      </svg>
    );
  }
  if (provider === "cli:antigravity") {
    return (
      <svg aria-hidden="true" width="28" height="28" viewBox="0 0 32 32">
        <defs><linearGradient id={arc}><stop stopColor="#246afb" /><stop offset=".28" stopColor="#16b3f5" /><stop offset=".48" stopColor="#8745fa" /><stop offset=".76" stopColor="#ff4372" /><stop offset="1" stopColor="#ffac32" /></linearGradient></defs>
        <path fill={`url(#${arc})`} d="M1 25C10 23 8 4 16 4s6 19 15 21v3c-10 0-12-13-15-13S11 28 1 28Z" />
      </svg>
    );
  }
  return <Icon name="run" size={26} />;
}

const providerNames: Record<string, string> = {
  "cli:claude": "Claude Code",
  "cli:codex": "Codex",
  "cli:antigravity": "Antigravity",
};

function Providers({ client, demo, onStart }: { client: AccountsClient; demo: boolean; onStart: StartLogin }) {
  const [data, setData] = useState<{ providers: Provider[]; accounts: Account[] }>();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const pendingLogin = useRef<AbortController | null>(null);
  useEffect(() => {
    const ac = new AbortController();
    Promise.all([client.providers(ac.signal), client.list(ac.signal)]).then(
      ([providers, list]) => { if (!ac.signal.aborted) setData({ providers, accounts: list.items }); },
      () => { if (!ac.signal.aborted) setError("Could not load CLI accounts."); },
    );
    return () => {
      ac.abort();
      pendingLogin.current?.abort();
    };
  }, [client, retry]);

  async function start(profile: string) {
    const ac = new AbortController();
    pendingLogin.current = ac;
    setBusy(profile);
    setError("");
    try {
      const ticket = await client.loginTicket({ profile, scope: "private" }, ac.signal);
      if (!ac.signal.aborted) onStart({ ...ticket, profile });
    } catch (err) {
      if (!ac.signal.aborted) setError(err instanceof Error ? err.message : "Could not start login. Try again.");
    } finally {
      pendingLogin.current = null;
      if (!ac.signal.aborted) setBusy("");
    }
  }

  return (
    <section className="providers" aria-labelledby="providers-title">
      <div className="section-head">
        <h2 id="providers-title">CLI providers</h2>
        {data && <span className="account-count">{data.accounts.length} {data.accounts.length === 1 ? "account" : "accounts"}</span>}
      </div>
      {error && <p role="alert" className="aicli-error">{error} {!data && <button type="button" onClick={() => { setError(""); setRetry(retry + 1); }}>Retry</button>}</p>}
      {!data && !error && <p role="status">Loading accounts…</p>}
      {data && data.providers.length === 0 && <p className="aicli-empty">No CLI providers are configured.</p>}
      {data && data.providers.length > 0 && (
        <ul className="provider-list">
          {data.providers.map((provider) => {
            const accounts = data.accounts.filter((a) => a.provider === provider.provider);
            const ready = accounts.some((a) => a.canUse && a.state === "ok");
            // A busy account is signed in and working, for example on the summary of the last turn.
            const inUse = !ready && accounts.some((a) => a.canUse && a.state === "busy");
            const profile = provider.profiles[0];
            const label = providerNames[provider.provider] ?? provider.label;
            return (
              <li key={provider.provider}>
                <div className="provider-name"><ProviderIcon provider={provider.provider} /><strong>{label}</strong></div>
                <span className="provider-count">{accounts.length} {accounts.length === 1 ? "account" : "accounts"}</span>
                <span className="aicli-badge" data-state={ready || inUse ? "ok" : "none"}>{ready ? "Ready" : inUse ? "In use" : accounts.length ? "Not ready" : "No login"}</span>
                {!demo && provider.methods.pty && profile && (
                  <button type="button" disabled={!!busy} aria-label={`Sign in to ${label}`} onClick={() => void start(profile)}>
                    {busy === profile ? "Opening…" : "Sign in"}
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {!demo && <p className="aicli-hint"><strong>Sign in</strong> gives you a link to open. The login is saved when you have finished there. For login files or API keys, use <a href="#accounts">Accounts</a>.</p>}
    </section>
  );
}

/** Tickets and the terminal are scoped to the current identity and step. */
export function Accounts({ client, demo, login }: { client: AccountsClient; demo: boolean; login: boolean }) {
  const [ticket, setTicket] = useState<Parameters<StartLogin>[0]>();
  const [revision, setRevision] = useState(0);
  return (
    <>
      {login ? (
        <Providers key={revision} demo={demo} client={client} onStart={setTicket} />
      ) : (
        <AccountManager client={client} refreshKey={revision} hide={demo ? ["login", "check", "catalog"] : ["catalog"]} onStartLogin={demo ? undefined : setTicket} />
      )}
      {ticket && <LoginModal key={ticket.ticket} preset={ticket} onClose={() => setTicket(undefined)} onSaved={() => setRevision((n) => n + 1)} />}
    </>
  );
}
