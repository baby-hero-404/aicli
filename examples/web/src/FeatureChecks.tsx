import { useState } from "react";
import { Icon } from "./Icon";

interface Check {
  name: string;
  expected: string;
  actual: string;
}

const scenarios = [
  ["/tools", "Inspect a tool call and its result"],
  ["/slow", "Cancel within 15 seconds"],
  ["/denied", "See a denied tool call on Claude"],
  ["/expire", "Expire a session after the first turn"],
  ["/broken", "Handle an interrupted stream"],
  ["/auth", "Simulate a login error"],
  ["/quota", "Simulate quota exhaustion"],
];

export function FeatureChecks({ headers }: { headers: Record<string, string> }) {
  const [checks, setChecks] = useState<Check[]>([]);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");
  const passed = checks.filter((c) => c.expected === c.actual).length;

  async function runChecks() {
    setRunning(true);
    setError("");
    setChecks([]);
    try {
      const resp = await fetch("/api/demo/checks", { method: "POST", headers });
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
      <div className="check-controls">
        <button type="button" className="primary" disabled={running} onClick={() => void runChecks()}>
          <Icon name="checks" />{running ? "Running…" : "Run feature checks"}
        </button>
        <strong role="status">{checks.length > 0 && `${passed} of ${checks.length} passed`}</strong>
      </div>
      {error && <p className="aicli-error" role="alert">{error}</p>}
      {checks.length > 0 && (
        <table className="aicli-table" aria-label="Runner and account checks">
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
      <h2>Try in <a href="#chat">Chat</a></h2>
      <dl className="scenarios">
        {scenarios.map(([command, action]) => <div key={command}><dt><code>{command}</code></dt><dd>{action}</dd></div>)}
      </dl>
    </section>
  );
}
