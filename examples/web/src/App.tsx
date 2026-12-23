import { createAccountsClient, createClient } from "@aicli/ui/client";
import { AicliProvider, ModelCatalogView } from "@aicli/ui/react";
import { useEffect, useMemo, useState } from "react";
import { Accounts, IdentityPicker } from "./Accounts";
import { FeatureChecks } from "./FeatureChecks";
import { Guide, useGuide } from "./Guide";
import { Playground, RoutingSettings } from "./Playground";

// Local example identity, not authentication. Real hosts supply their own credentials.
// The header must be a byte string even when the name uses Unicode.
const DEMO_USER_HEADER = "X-Demo-User";

interface Status {
  files: string[] | null;
  demo: boolean;
}

export function App() {
  const [name, setName] = useState("alice");
  const headers = useMemo(() => ({ [DEMO_USER_HEADER]: encodeURIComponent(name) }), [name]);
  const client = useMemo(() => createClient({ baseUrl: "/api/aicli", getHeaders: () => headers }), [headers]);
  const accounts = useMemo(() => createAccountsClient({ baseUrl: "/api/pool", getHeaders: () => headers }), [headers]);
  const [selected, setSelected] = useState<{ name: string; id: string }>();
  const [server, setServer] = useState<(Status & { accessFor?: string })>();
  const [statusError, setStatusError] = useState("");
  const [retry, setRetry] = useState(0);
  const guide = useGuide(server?.demo ?? false);
  const step = guide.step.id;
  const playground = step === "ask" || step === "run" || step === "chat";

  useEffect(() => {
    // Recheck usable logins on entry: an import, deletion or re-login may have changed them.
    const controller = new AbortController();
    const { signal } = controller;
    void fetch("/api/login/status", { headers, signal })
      .then(async (resp) => {
        if (signal.aborted) return;
        if (!resp.ok) {
          setStatusError(`Could not check login status (HTTP ${resp.status}). Switch users or retry.`);
          return;
        }
        const data: Status = await resp.json();
        if (!signal.aborted) {
          setStatusError("");
          setServer({ ...data, accessFor: playground ? name : undefined });
        }
      })
      .catch((error: unknown) => {
        if (!signal.aborted) setStatusError(error instanceof SyntaxError
          ? "The example server returned an unreadable login status."
          : "Cannot reach the example server. Check that it is running.");
      });
    return () => controller.abort();
  }, [headers, name, playground, retry]);

  function switchUser(next: string) {
    if (name === next) return;
    setName(next);
    setSelected(undefined);
    setStatusError("");
  }

  const shell = { ...guide, demo: server?.demo, name, onUser: switchUser };
  if (!server || statusError) {
    return (
      <Guide {...shell}>
        {step === "login" && <IdentityPicker name={name} onUser={switchUser} />}
        <div className="connection-status">
          {statusError ? (
            <>
              <p role="alert" className="aicli-error">{statusError}</p>
              <button type="button" onClick={() => { setStatusError(""); setServer(undefined); setRetry((n) => n + 1); }}>Retry</button>
            </>
          ) : <p role="status">Connecting…</p>}
        </div>
      </Guide>
    );
  }

  const { demo } = server;
  return (
    <Guide {...shell}>
      {step === "login" && <IdentityPicker name={name} onUser={switchUser} />}
      <AicliProvider key={name} client={client}>
        {(step === "login" || step === "accounts") && <Accounts client={accounts} demo={demo} login={step === "login"} />}
        {step === "models" && <ModelCatalogView client={accounts} />}
        {playground && (
          server.accessFor === name ? (
            <Playground
              step={step}
              demo={demo}
              hasAccounts={!!server.files?.length}
              selected={selected?.name === name ? selected.id : undefined}
              onSelect={(id) => setSelected({ name, id })}
            />
          ) : <p role="status">Checking accounts…</p>
        )}
        {step === "settings" && <RoutingSettings demo={demo} />}
        {step === "checks" && demo && <FeatureChecks headers={headers} />}
      </AicliProvider>
    </Guide>
  );
}
