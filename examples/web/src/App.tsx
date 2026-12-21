import { createAccountsClient, createClient } from "@aicli/ui/client";
import { AccountManager, AicliProvider, Conversation, ConversationList } from "@aicli/ui/react";
import { useEffect, useMemo, useState } from "react";
import { LoginModal } from "./LoginModal";

// What the demo server (examples/go-server) accepts as identity. A real host would send its own
// credentials here instead, for example `Authorization: Bearer …`.
const DEMO_USER_HEADER = "X-Demo-User";
interface Status {
  files: string[] | null;
  profiles: string[];
  demo: boolean;
  store: boolean;
  admin?: boolean;
}

// The example server's demo identities: alice and bob share the group "team"; admin manages all.
const DEMO_USERS = ["alice", "bob", "admin"];

interface Check {
  name: string;
  expected: string;
  actual: string;
}

function FeatureChecks({ user }: { user: string }) {
  const [checks, setChecks] = useState<Check[]>([]);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");
  const passed = checks.filter((c) => c.expected === c.actual).length;

  async function runChecks() {
    setRunning(true);
    setError("");
    setChecks([]);
    try {
      const resp = await fetch("/api/demo/checks", { method: "POST", headers: { [DEMO_USER_HEADER]: user } });
      if (!resp.ok) throw new Error(await resp.text());
      setChecks(await resp.json());
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not run checks.");
    } finally {
      setRunning(false);
    }
  }

  return (
    <section className="feature-checks">
      <div className="check-content">
        <h2>Try aicli locally</h2>
        <p>Pick a profile and start a conversation. Send a second message to resume the session.
          CLI replies are simulated. No credentials are needed.</p>
        <div className="scenarios">
          <span><code>/tools</code> Show a tool call</span>
          <span><code>/slow</code> Cancel within 15 seconds</span>
          <span><code>/denied</code> Refuse a tool in Claude</span>
          <span><code>/expire</code> Change session on a later turn</span>
          <span><code>/broken</code> Break the stream</span>
          <span><code>/auth</code> <code>/quota</code> Simulate errors</span>
        </div>
        <div className="check-controls">
          <button className="app-login-btn" type="button" disabled={running} onClick={() => void runChecks()}>
            {running ? "Running…" : "Run feature checks"}
          </button>
          <strong role="status">{checks.length > 0 && `${passed} of ${checks.length} passed`}</strong>
        </div>
        {error && <p role="alert">{error}</p>}
        {checks.length > 0 && (
          <table aria-label="Runner and account checks">
            <thead><tr><th>Check</th><th>Expected</th><th>Actual</th></tr></thead>
            <tbody>{checks.map((c) => (
              <tr key={c.name}>
                <th scope="row">{c.name}</th><td>{c.expected}</td>
                <td className={c.expected === c.actual ? "pass" : "fail"}>
                  {c.expected === c.actual ? "✓" : "✗"} {c.actual}
                </td>
              </tr>
            ))}</tbody>
          </table>
        )}
      </div>
    </section>
  );
}

