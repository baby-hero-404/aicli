"use client";

import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import {
  ApiError,
  streamEvents,
  type Conversation as ConversationInfo,
  type ConversationEvent,
  type ExportFormat,
  type RouteChoice,
  type StreamStatus,
} from "../client";
import { useClient } from "./AicliProvider";
import { describe } from "./describe";
import { ExportMenu, saveBlob } from "./ExportMenu";
import { MessageInput } from "./MessageInput";
import { cls, MessageList } from "./MessageList";
import { addEvent, buildTurns, describeRoute, runningTurn, sessionExpired } from "./model";
import { missingMessage, RoutePicker, useChoices, type Choices } from "./RoutePicker";
import { TurnStatus } from "./TurnStatus";

export interface ConversationProps {
  conversationId: string;
  /** Optional text to offer as editable drafts, never sent automatically. */
  suggestions?: readonly string[];
  className?: string;
}

/**
 * A chat view for one conversation: history, live output, sending, cancelling and exporting.
 * It opens a single event stream when mounted and keeps it across turns; switching
 * `conversationId` starts over with the new conversation. On a routed conversation it also shows the
 * route, lets a message choose another model or effort, and moves the conversation to another provider.
 */
export function Conversation(props: ConversationProps) {
  // Keyed so that all state resets when the conversation changes.
  return <ConversationView key={props.conversationId} {...props} />;
}

function ConversationView({ conversationId, suggestions, className }: ConversationProps) {
  const client = useClient();
  const [events, setEvents] = useState<ConversationEvent[]>([]);
  const [connection, setConnection] = useState<StreamStatus>("connecting");
  const [info, setInfo] = useState<ConversationInfo | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pendingTurn, setPendingTurn] = useState<string | null>(null);
  const [cancellingTurn, setCancellingTurn] = useState<string | null>(null);
  const [choice, setChoice] = useState<RouteChoice>({});
  const choices = useChoices("chat", info?.route !== undefined);

  // A choice names models of one provider, so it ends when the next message goes to another one.
  const show = useCallback((next: ConversationInfo) => {
    const provider = next.switchTo ?? next.route?.provider;
    setInfo(next);
    setChoice((now) => (now.provider && now.provider !== provider ? {} : now));
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    const report = (err: unknown) => {
      if (!ac.signal.aborted) setError(describe(err));
    };
    client.conversations.get(conversationId, ac.signal).then(show, report);
    streamEvents(client, conversationId, {
      signal: ac.signal,
      onEvent: (e) => setEvents((prev) => addEvent(prev, e)),
      onStatus: setConnection,
    }).catch(report);
    return () => ac.abort();
  }, [client, conversationId, show]);

  const turns = useMemo(() => buildTurns(events), [events]);
  const running = runningTurn(turns);
  // Between the server accepting a message and its first event arriving there is no running turn
  // in the transcript yet; the pending turn id bridges that gap so the box stays disabled.
  const awaitingFirstEvent = pendingTurn !== null && !turns.some((t) => t.id === pendingTurn);
  const working = running !== undefined || awaitingFirstEvent;
  const silent = !running || (running.assistant === "" && running.tools.length === 0);
  const expired = sessionExpired(turns) || info?.resumable === false;
  const lastFinished = turns.findLast((t) => t.status !== "running")?.id;
  const routed = info?.route !== undefined;

  // A turn can change the route: it carries out a switch, or moves by itself when quota ran out.
  useEffect(() => {
    if (!routed || !lastFinished) return;
    const ac = new AbortController();
    const timer = setTimeout(() => {
      client.conversations.get(conversationId, ac.signal).then(show, () => {});
    }, 200);
    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  }, [client, conversationId, routed, lastFinished, show]);

  const canSend = connection === "open" && !working && !expired;

  async function send(message: string) {
    setError(null);
    const { selection, missing } = choices.resolve(choice);
    if (missing.length > 0) {
      setError(missingMessage(choices, missing));
      throw new Error("the choice is gone"); // lets the input put the text back
    }
    try {
      const { turn } = await client.messages.send(conversationId, { message, selection });
      setPendingTurn(turn.id);
      setChoice((now) => (now === choice ? {} : now)); // it was for this message only
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
      setError(describe(err));
      throw err;
    }
  }

  function switched(next: ConversationInfo) {
    show(next);
    setChoice({}); // the switch says what the next message uses, and the picker is gone
  }

  function cancel() {
    const id = running?.id ?? pendingTurn;
    if (!id) return;
    setCancellingTurn(id);
    client.turns.cancel(conversationId, id).catch((err: unknown) => {
      setCancellingTurn(null);
      setError(describe(err));
    });
  }

  async function exportAs(format: ExportFormat) {
    const file = await client.exportFile(conversationId, { format });
    saveBlob(file.blob, file.filename);
  }

  let hint: string | undefined;
  if (expired) hint = "This conversation can no longer be continued.";
  else if (connection !== "open") hint = "Waiting for the connection…";

  const activeTurn = running?.id ?? pendingTurn;
  return (
    <section className={cls("aicli-conversation", className)} aria-label={info?.title || "Conversation"}>
      <div className="aicli-toolbar">
        {info?.profile && <span className="aicli-conversation-profile">{info.profile}</span>}
        {info?.route && <span className="aicli-route">{describeRoute(info.route)}</span>}
        <ExportMenu onExport={exportAs} disabled={turns.length === 0} />
      </div>
      {canSend && turns.length === 0 && <p className="aicli-empty">Send a message to start this conversation.</p>}
      <MessageList turns={turns} />
      <TurnStatus
        connection={connection}
        working={working}
        silent={silent}
        cancelling={cancellingTurn !== null && cancellingTurn === activeTurn}
        onCancel={cancel}
      />
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      {info?.route && !expired && (
        <details className="aicli-route-options">
          <summary>Model for the next message</summary>
          {info.switchTo || info.anotherLogin ? (
            <p>The next message goes to {info.switchTo ?? `another ${info.route.provider} login`}.</p>
          ) : (
            <>
              <RoutePicker choices={choices} value={choice} onChange={setChoice} provider={info.route.provider} hide={["fallbacks", ...(info.locks ?? [])]} disabled={working} />
              <SwitchProvider info={info} choices={choices} disabled={working} onSwitched={switched} />
              <SwitchLogin info={info} disabled={working} onSwitched={switched} />
            </>
          )}
        </details>
      )}
      <MessageInput onSend={send} disabled={!canSend} {...(suggestions ? { suggestions } : {})} {...(hint ? { hint } : {})} />
    </section>
  );
}

