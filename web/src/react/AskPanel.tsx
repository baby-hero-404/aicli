"use client";

import { useRef, useState, type FormEvent } from "react";
import { ApiError, type AskResult, type RouteChoice } from "../client";
import { useClient } from "./AicliProvider";
import { describeRequest } from "./describe";
import { cls } from "./MessageList";
import { describeRoute } from "./model";
import { missingMessage, RoutePicker, useChoices } from "./RoutePicker";

/** Something the host lets users work on. */
export interface TaskOption {
  /** What the server knows it by. */
  key: string;
  label: string;
}

export interface AskPanelProps {
  /** Tasks that a job may run on. Without any, the panel only answers prompts. */
  tasks?: readonly TaskOption[];
  className?: string;
}

const pre = { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } as const;

/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
export function AskPanel({ tasks = [], className }: AskPanelProps) {
  const client = useClient();
  const [prompt, setPrompt] = useState("");
  const [task, setTask] = useState("");
  const choices = useChoices(task ? "jobs" : "ask");
  const [choice, setChoice] = useState<RouteChoice>({});
  const [result, setResult] = useState<AskResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [working, setWorking] = useState(false);
  const running = useRef<AbortController | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (working || prompt.trim() === "") return;
    const { selection, missing } = choices.resolve(choice);
    if (missing.length > 0) {
      setError(missingMessage(choices, missing));
      return;
    }
    const ac = new AbortController();
    running.current = ac;
    setWorking(true);
    setError(null);
    setResult(null);
    try {
      setResult(await (task ? client.run({ task, prompt, selection }, ac.signal) : client.ask({ prompt, selection }, ac.signal)));
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
      setError(ac.signal.aborted ? "Cancelled." : describeRequest(err));
    } finally {
      setWorking(false);
    }
  }

  return (
    <section className={cls("aicli-ask", className)} aria-label="Ask">
      <form onSubmit={(e) => void submit(e)}>
        {tasks.length > 0 && (
          <label className="aicli-picker-field">
            <span>Work on</span>
            <select value={task} disabled={working} onChange={(e) => setTask(e.target.value)}>
              <option value="">Nothing, only answer</option>
              {tasks.map((t) => (
                <option key={t.key} value={t.key}>
                  {t.label}
                </option>
              ))}
            </select>
          </label>
        )}
        <RoutePicker choices={choices} value={choice} onChange={setChoice} disabled={working} />
        <textarea aria-label="Prompt" rows={4} value={prompt} disabled={working} onChange={(e) => setPrompt(e.target.value)} />
        <button type="submit" disabled={working || prompt.trim() === ""}>
          {task ? "Run" : "Ask"}
        </button>
        {working && (
          <button type="button" onClick={() => running.current?.abort()}>
            Cancel
          </button>
        )}
      </form>
      <p role="status">{working ? "Working…" : ""}</p>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      {result && (
        <div className="aicli-assistant">
          <p style={pre}>{result.text}</p>
          <p className="aicli-route">{describeRoute(result.route)}</p>
          {result.route.relaxed && result.route.relaxed.length > 0 && (
            <p className="aicli-hint">Your first choice could not serve this. Changed: {result.route.relaxed.join(", ")}.</p>
          )}
          {result.dropped && result.dropped.length > 0 && <p className="aicli-hint">Saved preferences that did not fit: {result.dropped.join(", ")}.</p>}
        </div>
      )}
    </section>
  );
}
