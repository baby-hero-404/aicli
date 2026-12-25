/** Public types of the conversation API. They mirror the JSON the server sends. */

import type { Attempt, Route } from "./routing";

export type EventKind =
  | "user.message"
  | "turn.started"
  | "assistant.text"
  | "tool.use"
  | "tool.result"
  | "turn.completed"
  | "turn.failed"
  | "turn.cancelled";

export type TurnStatus = "running" | "completed" | "failed" | "cancelled";

export interface Conversation {
  id: string;
  title?: string;
  /** The fixed CLI profile; absent on a conversation that has a route instead. */
  profile?: string;
  /** What a routed conversation works on. */
  task?: string;
  /** What the next message uses if it names nothing. Lists leave it out. */
  route?: Route;
  /** The provider that the next message goes to, after a switch was asked for. */
  switchTo?: string;
  /** The next message goes to another login of the same provider, after that was asked for. */
  anotherLogin?: boolean;
  /** Whether that can be asked for at all; not whether there is such a login. */
  canSwitchLogin?: boolean;
  /** What messages may not choose: "model", "effort". */
  locks?: string[];
  /** The conversation's default model and effort; absent means the CLI's own default. */
  model?: string;
  effort?: string;
  /** False once the CLI session can no longer be continued; history stays readable. */
  resumable: boolean;
  /** The running turn, if any. */
  activeTurnId?: string;
  createdAt: string;
  updatedAt: string;
}

export interface Turn {
  id: string;
  status: TurnStatus;
  startedAt: string;
  finishedAt?: string;
  /** For a message that was sent before: what became of it. */
  failure?: string;
  reason?: string;
  route?: Route;
}

export interface ToolInfo {
  name: string;
  summary?: string;
  isError?: boolean;
  denied?: boolean;
}

export interface ConversationEvent {
  /** Consecutive per conversation, starting at 1. */
  seq: number;
  turnId?: string;
  time: string;
  kind: EventKind;
  text?: string;
  tool?: ToolInfo;
  /**
   * For user.message: `request_id`, under which the server logged the message and its turn.
   * For turn.failed: `failure` (for example "quota_exceeded") and, when known, `retry_after_seconds`.
   * On the final event of a turn run on a pooled account: `account_id`; of a routed one: `reason`,
   * `provider`, `model`, `raw_model`, `tier`, `effort`.
   */
  meta?: Record<string, string>;
}

export interface ConversationPage {
  items: Conversation[];
  nextCursor?: string;
}

export type ExportFormat = "md" | "json";

/** What a client may choose for one allowlisted profile. */
export interface ProfileOptions {
  profile: string;
  /** Allowed models; the CLI default (no model) is always allowed. */
  models: string[];
  /** The CLI's reasoning-effort levels, lowest first; empty when it has none. */
  efforts: string[];
}

export interface ClientOptions {
  /** URL prefix where the host mounted the API, for example "/api/aicli". */
  baseUrl: string;
  /**
   * Extra headers for every request, for example `{ Authorization: "Bearer …" }`. Called per
   * request, so tokens can be refreshed. Never put credentials in the URL.
   */
  getHeaders?: () => Promise<Record<string, string>> | Record<string, string>;
  /** Pass "include" when the host authenticates with a cookie on another origin. */
  credentials?: RequestCredentials;
  /** Replaces the global fetch (tests, custom transports). */
  fetch?: typeof fetch;
}

/** The server answered with an error. `code` is the stable machine-readable reason. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** When trying again may help, if the server said so. */
  readonly retryAfterSeconds?: number;
  /** The ID under which the server logged the request: what an operator needs to look into it. */
  readonly requestId?: string;
  /** What was started before it failed, for AicliClient.ask and run. */
  readonly attempts?: Attempt[];
  constructor(status: number, code: string, message: string, retryAfterSeconds?: number, requestId?: string, attempts?: Attempt[]) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    if (retryAfterSeconds !== undefined) this.retryAfterSeconds = retryAfterSeconds;
    if (requestId) this.requestId = requestId;
    if (attempts) this.attempts = attempts;
  }
}
