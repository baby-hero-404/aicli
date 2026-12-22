"use client";

import { useEffect, useState } from "react";
import { ApiError, type Conversation, type ProfileOptions, type RouteChoice } from "../client";
import { useClient } from "./AicliProvider";
import { describe, describeRequest } from "./describe";
import type { TaskOption } from "./AskPanel";
import { cls } from "./MessageList";
import { missingMessage, RoutePicker, useChoices } from "./RoutePicker";

export interface ConversationListProps {
  /** Default profile for new conversations; must be on the server's allowlist. */
  profile?: string;
  /** Allowed profiles for new conversations; when more than one is given, a selector is shown. */
  profiles?: readonly string[];
  /**
   * What new conversations can work on, for a server that chooses routes. The profile selectors are then
   * replaced by one for the task and a RoutePicker.
   */
  tasks?: readonly TaskOption[];
  selectedId?: string;
  onSelect: (conversationId: string) => void;
  pageSize?: number;
  className?: string;
}

/**
 * Your conversations, newest first, with a button to start a new one. When the server lists
 * models or effort levels for the chosen profile (GET /profiles), selectors for them appear;
 * a profile without them shows none.
 */
export function ConversationList({ profile, profiles, tasks, selectedId, onSelect, pageSize = 20, className }: ConversationListProps) {
  const client = useClient();
  const options = profiles && profiles.length > 0 ? profiles : [profile ?? "antigravity"];
  const [chosenProfile, setChosenProfile] = useState(profile ?? options[0]!);
  const activeProfile = options.includes(chosenProfile) ? chosenProfile : options[0]!;
  const [items, setItems] = useState<Conversation[]>([]);
  const [next, setNext] = useState<string | undefined>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [choices, setChoices] = useState<ProfileOptions[]>([]);
  const [model, setModel] = useState("");
  const [effort, setEffort] = useState("");
  const routed = tasks !== undefined;
  const [chosenTask, setTask] = useState("");
  const task = tasks?.find((t) => t.key === chosenTask)?.key ?? tasks?.[0]?.key ?? "";
  const [route, setRoute] = useState<RouteChoice>({});
  const routeChoices = useChoices("jobs", routed);
  const current = choices.find((c) => c.profile === activeProfile);
  const models = current?.models ?? [];
  const efforts = current?.efforts ?? [];
  // A choice that the newly selected profile does not offer falls back to the CLI default.
  const activeModel = models.includes(model) ? model : "";
  const activeEffort = efforts.includes(effort) ? effort : "";

  useEffect(() => {
    if (routed) return;
    const ac = new AbortController();
    // Older servers have no /profiles: the list then offers the profile alone.
    client.profiles.list(ac.signal).then(
      (items) => setChoices(items),
      () => {},
    );
    return () => ac.abort();
  }, [client, routed]);

  useEffect(() => {
    const ac = new AbortController();
    client.conversations.list({ limit: pageSize }, ac.signal).then(
      (page) => {
        setItems(page.items);
        setNext(page.nextCursor);
        setLoading(false);
      },
      (err: unknown) => {
        if (ac.signal.aborted) return;
        setError(describe(err));
        setLoading(false);
      },
    );
    return () => ac.abort();
  }, [client, pageSize]);

  async function loadMore() {
    if (!next) return;
    setLoading(true);
    try {
      const page = await client.conversations.list({ cursor: next, limit: pageSize });
      setItems((prev) => [...prev, ...page.items]);
      setNext(page.nextCursor);
    } catch (err) {
      setError(describe(err));
    } finally {
      setLoading(false);
    }
  }

  async function create() {
    setError(null);
    const { selection, missing } = routeChoices.resolve(route);
    if (missing.length > 0) {
      setError(missingMessage(routeChoices, missing));
      return;
    }
    try {
      const c = await client.conversations.create(
        routed
          ? { task, selection }
          : {
              profile: activeProfile,
              ...(activeModel ? { model: activeModel } : {}),
              ...(activeEffort ? { effort: activeEffort } : {}),
            },
      );
      setItems((prev) => [c, ...prev]);
      onSelect(c.id);
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") routeChoices.reload();
      setError(describeRequest(err));
    }
  }

  return (
    <nav className={cls("aicli-list", className)} aria-label="Conversations">
      <div className="aicli-list-controls">
        {tasks && tasks.length > 1 && (
          <select aria-label="Task" className="aicli-task-select" value={task} onChange={(e) => setTask(e.target.value)}>
            {tasks.map((t) => (
              <option key={t.key} value={t.key}>
                {t.label}
              </option>
            ))}
          </select>
        )}
        {routed && <RoutePicker choices={routeChoices} value={route} onChange={setRoute} />}
        {!routed && options.length > 1 && (
          <select
            aria-label="Profile"
            className="aicli-profile-select"
            value={activeProfile}
            onChange={(e) => setChosenProfile(e.target.value)}
          >
            {options.map((p) => (
              <option key={p} value={p}>
                {p}
              </option>
            ))}
          </select>
        )}
        {models.length > 0 && (
          <select aria-label="Model" className="aicli-model-select" value={activeModel} onChange={(e) => setModel(e.target.value)}>
            <option value="">Default model</option>
            {models.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        )}
        {efforts.length > 0 && (
          <select aria-label="Effort" className="aicli-effort-select" value={activeEffort} onChange={(e) => setEffort(e.target.value)}>
            <option value="">Default effort</option>
            {efforts.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        )}
        <button type="button" disabled={routed && !task} onClick={() => void create()}>
          New conversation
        </button>
      </div>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      <ul>
        {items.map((c) => (
          <li key={c.id}>
            <button type="button" aria-current={c.id === selectedId ? "true" : undefined} onClick={() => onSelect(c.id)}>
              <span className="aicli-list-title">{c.title || "Untitled"}</span>
              <span className="aicli-list-profile">{[c.profile, tasks?.find((t) => t.key === c.task)?.label ?? c.task, c.model, c.effort].filter(Boolean).join(" · ")}</span>
              <time dateTime={c.createdAt}>{new Date(c.createdAt).toLocaleString()}</time>
            </button>
          </li>
        ))}
      </ul>
      {!loading && items.length === 0 && !error && <p className="aicli-empty">No conversations yet.</p>}
      {next && (
        <button type="button" disabled={loading} onClick={() => void loadMore()}>
          Load more
        </button>
      )}
    </nav>
  );
}
