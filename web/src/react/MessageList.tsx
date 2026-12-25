"use client";

import { useLayoutEffect, useRef } from "react";
import { describeRoute, historyNote, turnFailure, type TurnUsage, type TurnView } from "./model";

const pre = { whiteSpace: "pre-wrap", overflowWrap: "anywhere" } as const;

/**
 * The transcript. Everything is rendered as text: output from a CLI is untrusted, so it is
 * never interpreted as HTML or markdown.
 */
export function MessageList({ turns, className }: { turns: readonly TurnView[]; className?: string }) {
  const log = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const last = useRef(0);
  // On every render, not only for new turns: what appears around the list can make it shorter.
  useLayoutEffect(() => {
    const el = log.current;
    if (!el || !follow.current) return;
    el.scrollTop = el.scrollHeight - el.clientHeight;
    last.current = el.scrollTop;
  });

  return (
    <div
      ref={log}
      role="log"
      aria-live="polite"
      aria-relevant="additions text"
      aria-label="Conversation"
      className={cls("aicli-messages", className)}
      onScroll={({ currentTarget: el }) => {
        // Only the reader moves the list up. A scroll event can arrive after the list has shrunk.
        if (el.scrollHeight - el.clientHeight - el.scrollTop <= 2) follow.current = true;
        else if (el.scrollTop < last.current) follow.current = false;
        last.current = el.scrollTop;
      }}
    >
      {turns.map((t) => (
        <article key={t.id} className="aicli-turn" data-status={t.status}>
          {t.user !== undefined && (
            <div className="aicli-user">
              <span className="aicli-author">You</span>
              <p style={pre}>{t.user}</p>
            </div>
          )}
          {t.tools.length > 0 && (
            <ul className="aicli-tools">
              {t.tools.map((tool, i) => (
                <li
                  key={i}
                  className="aicli-tool"
                  data-done={tool.done}
                  data-error={tool.isError ? "true" : undefined}
                  data-denied={tool.denied ? "true" : undefined}
                >
                  <span className="aicli-tool-name">{tool.name}</span>
                  {tool.denied && <span className="aicli-tool-denied"> (denied)</span>}
                  {tool.summary && <span className="aicli-tool-summary" style={pre}>{` ${tool.summary}`}</span>}
                </li>
              ))}
            </ul>
          )}
          {(t.assistant !== "" || t.status === "running") && (
            <div className="aicli-assistant">
              <span className="aicli-author">Assistant</span>
              <p style={pre}>{t.assistant}</p>
            </div>
          )}
          {t.route && <p className="aicli-route">{describeRoute(t.route)}</p>}
          {historyNote(t) && <p className="aicli-history">{historyNote(t)}</p>}
          {t.status === "completed" && t.usage && <p className="aicli-usage">{formatUsage(t.usage)}</p>}
          {t.status === "failed" && (
            <p role="alert" className="aicli-failure">
              {turnFailure(t)}
            </p>
          )}
          {t.status === "cancelled" && <p className="aicli-cancelled">Cancelled.</p>}
        </article>
      ))}
    </div>
  );
}

export function cls(...names: (string | undefined)[]): string {
  return names.filter(Boolean).join(" ");
}

function formatUsage(usage: TurnUsage): string {
  const parts: string[] = [];
  if (usage.inputTokens !== undefined) parts.push(`${usage.inputTokens} in`);
  if (usage.outputTokens !== undefined) parts.push(`${usage.outputTokens} out`);
  if (usage.totalTokens !== undefined) parts.push(`${usage.totalTokens} total`);
  return `Tokens: ${parts.join(" · ")}`;
}
