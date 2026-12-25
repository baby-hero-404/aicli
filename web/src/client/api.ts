import { makeHttp, readError } from "./http";
import type { AskResult, ChoiceList, Operation, RoutingPatch, RoutingSettings, Selection } from "./routing";
import {
  type ClientOptions,
  type Conversation,
  type ConversationEvent,
  type ConversationPage,
  type ExportFormat,
  type ProfileOptions,
  type Turn,
} from "./types";

export { readError };

export interface SendResult {
  turn: Turn;
  /** True when the server had already seen this clientMessageId and started nothing new. */
  duplicate: boolean;
}

/** A new conversation: with a fixed `profile`, or with a `task` and an optional `selection` on servers that choose a route. */
export interface NewConversation {
  title?: string;
  profile?: string;
  /** With `profile`: names among its options; empty means the CLI default. */
  model?: string;
  effort?: string;
  /** What to work on, as the host names it. */
  task?: string;
  selection?: Selection;
  /** Keep single messages from choosing another model or effort. */
  lockModel?: boolean;
  lockEffort?: boolean;
}

export interface NewMessage {
  message: string;
  /** Makes a retry safe; one is generated when omitted. */
  clientMessageId?: string;
  /** For a conversation with a profile. */
  model?: string;
  effort?: string;
  /** For a routed conversation: for this message only, on the conversation's provider. */
  selection?: Selection;
}

export type SettingsScope = "preferences" | "policy";

export interface ExportedFile {
  blob: Blob;
  /** Suggested file name from the server. */
  filename: string;
}

export interface Client {
  readonly options: Readonly<ClientOptions>;
  profiles: {
    /** The profiles a client may pick, with the models and effort levels each allows. */
    list(signal?: AbortSignal): Promise<ProfileOptions[]>;
  };
  /** What you may choose for one kind of call: some models can do a job and not continue a conversation. */
  choices(use: Operation, signal?: AbortSignal): Promise<ChoiceList>;
  /** Answers a prompt without tools, files or a session. */
  ask(input: { prompt: string; profile?: string; selection?: Selection }, signal?: AbortSignal): Promise<AskResult>;
  /** Runs one job on a task of the host and waits for it. */
  run(input: { task: string; prompt: string; profile?: string; selection?: Selection }, signal?: AbortSignal): Promise<AskResult>;
  settings: {
    get(scope: SettingsScope, signal?: AbortSignal): Promise<RoutingSettings>;
    update(scope: SettingsScope, patch: RoutingPatch, signal?: AbortSignal): Promise<RoutingSettings>;
  };
  conversations: {
    create(input: NewConversation, signal?: AbortSignal): Promise<Conversation>;
    /** Asks that the next message go to another provider, in a new session that is told the history. */
    switchProvider(id: string, selection: Selection, signal?: AbortSignal): Promise<Conversation>;
    /** The same, but for another login of the conversation's provider. The server picks it and does not name it. */
    switchLogin(id: string, signal?: AbortSignal): Promise<Conversation>;
    list(input?: { cursor?: string; limit?: number }, signal?: AbortSignal): Promise<ConversationPage>;
    get(id: string, signal?: AbortSignal): Promise<Conversation>;
  };
  messages: {
    send(id: string, input: NewMessage, signal?: AbortSignal): Promise<SendResult>;
  };
  turns: {
    /** Resolves when the request was accepted; the outcome arrives on the event stream. */
    cancel(conversationId: string, turnId: string, signal?: AbortSignal): Promise<void>;
  };
  events: {
    list(
      id: string,
      input?: { after?: number; limit?: number },
      signal?: AbortSignal,
    ): Promise<ConversationEvent[]>;
  };
  /** Downloads an export through fetch, so the host's auth header is sent. */
  exportFile(
    id: string,
    input: { format: ExportFormat; turnId?: string },
    signal?: AbortSignal,
  ): Promise<ExportedFile>;
  /** @internal Authenticated fetch used by the event stream. */
  request(path: string, init: RequestInit): Promise<Response>;
}

