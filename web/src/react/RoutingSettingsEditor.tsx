"use client";

import { useEffect, useState, type FormEvent } from "react";
import { ApiError, type RoutingField, type RoutingFields, type RoutingPatch, type RoutingSettings, type SettingsScope } from "../client";
import { useClient } from "./AicliProvider";
import { describeRequest } from "./describe";
import { cls } from "./MessageList";

type Kind = "text" | "switch" | "list" | "json" | readonly string[];

const TIERS = ["low", "medium", "high"];
const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

const FIELDS: { field: RoutingField; label: string; kind: Kind; hint?: string }[] = [
  { field: "tier", label: "Quality", kind: TIERS },
  { field: "provider", label: "Provider", kind: "text" },
  { field: "model", label: "Model", kind: "text", hint: "The shared name, as in the model list" },
  { field: "effort", label: "Effort", kind: EFFORTS },
  { field: "provider_order", label: "Order of providers", kind: "list", hint: "Separated by commas, first choice first" },
  { field: "auto_tiers", label: "Order of qualities", kind: "list", hint: "For requests that name none; others are not used" },
  { field: "distribution", label: "Distribution", kind: "json", hint: '{"mode":"fixed"}, {"mode":"round_robin"} or {"mode":"weighted","weights":{"a":3,"b":1}}' },
  { field: "model_priority", label: "Order of models", kind: "json", hint: '{"provider/model": 1}, lower first' },
  { field: "model_effort", label: "Effort by model", kind: "json", hint: '{"model": "high"}' },
  { field: "tier_effort", label: "Effort by quality", kind: "json", hint: '{"high": "high"}' },
  { field: "provider_fallback", label: "Use another provider if needed", kind: "switch" },
  { field: "model_fallback", label: "Use another model if needed", kind: "switch" },
  { field: "effort_fallback", label: "Use a lower effort if needed", kind: "switch" },
  { field: "tier_fallback", label: "Use a lower quality when quota is used up", kind: "switch" },
  { field: "auto_switch", label: "Move conversations to another provider automatically", kind: "switch" },
];

const SOURCES: Record<string, string> = {
  library: "built-in",
  host: "set by the host",
  administrator: "set by an administrator",
  personal: "your preference",
};

/** A value as the text of its input; "" when it is not set. */
function toText(kind: Kind, value: unknown): string {
  if (value === undefined) return "";
  if (kind === "json") return JSON.stringify(value);
  return Array.isArray(value) ? value.join(", ") : String(value);
}

/** The value of an input's text. It throws on text that is no JSON where it must be. */
function fromText(kind: Kind, text: string): unknown {
  if (kind === "json") return JSON.parse(text);
  if (kind === "switch") return text === "true";
  if (kind === "list") {
    return text
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
  }
  return text.trim();
}

const present = (kind: Kind, value: unknown) => (kind === "switch" && value !== undefined ? (value ? "Yes" : "No") : toText(kind, value) || "—");

export interface RoutingSettingsEditorProps {
  /** Your own preferences, or the policy for everybody, which only administrators can change. */
  scope: SettingsScope;
  className?: string;
}

/** Shows the settings that apply and where each comes from, and edits those that the user may change. */
export function RoutingSettingsEditor({ scope, className }: RoutingSettingsEditorProps) {
  return <Editor key={scope} scope={scope} {...(className ? { className } : {})} />;
}

function Editor({ scope, className }: RoutingSettingsEditorProps) {
  const client = useClient();
  const [current, setCurrent] = useState<RoutingSettings | null>(null);
  /** Changed inputs by field; "" removes the saved value. */
  const [draft, setDraft] = useState<Partial<Record<RoutingField, string>>>({});
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);
  const title = scope === "policy" ? "Routing policy" : "My preferences";

  useEffect(() => {
    const ac = new AbortController();
    client.settings.get(scope, ac.signal).then(setCurrent, (err: unknown) => {
      if (!ac.signal.aborted) setError(describeRequest(err));
    });
    return () => ac.abort();
  }, [client, scope]);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!current) return;
    const set: Record<string, unknown> = {};
    const reset: RoutingField[] = [];
    for (const { field, label, kind } of FIELDS) {
      const text = draft[field];
      if (text === undefined || text === toText(kind, current.settings[field])) continue;
      if (text.trim() === "") {
        reset.push(field);
        continue;
      }
      try {
        set[field] = fromText(kind, text);
      } catch {
        setError(`${label}: this is not valid JSON.`);
        return;
      }
    }
    const patch: RoutingPatch = { revision: current.revision };
    if (Object.keys(set).length > 0) patch.set = set as RoutingFields;
    if (reset.length > 0) patch.reset = reset;
    setError(null);
    setNotice("");
    if (!patch.set && !patch.reset) {
      setDraft({});
      return;
    }
    setSaving(true);
    try {
      setCurrent(await client.settings.update(scope, patch));
      setDraft({});
      setNotice("Saved.");
    } catch (err) {
      if (err instanceof ApiError && err.code === "conflict") {
        // The user's changes stay in the inputs, beside the values that somebody else saved.
        try {
          setCurrent(await client.settings.get(scope));
          setError("Somebody else changed these settings. The current values are shown; check your changes and save again.");
        } catch (again) {
          setError(describeRequest(again));
        }
      } else if (err instanceof ApiError && err.code === "invalid_request") {
        setError(err.message);
      } else {
        setError(describeRequest(err));
      }
    } finally {
      setSaving(false);
    }
  }

  const editable = current?.editable ?? [];
  return (
    <section className={cls("aicli-settings", className)} aria-label={title}>
      <h2>{title}</h2>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      <p role="status">{notice}</p>
      {!current && !error && <p>Loading settings…</p>}
      {current && (
        <form onSubmit={(e) => void save(e)}>
          {editable.length === 0 && <p className="aicli-hint">You can see these settings but not change them.</p>}
          <table>
            <thead>
              <tr>
                <th scope="col">Setting</th>
                <th scope="col">In effect</th>
                {editable.length > 0 && <th scope="col">Saved here</th>}
              </tr>
            </thead>
            <tbody>
              {FIELDS.map(({ field, label, kind, hint }) => {
                const source = current.sources[field];
                const text = draft[field] ?? toText(kind, current.settings[field]);
                const change = (v: string) => setDraft((d) => ({ ...d, [field]: v }));
                const options = kind === "switch" ? ["true", "false"] : typeof kind === "object" ? kind : null;
                return (
                  <tr key={field}>
                    <th scope="row">{label}</th>
                    <td>
                      {present(kind, current.effective[field])}
                      {source && <span className="aicli-badge">{SOURCES[source] ?? source}</span>}
                    </td>
                    {editable.length > 0 && (
                      <td>
                        {editable.includes(field) && (
                          <>
                            {options ? (
                              <select aria-label={label} value={text} disabled={saving} onChange={(e) => change(e.target.value)}>
                                <option value="">Not set</option>
                                {options.map((o) => (
                                  <option key={o} value={o}>
                                    {kind === "switch" ? present(kind, o === "true") : o}
                                  </option>
                                ))}
                              </select>
                            ) : (
                              <input aria-label={label} title={hint} placeholder={hint} value={text} disabled={saving} onChange={(e) => change(e.target.value)} />
                            )}
                            {text !== "" && (
                              <button type="button" aria-label={`Reset ${label}`} disabled={saving} onClick={() => change("")}>
                                Reset
                              </button>
                            )}
                          </>
                        )}
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
          {editable.length > 0 && (
            <button type="submit" disabled={saving || Object.keys(draft).length === 0}>
              Save
            </button>
          )}
        </form>
      )}
    </section>
  );
}
