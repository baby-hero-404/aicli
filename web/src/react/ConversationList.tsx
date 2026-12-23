"use client";

import { useEffect, useRef, useState } from "react";
import { ApiError, type Conversation, type ProfileOptions } from "../client";
import { useClient } from "./AicliProvider";
import { describe, describeRequest } from "./describe";
import type { TaskOption } from "./AskPanel";
import { cls } from "./MessageList";
import { PromptRoute, usePromptRoute } from "./PromptRoute";

export interface ConversationListProps {
  /** Default profile for new conversations; must be on the server's allowlist. */
  profile?: string;
  /** Allowed profiles for new conversations; when more than one is given, a selector is shown. */
  profiles?: readonly string[];
  /**
   * What new conversations can work on, for a server that chooses routes. The profile selectors are then
   * replaced by a task selector and optional model settings.
   */
  tasks?: readonly TaskOption[];
  selectedId?: string;
  /** Show history without offering a new conversation when the host has no login available. */
  canCreate?: boolean;
  onSelect: (conversationId: string) => void;
  pageSize?: number;
  className?: string;
}

/**
 * Your conversations, newest first, with a button to start a new one. When the server lists
 * models or effort levels for the chosen profile (GET /profiles), selectors for them appear;
 * a profile without them shows none.
 */
export function ConversationList({ profile, profiles, tasks, selectedId, canCreate = true, onSelect, pageSize = 20, className }: ConversationListProps) {
  const client = useClient();
  const options = profiles && profiles.length > 0 ? profiles : [profile ?? "antigravity"];
  const [chosenProfile, setChosenProfile] = useState(profile ?? options[0]!);
  const activeProfile = options.includes(chosenProfile) ? chosenProfile : options[0]!;
  const [items, setItems] = useState<Conversation[]>([]);
  // Created since the list was last asked for: the first page may have been read before them.
  const created = useRef<Conversation[]>([]);
  const [next, setNext] = useState<string | undefined>();
  const [loading, setLoading] = useState(true);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [choices, setChoices] = useState<ProfileOptions[]>([]);
  const [model, setModel] = useState("");
  const [effort, setEffort] = useState("");
  const routed = tasks !== undefined;
  const [chosenTask, setTask] = useState("");
  const task = tasks?.find((t) => t.key === chosenTask)?.key ?? tasks?.[0]?.key ?? "";
  const route = usePromptRoute("jobs", canCreate && routed);
  const current = choices.find((c) => c.profile === activeProfile);
  const models = current?.models ?? [];
  const efforts = current?.efforts ?? [];
  // A choice that the newly selected profile does not offer falls back to the CLI default.
  const activeModel = models.includes(model) ? model : "";
  const activeEffort = efforts.includes(effort) ? effort : "";

  useEffect(() => {
    if (routed || !canCreate) return;
    const ac = new AbortController();
    // Older servers have no /profiles: the list then offers the profile alone.
    client.profiles.list(ac.signal).then(
      (items) => setChoices(items),
      () => {},
    );
    return () => ac.abort();
  }, [client, routed, canCreate]);

  useEffect(() => {
    const ac = new AbortController();
    created.current = [];
    client.conversations.list({ limit: pageSize }, ac.signal).then(
      (page) => {
        setItems([...created.current.filter((c) => !page.items.some((x) => x.id === c.id)), ...page.items]);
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
    if (creating || (routed && (!task || !route.ready))) return;
    setError(null);
    const { selection, error: invalid } = route.resolve();
    if (invalid) {
      setError(invalid);
      return;
    }
    setCreating(true);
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
      created.current = [c, ...created.current];
      setItems((prev) => [c, ...prev.filter((x) => x.id !== c.id)]);
      onSelect(c.id);
    } catch (err) {
      if (err instanceof ApiError && err.code === "choice_expired") route.reload();
      setError(describeRequest(err));
    } finally {
      setCreating(false);
    }
  }

  return (
    <nav className={cls("aicli-list", className)} aria-label="Conversations">
      {canCreate && (
        <div className="aicli-list-controls">
          {tasks && tasks.length > 1 && (
            <select aria-label="Task" className="aicli-task-select" value={task} disabled={creating} onChange={(e) => setTask(e.target.value)}>
              {tasks.map((t) => (
                <option key={t.key} value={t.key}>
                  {t.label}
                </option>
              ))}
            </select>
          )}
          {routed && <PromptRoute fields={route.fields} disabled={creating} conversation />}
          {!routed && options.length > 1 && (
            <select
              aria-label="Profile"
              className="aicli-profile-select"
              value={activeProfile}
              disabled={creating}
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
            <select aria-label="Model" className="aicli-model-select" value={activeModel} disabled={creating} onChange={(e) => setModel(e.target.value)}>
              <option value="">Default model</option>
              {models.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
          )}
          {efforts.length > 0 && (
            <select aria-label="Effort" className="aicli-effort-select" value={activeEffort} disabled={creating} onChange={(e) => setEffort(e.target.value)}>
              <option value="">Default effort</option>
              {efforts.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>
          )}
          <button type="button" disabled={creating || (routed && (!task || !route.ready))} onClick={() => void create()}>
            {creating ? "Creating…" : "New conversation"}
          </button>
        </div>
      )}
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      <h2>History</h2>
      {loading && <p role="status">Loading conversations…</p>}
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
