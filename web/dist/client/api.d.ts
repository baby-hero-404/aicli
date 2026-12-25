import { AskResult, ChoiceList, Operation, RoutingPatch, RoutingSettings, Selection } from "./routing.js";
import { ClientOptions, Conversation, ConversationEvent, ConversationPage, ExportFormat, ProfileOptions, Turn } from "./types.js";
import { readError } from "./http.js";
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
  ask(input: {
    prompt: string;
    profile?: string;
    selection?: Selection;
  }, signal?: AbortSignal): Promise<AskResult>;
  /** Runs one job on a task of the host and waits for it. */
  run(input: {
    task: string;
    prompt: string;
    profile?: string;
    selection?: Selection;
  }, signal?: AbortSignal): Promise<AskResult>;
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
    list(input?: {
      cursor?: string;
      limit?: number;
    }, signal?: AbortSignal): Promise<ConversationPage>;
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
    list(id: string, input?: {
      after?: number;
      limit?: number;
    }, signal?: AbortSignal): Promise<ConversationEvent[]>;
  };
  /** Downloads an export through fetch, so the host's auth header is sent. */
  exportFile(id: string, input: {
    format: ExportFormat;
    turnId?: string;
  }, signal?: AbortSignal): Promise<ExportedFile>;
  /** @internal Authenticated fetch used by the event stream. */
  request(path: string, init: RequestInit): Promise<Response>;
}
/** Creates an API client. It never throws on construction. */
export declare function createClient(options: ClientOptions): Client;
/** A fresh idempotency key: letters, digits, "-" and "_", at most 64 characters. */
export declare function newClientMessageId(): string;
export { readError };