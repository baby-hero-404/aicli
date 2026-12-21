import type { ConversationEvent } from "../client";

/** One tool call as shown in the transcript. */
export interface ToolView {
  name: string;
  /** What the call was given; replaced by its output once the call finishes. */
  summary?: string;
  done: boolean;
  isError?: boolean;
  denied?: boolean;
}

/** Token usage reported on a completed turn, when available. */
export interface TurnUsage {
  inputTokens?: number;
  outputTokens?: number;
  totalTokens?: number;
}

/** One turn: what the user said and how the assistant answered. */
export interface TurnView {
  id: string;
  user?: string;
  assistant: string;
  tools: ToolView[];
  status: "running" | "completed" | "failed" | "cancelled";
  /** Failure code when status is "failed", for example "quota_exceeded". */
  failure?: string;
  retryAfterSeconds?: number;
  usage?: TurnUsage;
}

/**
 * Appends an event to an ordered list. An event whose seq is not above the last one is a
 * duplicate (a reconnect replayed it) and leaves the list untouched, same reference.
 */
export function addEvent(events: ConversationEvent[], e: ConversationEvent): ConversationEvent[] {
  const last = events[events.length - 1];
  if (last && e.seq <= last.seq) return events;
  return [...events, e];
}

/** Groups events into turns, in the order the turns started. Events without a turn are skipped. */
export function buildTurns(events: readonly ConversationEvent[]): TurnView[] {
  const turns: TurnView[] = [];
  const byId = new Map<string, TurnView>();
  for (const e of events) {
    if (!e.turnId) continue;
    let t = byId.get(e.turnId);
    if (!t) {
      t = { id: e.turnId, assistant: "", tools: [], status: "running" };
      byId.set(e.turnId, t);
      turns.push(t);
    }
    switch (e.kind) {
      case "user.message":
        t.user = e.text ?? "";
        break;
      case "assistant.text":
        t.assistant += e.text ?? "";
        break;
      case "tool.use":
        t.tools.push({ name: e.tool?.name ?? "tool", ...(e.tool?.summary ? { summary: e.tool.summary } : {}), done: false });
        break;
      case "tool.result": {
        const name = e.tool?.name;
        const open = [...t.tools].reverse().find((x) => !x.done && x.name === (name ?? x.name));
        if (open) {
          open.done = true;
          if (e.tool?.summary) open.summary = e.tool.summary;
          if (e.tool?.isError) open.isError = true;
          if (e.tool?.denied) open.denied = true;
        } else if (e.tool?.denied && name) {
          // Some CLIs (e.g. Claude) emit permission_denials on the final result line after tool.result.
          const prev = [...t.tools].reverse().find((x) => x.name === name);
          if (prev) {
            prev.denied = true;
            if (e.tool.isError) prev.isError = true;
          } else {
            t.tools.push({
              name,
              ...(e.tool.summary ? { summary: e.tool.summary } : {}),
              done: true,
              ...(e.tool.isError ? { isError: true } : {}),
              denied: true,
            });
          }
        }
        break;
      }
      case "turn.completed": {
        t.status = "completed";
        const usage = parseUsage(e.meta);
        if (usage) t.usage = usage;
        break;
      }
      case "turn.cancelled":
        t.status = "cancelled";
        break;
      case "turn.failed": {
        t.status = "failed";
        if (e.meta?.failure) t.failure = e.meta.failure;
        const secs = Number(e.meta?.retry_after_seconds);
        if (Number.isFinite(secs) && secs > 0) t.retryAfterSeconds = secs;
        break;
      }
      case "turn.started":
        break;
    }
  }
  return turns;
}

/** The turn that is still running, if any. */
export function runningTurn(turns: readonly TurnView[]): TurnView | undefined {
  return turns.find((t) => t.status === "running");
}

/** True when a turn failed because the CLI session is gone: the conversation can only be read. */
export function sessionExpired(turns: readonly TurnView[]): boolean {
  return turns.some((t) => t.failure === "session_expired");
}

/** A short, user-facing sentence for a failure code. */
export function failureMessage(code: string | undefined, retryAfterSeconds?: number): string {
  switch (code) {
    case "quota_exceeded":
      return retryAfterSeconds
        ? `The AI usage quota is used up. It should be available again in about ${formatDuration(retryAfterSeconds)}.`
        : "The AI usage quota is used up.";
    case "auth_invalid":
      return "The AI account needs to sign in again.";
    case "awaiting_input":
      return "The assistant stopped to ask a question that cannot be answered here. Try rephrasing your request.";
    case "session_expired":
      return "This conversation can no longer be continued. You can still read and export it.";
    case "interrupted":
      return "The turn was interrupted. Send your message again.";
    case "no_account":
      return "No AI account you may use has a working login. Add one or ask an administrator.";
    default:
      return "The run failed.";
  }
}

function parseUsage(meta?: Record<string, string>): TurnUsage | undefined {
  if (!meta) return undefined;
  const num = (k: string): number | undefined => {
    const raw = meta[k];
    if (raw === undefined || raw === "") return undefined;
    const n = Number(raw);
    return Number.isFinite(n) && n >= 0 ? n : undefined;
  };
  const inputTokens = num("input_tokens");
  const outputTokens = num("output_tokens");
  const totalTokens = num("total_tokens");
  if (inputTokens === undefined && outputTokens === undefined && totalTokens === undefined) return undefined;
  return {
    ...(inputTokens !== undefined ? { inputTokens } : {}),
    ...(outputTokens !== undefined ? { outputTokens } : {}),
    ...(totalTokens !== undefined ? { totalTokens } : {}),
  };
}

function formatDuration(seconds: number): string {
  if (seconds < 90) return `${Math.round(seconds)} seconds`;
  if (seconds < 5400) return `${Math.round(seconds / 60)} minutes`;
  return `${Math.round(seconds / 3600)} hours`;
}