export function App() {
  const [name, setName] = useState("demo");
  // HTTP header values must be byte strings, including when a name uses Unicode.
  const user = encodeURIComponent(name.trim());
  const [selected, setSelected] = useState<string | undefined>();
  const [loginOpen, setLoginOpen] = useState(false);
  const [status, setStatus] = useState<Status>();
  const [revision, setRevision] = useState(0);
  const [offline, setOffline] = useState(false);
  const [view, setView] = useState<"chat" | "accounts">("chat");
  const [ptyLogin, setPtyLogin] = useState<{ ticket: string; accountId: string; profile: string } | null>(null);

  useEffect(() => {
    if (!user) return;
    const controller = new AbortController();
    const { signal } = controller;
    void fetch("/api/login/status", { headers: { [DEMO_USER_HEADER]: user }, signal })
      .then(async (resp) => {
        if (!resp.ok) throw new Error(resp.statusText);
        const data: Status = await resp.json();
        if (!signal.aborted) setStatus(data);
      })
      .catch(() => { if (!signal.aborted) setOffline(true); });
    return () => controller.abort();
  }, [user, revision]);

  // A new client per user; the components reopen their requests when it changes.
  const client = useMemo(
    () =>
      createClient({
        baseUrl: "/api/aicli",
        getHeaders: () => ({ [DEMO_USER_HEADER]: user }),
      }),
    [user],
  );
  const accounts = useMemo(
    () => createAccountsClient({ baseUrl: "/api/pool", getHeaders: () => ({ [DEMO_USER_HEADER]: user }) }),
    [user],
  );

  function switchUser(next: string) {
    setName(next);
    if (next.trim() === name.trim()) return;
    setStatus(undefined);
    setOffline(false);
    setSelected(undefined);
    setPtyLogin(null);
  }

  return (
    <div className="app">
      <header className="app-header">
        <div className="app-brand">
          <h1>aicli</h1>
          <span className="app-badge">{status ? (status.demo ? "Simulated" : "Docker") : "v0.4"}</span>
        </div>
        <div className="app-header-actions">
          {status?.demo && selected && (
            <button type="button" className="app-login-btn" onClick={() => setSelected(undefined)}>Feature checks</button>
          )}
          {status && !status.demo && !status.store && (
            <button type="button" className="app-login-btn" onClick={() => setLoginOpen(true)}>
              CLI Login {status.files?.length ? `(${status.files.length})` : ""}
            </button>
          )}
          {status?.store && (
            <div className="app-view-switch" role="group" aria-label="View">
              <button type="button" aria-pressed={view === "chat"} onClick={() => setView("chat")}>Chat</button>
              <button type="button" aria-pressed={view === "accounts"} onClick={() => setView("accounts")}>Accounts</button>
            </div>
          )}
          <div className="app-roles" role="group" aria-label="Demo identity">
            {DEMO_USERS.map((u) => (
              <button key={u} type="button" aria-pressed={name === u} onClick={() => switchUser(u)}>{u}</button>
            ))}
          </div>
          <label className="app-user">
            <span>User</span>
            <input value={name} placeholder="demo" onChange={(e) => switchUser(e.target.value)} />
          </label>
        </div>
      </header>
      {user === "" ? (
        <div className="app-unauthenticated">
          <div className="app-empty-card">
            <h2>Enter a demo user name</h2>
            <p>Conversations are isolated per X-Demo-User header.</p>
          </div>
        </div>
      ) : !status ? (
        <div className="app-unauthenticated" role="status">
          {offline ? "Cannot reach the example server. Check the server and reload." : "Connecting…"}
        </div>
      ) : status.store && view === "accounts" ? (
        <main className="app-accounts">
          <AccountManager
            key={user}
            client={accounts}
            refreshKey={revision}
            {...(status.demo ? {} : { onStartLogin: setPtyLogin })}
          />
        </main>
      ) : (
        <AicliProvider key={user} client={client}>
          <main className="app-main">
            <ConversationList
              profiles={status.profiles}
              {...(selected ? { selectedId: selected } : {})}
              onSelect={setSelected}
            />
            {selected ? (
              <Conversation conversationId={selected} />
            ) : status.demo ? (
              <FeatureChecks user={user} />
            ) : (
              <div className="app-empty-pane">
                <div className="app-empty-card">
                  <h2>Start a conversation</h2>
                  <p>Pick a profile and click New conversation. {status.store && "Manage accounts in the Accounts view."}</p>
                </div>
              </div>
            )}
          </main>
        </AicliProvider>
      )}
      {loginOpen && status && !status.demo && !status.store && (
        <LoginModal
          user={user}
          profiles={status.profiles}
          onClose={() => setLoginOpen(false)}
          onSaved={() => setRevision((n) => n + 1)}
        />
      )}
      {ptyLogin && status && (
        <LoginModal
          user={user}
          profiles={[ptyLogin.profile]}
          preset={ptyLogin}
          onClose={() => setPtyLogin(null)}
          onSaved={() => setRevision((n) => n + 1)}
        />
      )}
    </div>
  );
}