/** Creates an API client. It never throws on construction. */
export function createClient(options: ClientOptions): Client {
  const { request, json, post, get, withBody } = makeHttp(options);
  const fail = async (res: Response): Promise<never> => {
    throw await readError(res);
  };
  const enc = encodeURIComponent;
  const query = (params: Record<string, string | number | undefined>): string => {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) if (v !== undefined) q.set(k, String(v));
    const s = q.toString();
    return s ? "?" + s : "";
  };

  return {
    options,
    request,
    profiles: {
      list: async (signal) => (await json<{ items: ProfileOptions[] }>("/profiles", get(signal))).data.items,
    },
    choices: async (use, signal) => (await json<ChoiceList>("/models" + query({ for: use }), get(signal))).data,
    ask: async (input, signal) => (await json<AskResult>("/ask", post(input, signal))).data,
    run: async (input, signal) => (await json<AskResult>("/runs", post(input, signal))).data,
    settings: {
      get: async (scope, signal) => (await json<RoutingSettings>(`/routing/${scope}`, get(signal))).data,
      update: async (scope, patch, signal) =>
        (await json<RoutingSettings>(`/routing/${scope}`, withBody("PATCH", patch, signal))).data,
    },
    conversations: {
      switchProvider: async (id, selection, signal) =>
        (await json<Conversation>(`/conversations/${enc(id)}/switch`, post({ selection }, signal))).data,
      switchLogin: async (id, signal) => (await json<Conversation>(`/conversations/${enc(id)}/switch`, post({ anotherLogin: true }, signal))).data,
      create: async (input, signal) => (await json<Conversation>("/conversations", post(input, signal))).data,
      list: async (input = {}, signal) =>
        (await json<ConversationPage>("/conversations" + query({ cursor: input.cursor, limit: input.limit }), get(signal))).data,
      get: async (id, signal) => (await json<Conversation>(`/conversations/${enc(id)}`, get(signal))).data,
    },
    messages: {
      send: async (id, input, signal) => {
        const body: Record<string, unknown> = { message: input.message, clientMessageId: input.clientMessageId ?? newClientMessageId() };
        if (input.model) body.model = input.model;
        if (input.effort) body.effort = input.effort;
        if (input.selection && Object.keys(input.selection).length > 0) body.selection = input.selection;
        const { data, res } = await json<Turn>(`/conversations/${enc(id)}/messages`, post(body, signal));
        return { turn: data, duplicate: res.status === 200 };
      },
    },
    turns: {
      cancel: async (conversationId, turnId, signal) => {
        const res = await request(`/conversations/${enc(conversationId)}/turns/${enc(turnId)}/cancel`, {
          method: "POST",
          ...(signal ? { signal } : {}),
        });
        if (!res.ok) await fail(res);
      },
    },
    events: {
      list: async (id, input = {}, signal) =>
        (
          await json<{ items: ConversationEvent[] }>(
            `/conversations/${enc(id)}/events` + query({ after: input.after, limit: input.limit }),
            get(signal),
          )
        ).data.items,
    },
    exportFile: async (id, input, signal) => {
      const res = await request(
        `/conversations/${enc(id)}/export` + query({ format: input.format, turnId: input.turnId }),
        { method: "GET", ...(signal ? { signal } : {}) },
      );
      if (!res.ok) return fail(res);
      const disposition = res.headers.get("Content-Disposition") ?? "";
      const filename = /filename="([^"]+)"/.exec(disposition)?.[1] ?? `conversation.${input.format}`;
      return { blob: await res.blob(), filename };
    },
  };
}

/** A fresh idempotency key: letters, digits, "-" and "_", at most 64 characters. */
export function newClientMessageId(): string {
  const c = globalThis.crypto;
  if (typeof c?.randomUUID === "function") return c.randomUUID();
  const bytes = new Uint8Array(16);
  c.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}
