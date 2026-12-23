"use client";

import { useId, useRef, useState, type FormEvent } from "react";
import { ApiError, type AskResult, type Attempt } from "../client";
import { useClient } from "./AicliProvider";
import { describeRequest } from "./describe";
import { cls } from "./MessageList";
import { failureMessage, withReported } from "./model";
import { PromptRoute, usePromptRoute } from "./PromptRoute";

/** Something the host lets users work on. */
export interface TaskOption {
  /** What the server knows it by. */
  key: string;
  label: string;
}

export interface AskPanelProps {
  /** Tasks that a job may run on. Without any, the panel only answers prompts. */
  tasks?: readonly TaskOption[];
  /** Pin the panel to one workspace job instead of offering the answer/task selector. */
  task?: TaskOption;
  /** An editable starter for an empty prompt. Using it does not submit. */
  examplePrompt?: string;
  className?: string;
}

const pre = { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } as const;

function describeSelection({ provider, model, rawModel, reportedModel, tier, effort, rawEffort }: AskResult["requested"] & Partial<AskResult["route"]>) {
  const name = withReported(model && rawModel && model !== rawModel ? `${model} (${rawModel})` : model || rawModel, rawModel, reportedModel);
  return [
    provider && `Provider: ${provider}`,
    name && `Model: ${name}`,
    tier && `Quality: ${tier}`,
    (effort || rawEffort) && `Effort: ${effort || rawEffort}`,
  ].filter(Boolean).join(" · ") || "Automatic";
}

/** Every start of a CLI for one prompt, and why the request moved on. */
function Attempts({ list }: { list: readonly Attempt[] }) {
  return (
    <details className="aicli-attempts">
      <summary>What was tried ({list.length})</summary>
      <ol aria-label="What was tried">
        {list.map((a, i) => (
          <li key={i}>
            {`${a.provider} · ${a.rawModel}: ${a.reason ? failureMessage(a.reason) : "answered"} (${(a.elapsedMs / 1000).toFixed(1)} s)`}
          </li>
        ))}
      </ol>
    </details>
  );
}

/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
export function AskPanel({ tasks = [], task: assigned, examplePrompt, className }: AskPanelProps) {
  const client = useClient();
  const promptId = useId();
  const input = useRef<HTMLTextAreaElement>(null);
  const [prompt, setPrompt] = useState("");
  const [selected, setSelected] = useState("");
  // A chosen task that the host no longer offers falls back to an answer.
  const task = assigned?.key ?? tasks.find((t) => t.key === selected)?.key ?? "";
  const isJob = assigned !== undefined || task !== "";
  const missingTask = isJob && !task;
  const route = usePromptRoute(isJob ? "jobs" : "ask", !missingTask);
  const [result, setResult] = useState<AskResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [failed, setFailed] = useState<readonly Attempt[]>([]);
  const [working, setWorking] = useState(false);
  const running = useRef<AbortController | null>(null);
  const canSubmit = !working && prompt.trim() !== "" && !missingTask && route.ready;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!canSubmit) return;
    const { selection, error: invalid } = route.resolve();
    if (invalid) {
      setError(invalid);
      return;
    }
    const ac = new AbortController();
    running.current = ac;
    setWorking(true);
    setError(null);
    setFailed([]);
    setResult(null);
    try {
      setResult(await (isJob ? client.run({ task, prompt, selection }, ac.signal) : client.ask({ prompt, selection }, ac.signal)));
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") route.reload();
      if (err instanceof ApiError) setFailed(err.attempts ?? []);
      setError(ac.signal.aborted ? "Cancelled." : describeRequest(err));
    } finally {
      setWorking(false);
    }
  }

  return (
    <section className={cls("aicli-ask", className)} aria-label={isJob ? "Run task" : "Ask"}>
      <form onSubmit={(e) => void submit(e)}>
        {assigned ? (
          <p className="aicli-task">Work on: <strong>{assigned.label}</strong></p>
        ) : tasks.length > 0 && (
          <label className="aicli-picker-field">
            <span>Work on</span>
            <select value={task} disabled={working} onChange={(e) => setSelected(e.target.value)}>
              <option value="">Nothing, only answer</option>
              {tasks.map((t) => (
                <option key={t.key} value={t.key}>
                  {t.label}
                </option>
              ))}
            </select>
          </label>
        )}
        <div className="aicli-prompt">
          <div className="aicli-prompt-heading">
            <label htmlFor={promptId}>Prompt</label>
            {examplePrompt && !prompt && (
              <button type="button" onClick={() => { setPrompt(examplePrompt); input.current?.focus(); }}>Use example</button>
            )}
          </div>
          <textarea
            id={promptId}
            ref={input}
            rows={4}
            value={prompt}
            placeholder={isJob ? "Describe the task…" : "What would you like to know?"}
            readOnly={working}
            onChange={(e) => setPrompt(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
                e.preventDefault();
                e.currentTarget.form?.requestSubmit();
              }
            }}
          />
        </div>
        {missingTask ? (
          <p role="alert" className="aicli-error">This workspace is missing its task key. The host must configure it before you can run a task.</p>
        ) : (
          <PromptRoute fields={route.fields} disabled={working} />
        )}
        <div className="aicli-submit">
          <span className="aicli-hint">Ctrl / ⌘ + Enter to {isJob ? "run" : "ask"}</span>
          <button
            type={working ? "button" : "submit"}
            disabled={!working && !canSubmit}
            onClick={working ? () => running.current?.abort() : undefined}
          >
            {working ? "Cancel" : isJob ? "Run" : "Ask"}
          </button>
        </div>
      </form>
      <p role="status">{working ? "Working…" : ""}</p>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      {failed.length > 0 && <Attempts list={failed} />}
      {result && (
        <div className="aicli-assistant">
          <span className="aicli-author">Response</span>
          <p style={pre}>{result.text}</p>
          <dl className="aicli-route aicli-route-result">
            <dt>Requested</dt><dd>{describeSelection(result.requested)}</dd>
            <dt>Used</dt><dd>{describeSelection(result.route)}</dd>
          </dl>
          <p className="aicli-usage">
            {result.elapsedMs} ms · {result.dispatches} {result.dispatches === 1 ? "dispatch" : "dispatches"}
            {result.usage && ` · ${result.usage.tokens} tokens`}
          </p>
          {result.attempts && result.attempts.length > 1 && <Attempts list={result.attempts} />}
          {result.route.relaxed && result.route.relaxed.length > 0 && (
            <p className="aicli-hint">Your first choice could not serve this. Changed: {result.route.relaxed.join(", ")}.</p>
          )}
          {result.dropped && result.dropped.length > 0 && <p className="aicli-hint">Saved preferences that did not fit: {result.dropped.join(", ")}.</p>}
        </div>
      )}
    </section>
  );
}
