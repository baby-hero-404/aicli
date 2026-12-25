"use client";

import { useEffect, useState } from "react";
import type { StreamStatus } from "../client";
import { cls } from "./MessageList";

/** How long a CLI may show nothing before the status line says so. */
const SILENT_AFTER_MS = 15_000;

export interface TurnStatusProps {
  connection: StreamStatus;
  /** A turn is running. */
  working: boolean;
  /** Cancel was requested and has not taken effect yet. */
  cancelling: boolean;
  /** The turn has shown no output yet. After 15 seconds the line says so. */
  silent?: boolean;
  onCancel: () => void;
  className?: string;
}

/** Connection and progress line, with the Cancel button while a turn runs. */
export function TurnStatus({ connection, working, cancelling, silent = false, onCancel, className }: TurnStatusProps) {
  const waiting = working && silent;
  const [overdue, setOverdue] = useState(false);
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setOverdue(true), SILENT_AFTER_MS);
    return () => {
      clearTimeout(timer);
      setOverdue(false);
    };
  }, [waiting]);

  let text = "";
  if (connection === "connecting") text = "Connecting…";
  else if (connection === "reconnecting") text = "Connection lost. Reconnecting…";
  else if (cancelling) text = "Cancelling…";
  else if (waiting && overdue) text = "No output from the CLI yet. Still waiting…";
  else if (working) text = "Working…";
  return (
    <div role="status" className={cls("aicli-status", className)} data-connection={connection}>
      <span>{text}</span>
      {working && !cancelling && (
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      )}
    </div>
  );
}
