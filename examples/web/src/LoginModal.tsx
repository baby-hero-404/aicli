import { useEffect, useRef, useState } from "react";

interface LoginModalProps {
  user: string;
  profiles: readonly string[];
  onClose: () => void;
  onSaved: () => void;
  /**
   * A ticket the account API already issued (AccountManager's onStartLogin): the session then
   * runs for that profile and stores the login in the account store.
   */
  preset?: { ticket: string; profile: string; accountId: string };
}

type SessionState = "idle" | "connecting" | "open" | "done" | "error";

const QUICK_COMMANDS: Record<string, string> = {
  openai_codex: "codex login --device-auth",
  claude_code: "claude",
  antigravity: "agy",
};

// Strip common ANSI CSI/OSC escape sequences so PTY output reads cleanly in a plain <pre>.
function cleanAnsi(chunk: string): string {
  return chunk
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, "")
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, "")
    .replace(/\r\n/g, "\n")
    .replace(/\r/g, "\n");
}

export function LoginModal({ user, profiles, onClose, onSaved, preset }: LoginModalProps) {
  const [profile, setProfile] = useState(preset?.profile ?? profiles[0] ?? "openai_codex");
  const [status, setStatus] = useState<SessionState>("idle");
  const [output, setOutput] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [command, setCommand] = useState("");
  const wsRef = useRef<WebSocket | null>(null);
  const outputRef = useRef<HTMLPreElement | null>(null);

  useEffect(() => {
    const el = outputRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [output]);

  useEffect(() => {
    return () => {
      wsRef.current?.close();
      wsRef.current = null;
    };
  }, []);

  async function startSession() {
    wsRef.current?.close();
    setError(null);
    setOutput("");
    setStatus("connecting");
    try {
      let ticket = preset?.ticket ?? "";
      if (!preset) {
        const resp = await fetch("/api/login/ticket", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-Demo-User": user,
          },
          body: JSON.stringify({ profile }),
        });
        if (!resp.ok) {
          const msg = (await resp.text()).trim() || `HTTP ${resp.status}`;
          throw new Error(msg);
        }
        ({ ticket } = (await resp.json()) as { ticket: string });
      }
      // A preset ticket is single use: a second Connect needs a new one from the account list.
      const wsPath = preset ? "/api/pool/login/ws" : "/api/login/ws";
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      const ws = new WebSocket(`${proto}//${window.location.host}${wsPath}?ticket=${encodeURIComponent(ticket)}`);
      wsRef.current = ws;

      ws.onopen = () => {
        setStatus("open");
        ws.send("\x00RESIZE:100:28");
      };
      ws.onmessage = (evt) => {
        try {
          const frame = JSON.parse(String(evt.data)) as { type: string; data?: string; message?: string };
          if (frame.type === "stdout" && frame.data) {
            setOutput((prev) => (prev + cleanAnsi(frame.data ?? "")).slice(-32000));
          } else if (frame.type === "error") {
            setError(frame.message || "Login session failed.");
            setStatus("error");
          } else if (frame.type === "exit") {
            setStatus("done");
            onSaved();
          }
        } catch {
          // Ignore malformed frame.
        }
      };
      ws.onerror = () => {
        setError("WebSocket connection failed. Ensure go-server is running with -origin " + window.location.origin);
        setStatus("error");
      };
      ws.onclose = () => {
        wsRef.current = null;
        // "done" is set only by the exit frame (which also saves). A close before it is a failure.
        setStatus((prev) => {
          if (prev !== "open" && prev !== "connecting") return prev;
          setError("The connection closed before the login finished. Nothing was saved.");
          return "error";
        });
      };
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to start login session.");
      setStatus("error");
    }
  }

  function sendRaw(data: string) {
    if (wsRef.current?.readyState === WebSocket.OPEN) {
      wsRef.current.send(data);
    }
  }

  function submitCommand(e: React.FormEvent) {
    e.preventDefault();
    if (status !== "open") return;
    sendRaw(command + "\r");
    setCommand("");
  }

  const quickCmd = QUICK_COMMANDS[profile] ?? "codex login --device-auth";

  return (
    <div className="login-backdrop" role="dialog" aria-modal="true" aria-label="CLI Login">
      <div className="login-modal">
        <div className="login-header">
          <div>
            <h2>{preset ? `Sign in · account ${preset.accountId}` : "CLI Login (Docker PTY)"}</h2>
            <p>Sign in inside an isolated container; credentials are saved on the server.</p>
          </div>
          <button type="button" className="login-close" onClick={onClose} aria-label="Close">
            ×
          </button>
        </div>

        <div className="login-controls">
          <label className="login-profile-label">
            <span>Profile</span>
            <select
              value={profile}
              disabled={preset !== undefined || status === "connecting" || status === "open"}
              onChange={(e) => setProfile(e.target.value)}
            >
              {profiles.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className="login-start-btn"
            disabled={status === "connecting" || status === "open" || (preset !== undefined && status !== "idle")}
            onClick={() => void startSession()}
          >
            {status === "open" ? "Session running…" : status === "connecting" ? "Starting…" : "Start Login Shell"}
          </button>
          {status === "open" && (
            <>
              <button type="button" className="login-chip-btn" onClick={() => sendRaw(quickCmd + "\r")}>
                Run: {quickCmd}
              </button>
              <button type="button" className="login-chip-btn" onClick={() => sendRaw("\x03")}>
                Ctrl+C
              </button>
              <button type="button" className="login-chip-btn" onClick={() => sendRaw("exit\r")}>
                Save &amp; Exit
              </button>
            </>
          )}
        </div>

        {error && (
          <p role="alert" className="aicli-error">
            {error}
          </p>
        )}

        <pre
          ref={outputRef}
          className="login-terminal"
          tabIndex={0}
          onKeyDown={(e) => {
            if (status !== "open") return;
            if (e.ctrlKey && e.key.toLowerCase() === "c") {
              e.preventDefault();
              sendRaw("\x03");
            } else if (e.key === "Enter") {
              e.preventDefault();
              sendRaw("\r");
            } else if (e.key === "Backspace") {
              e.preventDefault();
              sendRaw("\x7f");
            } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
              e.preventDefault();
              sendRaw(e.key);
            }
          }}
        >
          {output || "Click \"Start Login Shell\" to open an interactive container terminal."}
        </pre>

        <form className="login-input-row" onSubmit={submitCommand}>
          <input
            type="text"
            value={command}
            disabled={status !== "open"}
            placeholder={status === "open" ? "Type command or auth code and press Enter…" : "Start a session first"}
            onChange={(e) => setCommand(e.target.value)}
          />
          <button type="submit" disabled={status !== "open"}>
            Send
          </button>
        </form>

        {status === "done" && (
          <p className="login-done">Session finished. Any saved credential files are now active for chat.</p>
        )}
      </div>
    </div>
  );
}
