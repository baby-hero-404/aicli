import { useEffect, useRef, useState } from "react";

interface LoginModalProps {
  onClose: () => void;
  onSaved: () => void;
  /**
   * A ticket the account API already issued (AccountManager's onStartLogin): the session then
   * runs for that profile and stores the login in the account store.
   */
  preset: { ticket: string; profile: string; accountId: string };
}

type SessionState = "idle" | "connecting" | "open" | "done" | "error";

const QUICK_COMMANDS: Record<string, string> = {
  openai_codex: "codex login --device-auth",
  claude_code: "claude auth login",
  antigravity: "agy login --no-browser",
};

// Strip common ANSI CSI/OSC escape sequences so PTY output reads cleanly in a plain <pre>.
function cleanAnsi(chunk: string): string {
  return chunk
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, "")
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, "")
    .replace(/\r\n/g, "\n")
    .replace(/\r/g, "\n");
}

export function LoginModal({ onClose, onSaved, preset }: LoginModalProps) {
  const { profile, ticket } = preset;
  const dialog = useRef<HTMLDialogElement>(null);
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
    const modal = dialog.current!;
    modal.showModal();
    return () => {
      modal.close();
      wsRef.current?.close();
      wsRef.current = null;
    };
  }, []);

  function startSession() {
    setStatus("connecting");
    try {
      // The account API issues a single-use ticket for this profile and account.
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      const ws = new WebSocket(`${proto}//${window.location.host}/api/pool/login/ws?ticket=${encodeURIComponent(ticket)}`);
      wsRef.current = ws;

      ws.onopen = () => {
        setStatus("open");
        ws.send("\x00RESIZE:100:28");
      };
      ws.onmessage = (evt) => {
        try {
          const frame = JSON.parse(String(evt.data)) as { type: string; data?: string; message?: string; requestId?: string };
          if (frame.type === "stdout" && frame.data) {
            setOutput((prev) => (prev + cleanAnsi(frame.data ?? "")).slice(-32000));
          } else if (frame.type === "error") {
            setError((frame.message || "Login session failed.") + (frame.requestId ? ` (Request ID: ${frame.requestId})` : ""));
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

  const quickCmd = QUICK_COMMANDS[profile];

  return (
    <dialog ref={dialog} className="login-modal" aria-labelledby="login-title" onCancel={onClose}>
      <div className="login-header">
        <div>
          <h2 id="login-title">Sign in · {preset.accountId}</h2>
          <p>Start the shell, run the login command, then use Save &amp; Exit after authorization.</p>
        </div>
        <button type="button" className="login-close" onClick={onClose} aria-label="Close">
          ×
        </button>
      </div>

      <div className="login-controls">
        <code>{profile}</code>
        <button
          type="button"
          className="login-start-btn"
          disabled={status !== "idle"}
          onClick={startSession}
        >
          {status === "open" ? "Session running…" : status === "connecting" ? "Starting…" : "Start login shell"}
        </button>
        {status === "open" && (
          <>
            {quickCmd && (
              <button type="button" className="login-chip-btn" onClick={() => sendRaw(quickCmd + "\r")}>
                Run: {quickCmd}
              </button>
            )}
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
          {error} Close this window and start a new login to try again.
        </p>
      )}

      <pre
        ref={outputRef}
        aria-label="Login terminal"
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
        {output || "Start the login shell to open the terminal."}
      </pre>

      <form className="login-input-row" onSubmit={submitCommand}>
        <input
          type="text"
          aria-label="Command or authorization code"
          autoComplete="off"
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
        <p className="login-done" role="status">Login saved. Close this window to review your accounts.</p>
      )}
    </dialog>
  );
}
