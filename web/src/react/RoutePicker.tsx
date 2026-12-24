"use client";

import { useCallback, useEffect, useId, useState } from "react";
import { selectKeys, type ChoiceList, type ModelChoice, type Operation, type RouteChoice, type Selection } from "../client";
import { useClient } from "./AicliProvider";
import { describe } from "./describe";
import { cls } from "./MessageList";
import { failureMessage } from "./model";

export interface Choices {
  /** undefined while the first list is loading, or when it could not be had. */
  list?: ChoiceList;
  error?: string;
  reload: () => void;
  /**
   * Turns names into the keys to send. Parts that are no longer offered are left out and named in `missing`:
   * do not send a choice then, or it silently becomes Auto. Without a list no part is offered.
   */
  resolve: (choice: RouteChoice) => { selection: Selection; missing: string[] };
}

/** Loads what the user may choose, again shortly before the keys expire, and whenever `reload` is called. */
export function useChoices(use: Operation, enabled = true): Choices {
  const client = useClient();
  const [catalog, setCatalog] = useState<{ use: typeof use; list?: ChoiceList; error?: string }>();
  const { list, error } = catalog?.use === use ? catalog : {};
  const [version, setVersion] = useState(0);
  const reload = useCallback(() => setVersion((v) => v + 1), []);

  useEffect(() => {
    if (!enabled) return;
    const ac = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    client.choices(use, ac.signal).then(
      (next) => {
        if (ac.signal.aborted) return;
        setCatalog({ use, list: next });
        const left = Date.parse(next.expiresAt) - Date.now() - 60_000;
        // A clock that is far off must not turn this into a loop.
        if (Number.isFinite(left)) timer = setTimeout(reload, Math.max(left, 60_000));
      },
      (err: unknown) => {
        if (ac.signal.aborted) return;
        setCatalog({ use, error: describe(err) });
      },
    );
    return () => {
      ac.abort();
      clearTimeout(timer);
    };
  }, [client, use, enabled, version, reload]);

  const resolve = useCallback((choice: RouteChoice) => selectKeys(list, choice), [list]);
  return { reload, resolve, ...(list ? { list } : {}), ...(error ? { error } : {}) };
}

/** What to tell the user when `resolve` names missing parts. */
export function missingMessage(choices: Choices, missing: string[]): string {
  const what = missing.join(", ");
  return choices.list ? `Not available any more: ${what}. Choose again.` : `The models are not loaded, so your choice (${what}) cannot be used now. Reload them and try again.`;
}

export interface RoutePickerProps {
  choices: Choices;
  value: RouteChoice;
  onChange: (value: RouteChoice) => void;
  /** Offer the models of this provider only, without a choice of provider. */
  provider?: string;
  /** Leave these out: "model" (with quality), "effort", "fallbacks". */
  hide?: readonly string[];
  /** Providers that are not offered. */
  exclude?: readonly string[];
  disabled?: boolean;
  className?: string;
  /** The heading of the group. */
  legend?: string;
}

const AUTO = "";

const FALLBACK_LABELS: Record<string, string> = { tier: "Lower quality when quota runs out", effort: "Less reasoning effort" };

export function ChoiceStatus({ choices: { error, reload }, className }: Pick<RoutePickerProps, "choices" | "className">) {
  if (error) {
    return (
      <div className={cls("aicli-picker", className)}>
        <p role="alert" className="aicli-error">
          {error}
        </p>
        <button type="button" onClick={reload}>
          Reload models
        </button>
      </div>
    );
  }
  return <p role="status" className={cls("aicli-picker", className)}>Loading models…</p>;
}

/**
 * Selects for quality, provider, model and effort. Each starts on Auto, which leaves the choice to the
 * settings. It only filters what the server offers: whether choices go together is the server's to say.
 */
