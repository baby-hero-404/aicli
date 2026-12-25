import type { ConversationEvent, Route } from "../client";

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
  /** The server's sentence about the failure. */
  reason?: string;
  /** What the server logged the turn under. */
  requestId?: string;
  usage?: TurnUsage;
  /** What answered, on a routed conversation. */
  route?: Route;
  /** What a session that began with this turn was told of the conversation: "complete", "summary" or "partial". */
  history?: string;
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
  const afterTool = new Set<string>();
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
        if (e.meta?.request_id) t.requestId = e.meta.request_id;
        break;
      case "assistant.text":
        // What is said after a tool is another message than what was said before it.
        if (afterTool.delete(e.turnId) && t.assistant) t.assistant += "\n\n";
        t.assistant += e.text ?? "";
        break;
      case "tool.use":
        afterTool.add(e.turnId);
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
        const route = parseRoute(e.meta);
        if (route) t.route = route;
        if (e.meta?.history) t.history = e.meta.history;
        break;
      }
      case "turn.cancelled":
        t.status = "cancelled";
        break;
      case "turn.failed": {
        t.status = "failed";
        if (e.meta?.history) t.history = e.meta.history;
        if (e.meta?.failure) t.failure = e.meta.failure;
        if (e.meta?.reason) t.reason = e.meta.reason;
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

/** Sentences for the error kinds of a server that chooses routes; the same whether a request or a turn failed. */
const KINDS: Record<string, string> = {
  choice_expired: "The available models have changed. Check your choice and send again.",
  selection_conflict: "These choices do not go together. Change one of them.",
  no_eligible_route: "Nothing that you may use matches these choices.",
  unsupported_capability: "The chosen provider cannot do this. Choose another one.",
  unsupported_effort: "The chosen model does not have this effort level.",
  model_unavailable: "The chosen model is not available any more. Choose another one.",
  login_unavailable: "The AI login needed for this cannot be used now. Try another provider or a new conversation, or ask an administrator.",
  attempts_exhausted: "Several accounts were tried and none could answer.",
  busy: "All accounts are in use right now. Try again in a moment.",
  catalog_unavailable: "There is no usable list of models yet. Refresh the models of an account, then try again.",
  summary_unavailable: "The conversation could not be summarized, so it was not moved.",
  transfer_refused: "This conversation cannot be moved safely. It stays where it is. Start a new conversation to use another provider or login.",
  auth_failed: "The AI account needs to sign in again.",
  cli_failed: "The AI tool failed. Its output is not shown here.",
  output_limit: "The answer was too long and was stopped.",
  timeout: "It took too long and was stopped.",
  conflict: "Something changed in the meantime. Reload and try again.",
};

/** The sentence for an error kind, or undefined for a code that is none. */
export function kindMessage(code: string): string | undefined {
  return Object.hasOwn(KINDS, code) ? KINDS[code] : undefined;
}

/** A short, user-facing sentence for a failure code. */
export function failureMessage(code: string | undefined, retryAfterSeconds?: number): string {
  switch (code) {
    case "quota_exhausted":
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
      return (code && kindMessage(code)) || "The run failed.";
  }
}

/** Adds the ID that lets an operator find the request in the server's log. */
export function withRequestId(text: string, requestId: string | undefined): string {
  return requestId ? `${text} (Request ID: ${requestId})` : text;
}

/** What the reader should know about a new session that was not told every message word for word. */
export function historyNote(t: TurnView): string | undefined {
  switch (t.history) {
    case "summary":
      return "A new session began here. It got a summary of the older messages and the latest ones in full.";
    case "partial":
      return "A new session began here. It did not get the older messages: they were too long and could not be summarized.";
    default:
      return undefined;
  }
}

/** The sentence for a failed turn. The request ID follows, unless the user is the one who can help. */
export function turnFailure(t: TurnView): string {
  const own = t.failure === "awaiting_input" || t.failure === "session_expired";
  return withRequestId(failureMessage(t.failure, t.retryAfterSeconds), own ? undefined : t.requestId);
}

/** Adds the model the CLI said it ran to name, when that is not the one it was asked for. */
export function withReported(name: string | undefined, rawModel?: string, reportedModel?: string): string | undefined {
  return name && reportedModel && reportedModel !== rawModel ? `${name}, answered by ${reportedModel}` : name;
}

/** One line for a route: provider, model and effort. */
export function describeRoute(r: Route): string {
  const model = r.model && r.model !== r.rawModel ? `${r.model} (${r.rawModel})` : r.rawModel;
  return [r.provider, withReported(model, r.rawModel, r.reportedModel), r.effort || r.rawEffort]
    .filter(Boolean)
    .join(" · ");
}

function parseRoute(meta?: Record<string, string>): Route | undefined {
  if (!meta?.provider || !meta.raw_model) return undefined;
  return {
    provider: meta.provider,
    rawModel: meta.raw_model,
    ...(meta.model ? { model: meta.model } : {}),
    ...(meta.tier ? { tier: meta.tier } : {}),
    ...(meta.effort ? { rawEffort: meta.effort } : {}),
    ...(meta.reported_model ? { reportedModel: meta.reported_model } : {}),
  };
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