type SwitchProps = { info: ConversationInfo; disabled: boolean; onSwitched: (c: ConversationInfo) => void };

/** Asks for another provider, after saying what that provider will be given. */
function SwitchProvider({ info, choices, disabled, onSwitched }: SwitchProps & { choices: Choices }) {
  const client = useClient();
  const [choice, setChoice] = useState<RouteChoice>({});
  const current = info.route?.provider ?? "";
  if (!choices.list?.providers.some((p) => p.name !== current && !p.unavailable)) return null;

  async function confirm(): Promise<string | null> {
    const { selection, missing } = choices.resolve(choice);
    if (missing.length > 0) return missingMessage(choices, missing);
    try {
      onSwitched(await client.conversations.switchProvider(info.id, selection));
      return null;
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
      return err instanceof ApiError && err.code === "forbidden" ? "This conversation may not be shown to that provider." : describe(err);
    }
  }

  return (
    <SwitchPanel title="Switch provider" action="Switch" stay={`Stay with ${current}`} ready={!!choice.provider} disabled={disabled} onConfirm={confirm}>
      {(busy) => (
        <>
          <RoutePicker legend="Switch to" choices={choices} value={choice} onChange={setChoice} exclude={[current]} hide={["fallbacks"]} disabled={busy} />
          <p>
            {choice.provider ?? "The other provider"} will get the messages of this conversation and can work on the same files. {tooMany}
          </p>
        </>
      )}
    </SwitchPanel>
  );
}

/** Asks for another login of the provider. Which one is up to the server. */
function SwitchLogin({ info, disabled, onSwitched }: SwitchProps) {
  const client = useClient();
  const current = info.route?.provider ?? "";
  if (!info.canSwitchLogin) return null;

  async function confirm(): Promise<string | null> {
    try {
      onSwitched(await client.conversations.switchLogin(info.id));
      return null;
    } catch (err) {
      return err instanceof ApiError && err.code === "login_unavailable" ? `No other ${current} login can take this conversation now.` : describe(err);
    }
  }

  return (
    <SwitchPanel title="Use another login" action="Use another login" stay="Keep this login" ready disabled={disabled} onConfirm={confirm}>
      {() => (
        <p>
          The next message starts a new session under another {current} login. It gets the messages of this conversation. {tooMany}
        </p>
      )}
    </SwitchPanel>
  );
}

const tooMany = "If they are too long, the older ones are summarized.";

interface SwitchPanelProps {
  title: string;
  /** What the button that confirms says, and the one that closes the panel. */
  action: string;
  stay: string;
  ready: boolean;
  disabled: boolean;
  /** Returns what went wrong, or null. */
  onConfirm: () => Promise<string | null>;
  children: (busy: boolean) => ReactNode;
}

/** A button that first shows what a switch means. */
function SwitchPanel({ title, action, stay, ready, disabled, onConfirm, children }: SwitchPanelProps) {
  const [open, setOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  if (!open) {
    return (
      <button type="button" disabled={disabled} onClick={() => setOpen(true)}>
        {title}…
      </button>
    );
  }

  async function confirm() {
    setBusy(true);
    setError(null);
    setError(await onConfirm());
    setBusy(false);
  }

  return (
    <div role="group" aria-label={title} className="aicli-switch">
      {children(busy)}
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      <button type="button" disabled={busy || disabled || !ready} onClick={() => void confirm()}>
        {action}
      </button>
      <button type="button" disabled={busy} onClick={() => setOpen(false)}>
        {stay}
      </button>
    </div>
  );
}