export function RoutePicker({ choices, value, onChange, provider, hide = [], exclude = [], disabled = false, className, legend = "Model choice" }: RoutePickerProps) {
  const id = useId();
  const { list } = choices;
  if (!list) return <ChoiceStatus choices={choices} className={className} />;

  const providers = list.providers.filter((p) => !exclude.includes(p.name));
  const at = provider ?? value.provider;
  const chosen = list.providers.find((p) => p.name === at);
  const models: ModelChoice[] = chosen ? chosen.models : [];
  const raw = models.find((m) => m.rawId === value.rawModel);
  const matching = (chosen ? models : providers.flatMap((p) => p.models)).filter((m) =>
    raw ? m === raw : (value.model ? m.id === value.model : !m.onlyNamed) && (!value.tier || m.tier === value.tier),
  );
  const efforts = list.efforts.filter((e) => matching.some((m) => m.efforts?.includes(e.name)));
  const unavailable = providers.filter((p) => p.unavailable);

  /** Drops what an earlier choice leaves empty; the rest of a value is kept. */
  const set = (next: { [K in keyof RouteChoice]: RouteChoice[K] | undefined }) => onChange(Object.fromEntries(Object.entries(next).filter(([, v]) => v !== AUTO && v !== undefined)));

  function chooseProvider(name: string) {
    // A model is kept if the other provider has the same one.
    const shared = raw?.id ?? value.model;
    const same = list?.providers.find((p) => p.name === name)?.models.find((m) => m.id && m.id === shared);
    set({ ...value, provider: name, model: name || !shared ? AUTO : shared, rawModel: name ? (same?.rawId ?? AUTO) : AUTO, rawEffort: AUTO });
  }

  function chooseModel(v: string) {
    const target = chosen ? { provider: chosen.name, rawModel: v, model: AUTO } : { model: v, rawModel: AUTO };
    set({ ...value, ...target, tier: v ? AUTO : (value.tier ?? AUTO), rawEffort: AUTO, ...(v || !provider ? {} : { provider: AUTO }) });
  }

  function chooseEffort(v: string) {
    const own = v.startsWith("raw:");
    set({ ...value, effort: own ? AUTO : v, rawEffort: own ? v.slice(4) : AUTO });
  }

  const select = (label: string, current: string, options: { value: string; label: string; disabled?: boolean }[], change: (v: string) => void, off = false) => (
    <label className="aicli-picker-field" htmlFor={`${id}-${label}`}>
      <span>{label}</span>
      <select id={`${id}-${label}`} value={current} disabled={disabled || off} onChange={(e) => change(e.target.value)}>
        <option value={AUTO}>Auto</option>
        {/* What was chosen and is gone stays visible, so that nothing changes silently. */}
        {current !== AUTO && !options.some((o) => o.value === current) && <option value={current}>{current.replace(/^raw:/, "")} (not available)</option>}
        {options.map((o) => (
          <option key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );

  const fallbacksSet = Object.keys(value.fallbacks ?? {}).length;
  const exact = Boolean(value.model || value.rawModel);
  return (
    <fieldset className={cls("aicli-picker", className)}>
      <legend>{legend}</legend>
      {!hide.includes("model") &&
        select("Quality", exact ? AUTO : (value.tier ?? AUTO), list.tiers.map((t) => ({ value: t.name, label: t.name })), (tier) => set({ ...value, tier }), exact)}
      {provider === undefined &&
        select(
          "Provider",
          value.provider ?? AUTO,
          providers.map((p) => ({ value: p.name, label: p.unavailable ? `${p.name} (unavailable)` : p.name, disabled: Boolean(p.unavailable) })),
          chooseProvider,
        )}
      {!hide.includes("model") &&
        select(
          "Model",
          value.rawModel ?? value.model ?? AUTO,
          chosen
            ? models.map((m) => ({ value: m.rawId, label: m.name + (m.hidden ? " (hidden)" : "") + (m.onlyNamed ? " (only when chosen)" : "") }))
            : list.models.map((m) => ({ value: m.name, label: m.name })),
          chooseModel,
        )}
      {!hide.includes("effort") &&
        select(
          "Effort",
          value.rawEffort ? `raw:${value.rawEffort}` : (value.effort ?? AUTO),
          [
            ...efforts.map((e) => ({ value: e.name, label: e.name })),
            ...(raw?.rawEfforts ?? []).map((e) => ({ value: `raw:${e.name}`, label: `${e.name} (${chosen?.name} only)` })),
          ],
          chooseEffort,
        )}
      {exact && !hide.includes("model") && <p className="aicli-hint">Set Model to Auto to choose a quality instead.</p>}
      {!hide.includes("fallbacks") && list.fallbacks.length > 0 && (
        <details className="aicli-picker-fallbacks">
          <summary>Fallback options{fallbacksSet > 0 ? ` (${fallbacksSet} set)` : ""}</summary>
          <div className="aicli-picker-fields">
            {list.fallbacks.map((f) => (
              <label key={f.name} className="aicli-picker-field">
                <span>{FALLBACK_LABELS[f.name] ?? `Another ${f.name}`}</span>
                <select
                  disabled={disabled}
                  value={value.fallbacks?.[f.name] ?? AUTO}
                  onChange={(e) => {
                    const fallbacks = { ...value.fallbacks };
                    const v = e.target.value;
                    if (v === "allow" || v === "never") fallbacks[f.name] = v;
                    else delete fallbacks[f.name];
                    set({ ...value, fallbacks: Object.keys(fallbacks).length > 0 ? fallbacks : undefined });
                  }}
                >
                  <option value={AUTO}>Default</option>
                  <option value="allow">Allow</option>
                  <option value="never">Never</option>
                </select>
              </label>
            ))}
          </div>
          <p className="aicli-hint">What may change when your choice cannot serve the request. Default follows your saved settings.</p>
        </details>
      )}
      {(chosen ? [chosen] : providers).some((p) => p.stale) && <p className="aicli-hint">Some model lists are out of date.</p>}
      {unavailable.map((p) => (
        <p key={p.name} className="aicli-hint">
          {p.name}: {p.unavailable === "unsupported_capability" ? "Unavailable for this type of request." : failureMessage(p.unavailable)}
        </p>
      ))}
      {providers.every((p) => p.models.length === 0) && unavailable.length === 0 && <p className="aicli-empty">There is no model that you may use.</p>}
    </fieldset>
  );
}
