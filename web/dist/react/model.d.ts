import { Route } from "../client/routing.js";
import { ConversationEvent } from "../client/types.js";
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
export declare function addEvent(events: ConversationEvent[], e: ConversationEvent): ConversationEvent[];
/** Groups events into turns, in the order the turns started. Events without a turn are skipped. */
export declare function buildTurns(events: readonly ConversationEvent[]): TurnView[];
/** The turn that is still running, if any. */
export declare function runningTurn(turns: readonly TurnView[]): TurnView | undefined;
/** True when a turn failed because the CLI session is gone: the conversation can only be read. */
export declare function sessionExpired(turns: readonly TurnView[]): boolean;
/** The sentence for an error kind, or undefined for a code that is none. */
export declare function kindMessage(code: string): string | undefined;
/** A short, user-facing sentence for a failure code. */
export declare function failureMessage(code: string | undefined, retryAfterSeconds?: number): string;
/** Adds the ID that lets an operator find the request in the server's log. */
export declare function withRequestId(text: string, requestId: string | undefined): string;
/** What the reader should know about a new session that was not told every message word for word. */
export declare function historyNote(t: TurnView): string | undefined;
/** The sentence for a failed turn. The request ID follows, unless the user is the one who can help. */
export declare function turnFailure(t: TurnView): string;
/** Adds the model the CLI said it ran to name, when that is not the one it was asked for. */
export declare function withReported(name: string | undefined, rawModel?: string, reportedModel?: string): string | undefined;
/** One line for a route: provider, model and effort. */
export declare function describeRoute(r: Route): string;