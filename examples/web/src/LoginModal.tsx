import { plainTerminalText, readLoginOutput } from "@aicli/ui/client";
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

type SessionState = "connecting" | "open" | "done" | "error";

const CLIS: Record<string, { name: string; command: string }> = {
  openai_codex: { name: "Codex", command: "codex login --device-auth" },
  claude_code: { name: "Claude Code", command: "claude auth login" },
  antigravity: { name: "Antigravity", command: "agy login --no-browser" },
};

const FAILED = "[login failed]";
const MAX_OUTPUT = 64_000;

// Leaving the shell saves the login, so it happens only when the command succeeded. The marker is written
// in two parts: the terminal echoes this line, and the echo must not look like a failure.
const run = (command: string) => `${command} && exit || printf '\\n[login %s]\\n' failed\r`;

/** Counts down the life of a one-time code. Give it the code as key, so that a new one starts over. */
function TimeLeft({ minutes }: { minutes: number }) {
  const [end] = useState(() => Date.now() + minutes * 60_000);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  const left = Math.max(0, Math.ceil((end - now) / 1000));
  return (
    <span className="login-time" role="timer" data-low={left < 120 || undefined}>
      {left > 0 ? `Expires in ${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}` : "Expired"}
    </span>
  );
}

export function LoginModal({ onClose, onSaved, preset }: LoginModalProps) {
  const { profile, ticket } = preset;
  const cli = CLIS[profile];
  const dialog = useRef<HTMLDialogElement>(null);
  const [status, setStatus] = useState<SessionState>("connecting");
  const [output, setOutput] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [codeSent, setCodeSent] = useState(false);
  const [copied, setCopied] = useState(false);
  const [command, setCommand] = useState("");
  const wsRef = useRef<WebSocket | null>(null);
  const outputRef = useRef<HTMLPreElement | null>(null);
  const saved = useRef(onSaved);

  useEffect(() => {
    saved.current = onSaved;
  }, [onSaved]);

  useEffect(() => {
    const el = outputRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [output]);

  useEffect(() => {
    const modal = dialog.current!;
    modal.showModal();
    return () => modal.close();
  }, []);

  useEffect(() => {
    let ws: WebSocket | undefined;
    let over = false;
    const fail = (message: string) => {
      if (over) return;
      over = true;
      setError(message);
      setStatus("error");
    };
    // A ticket works once. StrictMode runs effects twice, so the connection waits until this one stays.
    const timer = setTimeout(() => {
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      ws = new WebSocket(`${proto}//${window.location.host}/api/pool/login/ws?ticket=${encodeURIComponent(ticket)}`);
      wsRef.current = ws;
      ws.onopen = () => {
        setStatus("open");
        ws?.send("\x00RESIZE:100:28");
        if (cli) ws?.send(run(cli.command));
      };
      ws.onmessage = (evt) => {
        let frame: { type: string; data?: string; message?: string; requestId?: string };
        try {
          frame = JSON.parse(String(evt.data)) as typeof frame;
        } catch {
          return; // not a frame of this protocol
        }
        if (frame.type === "stdout" && frame.data) {
          const data = frame.data;
          setOutput((prev) => (prev + data).slice(-MAX_OUTPUT));
        } else if (frame.type === "error") {
          fail((frame.message || "Login session failed.") + (frame.requestId ? ` (Request ID: ${frame.requestId})` : ""));
        } else if (frame.type === "exit" && !over) {
          over = true;
          setStatus("done");
          saved.current();
        }
      };
      ws.onerror = () => fail("The connection to the login terminal failed.");
      // Only the exit frame means that the login was saved.
      ws.onclose = () => fail("The connection closed before the login finished. Nothing was saved.");
    });
    return () => {
      over = true;
      clearTimeout(timer);
      ws?.close();
      wsRef.current = null;
    };
  }, [ticket, cli]);

  function sendRaw(data: string) {
    if (wsRef.current?.readyState === WebSocket.OPEN) wsRef.current.send(data);
  }

  const text = plainTerminalText(output);
  const prompt = readLoginOutput(output);
  const failed = status === "open" && text.includes(FAILED);

  function retry() {
    setOutput("");
    setCode("");
    setCodeSent(false);
    setCopied(false);
    if (cli) sendRaw(run(cli.command));
  }

  return (
    <dialog ref={dialog} className="login-modal" aria-labelledby="login-title" onCancel={onClose}>
      <div className="login-header">
        <div>
          <h2 id="login-title">Sign in{cli ? ` to ${cli.name}` : ""}</h2>
          <p>Account {preset.accountId}</p>
        </div>
        <button type="button" className="login-close" onClick={onClose} aria-label="Close">
          ×
        </button>
      </div>

      {error && (
        <p role="alert" className="aicli-error">
          {error} Close this window and start a new login to try again.
        </p>
      )}
      {failed && (
        <p role="alert" className="aicli-error">
          {prompt.expired ? "The one-time code expired before it was used. Nothing was saved." : "The sign-in did not finish."}{" "}
          <button type="button" onClick={retry}>{prompt.expired ? "Get a new code" : "Try again"}</button>
        </p>
      )}
      {status === "done" && (
        <p className="login-done" role="status">
          Login saved. <button type="button" onClick={onClose}>Close</button>
        </p>
      )}
      {(status === "connecting" || (status === "open" && !failed && cli && !prompt.url)) && <p role="status">Preparing the sign-in link…</p>}

      {status === "open" && !failed && prompt.url && (
        <ol className="login-steps">
          {prompt.code && (
            <li>
              <p>Copy this one-time code:</p>
              <div className="login-controls">
                <code className="login-code">{prompt.code}</code>
                <button type="button" onClick={() => void navigator.clipboard.writeText(prompt.code ?? "").then(() => setCopied(true), () => setCopied(false))}>
                  {copied ? "Copied" : "Copy"}
                </button>
                {prompt.codeMinutes && <TimeLeft key={prompt.code} minutes={prompt.codeMinutes} />}
              </div>
            </li>
          )}
          <li>
            <a className="login-link" href={prompt.url} target="_blank" rel="noopener noreferrer">
              Open the sign-in page
            </a>
            {prompt.code && <p>Sign in there and enter the code. If the page refuses it, allow device code sign-in in the security settings of your ChatGPT account.</p>}
          </li>
          {prompt.wantsCode ? (
            <li>
              <label htmlFor="login-code">Paste the code that the page gives you:</label>
              <form
                className="login-input-row"
                onSubmit={(e) => {
                  e.preventDefault();
                  sendRaw(code.trim() + "\r");
                  setCode("");
                  setCodeSent(true);
                }}
              >
                <input id="login-code" type="text" autoComplete="off" spellCheck={false} value={code} onChange={(e) => setCode(e.target.value)} />
                <button type="submit" disabled={!code.trim()}>
                  Submit
                </button>
              </form>
              {codeSent && <p role="status">Checking the code…</p>}
            </li>
          ) : (
            <li>Come back here. The login is saved by itself.</li>
          )}
        </ol>
      )}

      <details className="login-shell" open={!cli || undefined}>
        <summary>Terminal</summary>
        <pre ref={outputRef} aria-label="Login terminal" className="login-terminal" tabIndex={0}>
          {text}
        </pre>
        <form
          className="login-input-row"
          onSubmit={(e) => {
            e.preventDefault();
            sendRaw(command + "\r");
            setCommand("");
          }}
        >
          <input
            type="text"
            aria-label="Terminal input"
            autoComplete="off"
            value={command}
            disabled={status !== "open"}
            onChange={(e) => setCommand(e.target.value)}
          />
          <button type="submit" disabled={status !== "open"}>
            Send
          </button>
          <button type="button" disabled={status !== "open"} onClick={() => sendRaw("\x03")}>
            Ctrl+C
          </button>
          <button type="button" disabled={status !== "open"} onClick={() => sendRaw("exit\r")}>
            Save &amp; exit
          </button>
        </form>
      </details>
    </dialog>
  );
}
