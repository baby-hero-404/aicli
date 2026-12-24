"use client";

import { useId, useState } from "react";
import type { Operation, RouteChoice } from "../client";
import { ChoiceStatus, missingMessage, RoutePicker, useChoices, type Choices } from "./RoutePicker";

type Mode = "auto" | "quality" | "advanced";

interface RouteFields {
  mode: Mode;
  setMode: (mode: Mode) => void;
  tier: string;
  setTier: (tier: string) => void;
  advanced: RouteChoice;
  setAdvanced: (choice: RouteChoice) => void;
  choices: Choices;
}

/** Keep drafts separate. Only the active mode can put constraints on a request. */
export function usePromptRoute(kind: Operation, enabled = true) {
  const [mode, setMode] = useState<Mode>("auto");
  const [tier, setTier] = useState("");
  const [custom, setAdvanced] = useState<RouteChoice>();
  const choices = useChoices(kind, enabled && mode !== "auto");
  const quality = tier ? { tier } : {};
  // Start advanced editing at the selected tier until it has its own draft.
  const advanced = custom ?? quality;
  const ready = mode === "auto" || !!choices.list && (mode === "advanced" || choices.list.tiers.some((t) => t.name === tier));

  function resolve() {
    if (mode === "auto") return {};
    const { selection, missing } = choices.resolve(mode === "quality" ? quality : advanced);
    return missing.length ? { error: missingMessage(choices, missing) } : { selection };
  }

  return { ready, resolve, reload: choices.reload, fields: { mode, setMode, tier, setTier, advanced, setAdvanced, choices } };
}

const examples: Record<string, string> = { low: "Simple rewrites", medium: "Everyday questions", high: "Complex analysis" };

export function PromptRoute({ fields, disabled, conversation = false }: { fields: RouteFields; disabled: boolean; conversation?: boolean }) {
  const id = useId();
  const { mode, setMode, tier, setTier, advanced, setAdvanced, choices } = fields;
  const levels = [
    ["auto", conversation ? "Automatic" : "Prompt only", "Let aicli choose"],
    ["quality", "By quality", "Pick a model tier"],
    ["advanced", "Advanced", "Provider, model & effort"],
  ] as const;

  return (
    <div className="aicli-routing">
      <fieldset className="aicli-levels" disabled={disabled}>
        <legend>Model selection</legend>
        <div className="aicli-options">
          {levels.map(([value, title, detail]) => (
            <label key={value}>
              <input type="radio" name={id} value={value} aria-label={title} aria-describedby={`${id}-${value}`} checked={mode === value} onChange={() => setMode(value)} />
              <span>{title}</span>
              <small id={`${id}-${value}`}>{detail}</small>
            </label>
          ))}
        </div>
      </fieldset>
      {mode === "quality" && (!choices.list ? <ChoiceStatus choices={choices} /> : (
        <fieldset className="aicli-levels" disabled={disabled}>
          <legend>Model quality</legend>
          <div className="aicli-options">
            {choices.list.tiers.map(({ name }) => {
              const title = name.charAt(0).toUpperCase() + name.slice(1);
              return (
                <label key={name}>
                  <input type="radio" name={`${id}-tier`} value={name} aria-label={title} checked={tier === name} onChange={() => setTier(name)} />
                  <span>{title}</span>
                  {examples[name] && <small>{examples[name]}</small>}
                </label>
              );
            })}
          </div>
          {choices.list.tiers.length === 0 ? (
            <p role="status" className="aicli-hint">No quality tiers are available. Try choosing a model in Advanced.</p>
          ) : tier && !choices.list.tiers.some((t) => t.name === tier) ? (
            <p role="alert" className="aicli-error">The {tier} tier is no longer available. Choose another tier.</p>
          ) : <p className="aicli-hint">Choose a model tier without setting a provider or reasoning effort.</p>}
        </fieldset>
      ))}
      {mode === "advanced" && (
        <>
          <p className="aicli-hint">Choose a model or a quality tier. Effort controls how much the model reasons. Leave any other setting on Auto.</p>
          <RoutePicker choices={choices} value={advanced} onChange={setAdvanced} disabled={disabled} />
        </>
      )}
    </div>
  );
}
