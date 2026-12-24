/** Choosing which provider, model and effort serve a request. The types mirror the JSON the server sends. */

/** A kind of call: a prompt without tools, one job on a task, or a conversation. */
export type Operation = "ask" | "jobs" | "chat";

/** One thing to choose. `name` is text for people; only `key` goes back to the server. */
export interface Choice {
  key: string;
  name: string;
}

export interface ModelChoice extends Choice {
  /** The name shared by equal models of several providers; absent for one that nobody reviewed. */
  id?: string;
  /** The provider's own name for the model. */
  rawId: string;
  tier?: string;
  hidden?: boolean;
  /** Answers only when it is chosen, never for a quality or an effort alone. */
  onlyNamed?: boolean;
  efforts: string[] | null;
  /** The provider's own effort levels, where the host allows them. */
  rawEfforts?: Choice[];
}

export interface ProviderChoice extends Choice {
  /** Why nothing can be chosen here now, for example "catalog_unavailable". */
  unavailable?: string;
  /** Some of the model lists are due for a refresh. */
  stale?: boolean;
  /** Some models come from a list that the host wrote. */
  static?: boolean;
  liveAt?: string;
  models: ModelChoice[];
}

/** What you may choose from. The keys are yours alone and stop working at `expiresAt`, or when a list or setting changes. */
export interface ChoiceList {
  revision: string;
  expiresAt: string;
  tiers: Choice[];
  efforts: Choice[];
  models: Choice[];
  providers: ProviderChoice[];
  /** What a request may allow or forbid giving up when its first choice cannot serve it. */
  fallbacks: FallbackChoice[];
}

/** `key` allows it for one request and `denyKey` forbids it; with neither the settings decide. */
export interface FallbackChoice extends Choice {
  denyKey: string;
}

/** Keys from a ChoiceList. What is left out is chosen by the settings. */
export interface Selection {
  provider?: string;
  model?: string;
  tier?: string;
  effort?: string;
  rawEffort?: string;
  /** For each fallback its `key` or its `denyKey`. */
  fallbacks?: string[];
}

/** A choice by names, which stays meaningful when a new ChoiceList brings new keys. */
export interface RouteChoice {
  provider?: string;
  /** A shared model ID, or with `provider` and `rawModel` the provider's own name. */
  model?: string;
  rawModel?: string;
  tier?: string;
  effort?: string;
  rawEffort?: string;
  /** By name: "provider", "model", "effort", "tier". One that is left out follows the settings. */
  fallbacks?: Record<string, "allow" | "never">;
}

/** The keys for a choice, and the parts of it that the list no longer offers. Without a list that is every part. */
export function selectKeys(list: ChoiceList | undefined, choice: RouteChoice): { selection: Selection; missing: string[] } {
  const selection: Selection = {};
  const missing: string[] = [];
  const find = (field: Exclude<keyof Selection, "fallbacks">, from: readonly Choice[] | undefined, wanted: string | undefined) => {
    if (!wanted) return;
    const key = from?.find((c) => c.name === wanted)?.key;
    if (key) selection[field] = key;
    else missing.push(wanted);
  };
  const provider = list?.providers.find((p) => p.name === choice.provider);
  const model = provider?.models.find((m) => m.rawId === choice.rawModel);
  find("provider", list?.providers, choice.provider);
  if (choice.rawModel) {
    if (model) selection.model = model.key;
    else missing.push(choice.rawModel);
  } else {
    find("model", list?.models, choice.model);
  }
  find("tier", list?.tiers, choice.tier);
  find("effort", list?.efforts, choice.effort);
  find("rawEffort", model?.rawEfforts, choice.rawEffort);
  // One that is no longer offered was forbidden by the host, so leaving it out allows nothing.
  const fallbacks = (list?.fallbacks ?? []).flatMap((f) => {
    const wanted = choice.fallbacks?.[f.name];
    return wanted ? [wanted === "allow" ? f.key : f.denyKey] : [];
  });
  if (fallbacks.length > 0) selection.fallbacks = fallbacks;
  return { selection, missing };
}

/** What served a request, or will serve the next message. */
export interface Route {
  provider: string;
  model?: string;
  rawModel: string;
  tier?: string;
  effort?: string;
  rawEffort?: string;
  /** What the CLI itself said it ran. */
  reportedModel?: string;
  /** The choices that were given up, as the request allowed: "provider", "model", "effort", "tier". */
  relaxed?: string[];
}

/** One start of a CLI for a request. */
export interface Attempt {
  provider: string;
  rawModel: string;
  /** Why it failed, as an error kind; absent for an answer. */
  reason?: string;
  startedAt: string;
  elapsedMs: number;
}

export interface AskResult {
  text: string;
  requested: { provider?: string; model?: string; rawModel?: string; tier?: string; effort?: string; rawEffort?: string };
  route: Route;
  /** What was tried, in order, and why the request moved on. */
  attempts?: Attempt[];
  /** How many times a CLI was started for it. */
  dispatches: number;
  elapsedMs: number;
  /** The CLI got the schema, which does not say that the text follows it. */
  schemaDelivered?: boolean;
  usage?: { tokens: number; costUsd: number };
  /** Saved preferences that did not fit this request. */
  dropped?: string[];
}

export interface Distribution {
  mode: "fixed" | "round_robin" | "weighted";
  weights?: Record<string, number>;
}

/** Routing settings. An absent field inherits from the layer below. */
export interface RoutingFields {
  provider?: string;
  model?: string;
  tier?: string;
  effort?: string;
  provider_order?: string[];
  auto_tiers?: string[];
  distribution?: Distribution;
  /** By "provider/raw model ID"; lower first. */
  model_priority?: Record<string, number>;
  model_effort?: Record<string, string>;
  tier_effort?: Record<string, string>;
  provider_fallback?: boolean;
  model_fallback?: boolean;
  effort_fallback?: boolean;
  tier_fallback?: boolean;
  auto_switch?: boolean;
}

export type RoutingField = keyof RoutingFields;

export interface RoutingSettings {
  /** Goes back with an update, which fails with "conflict" when somebody else was faster. */
  revision: number;
  /** What was saved here: your preferences, or the administrator's policy. */
  settings: RoutingFields;
  /** What applies in the end, and which layer each field comes from. */
  effective: RoutingFields;
  sources: Partial<Record<RoutingField, string>>;
  /** The fields you may change; empty when all are read-only for you. */
  editable: RoutingField[];
}

export interface RoutingPatch {
  revision: number;
  set?: RoutingFields;
  /** Fields whose saved value is removed. */
  reset?: RoutingField[];
}
