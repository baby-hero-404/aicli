import { makeHttp } from "./http";
import type { ClientOptions } from "./types";

/** How an account may be signed in, per provider. */
export interface ProviderMethods {
  /** A login in a browser terminal (the host mounted one). */
  pty: boolean;
  /** Pasting the CLI's login file(s). */
  import: boolean;
  /** An API key. */
  apiKey: boolean;
}

export interface Provider {
  provider: string;
  /** The name to show. */
  label: string;
  profiles: string[];
  methods: ProviderMethods;
  /** The hosts of the provider's sign-in page, for readLoginOutput. */
  signInHosts: string[];
  /** HOME-relative paths of the login files an import takes. */
  credentialFiles: string[];
  /** Models an account may be restricted to. */
  models: string[];
  efforts: string[];
}

export type AccountScope = "private" | "group" | "global";
export type AccountState = "ok" | "busy" | "cooldown" | "auth_invalid" | "uncertain" | "disabled" | "corrupt";

/** An account as the server shows it. Fields marked "manage" are present only when canManage. */
export interface Account {
  id: string;
  label?: string;
  provider?: string;
  profile?: string;
  scope?: AccountScope;
  groups?: string[];
  priority: number;
  state: AccountState;
  cooldownUntil?: string;
  canManage: boolean;
  /** Whether the caller's own runs may use it; managing an account does not imply it. */
  canUse: boolean;
  /** Owned by the caller. */
  mine: boolean;
  /** manage */
  owner?: string;
  /** manage */
  models?: string[];
  /** manage: model → end of its cooldown */
  modelCooldowns?: Record<string, string>;
  /** manage: group of models that share a limit → end of its cooldown */
  groupCooldowns?: Record<string, string>;
  /** manage */
  activeLeases?: number;
  /** manage */
  credentialKind?: "files" | "apiKey";
}

export interface AccountSubject {
  userId: string;
  groups: string[];
  isAdmin: boolean;
}

export interface AccountList {
  items: Account[];
  subject: AccountSubject;
  policy: { allowUserPublish: boolean };
}

/** Exactly one of apiKey and files. Credentials are write-only: no answer ever returns them. */
export type AccountLogin = { apiKey: string; files?: never } | { files: Record<string, string>; apiKey?: never };

export interface AccountFields {
  id?: string;
  label?: string;
  scope?: AccountScope;
  groups?: string[];
  priority?: number;
  models?: string[];
}

export interface AccountPatch {
  label?: string;
  priority?: number;
  models?: string[];
  disabled?: boolean;
  scope?: AccountScope;
  groups?: string[];
}

export type CheckStatus = "ok" | "auth_invalid" | "uncertain" | "error" | "busy" | "disabled";

/** A model entry from a live or static catalog. Names and aliases are untrusted plain text. */
export interface CatalogModel {
  id: string;
  name?: string;
  aliases?: string[];
  /** Canonical effort scale → CLI spelling. */
  efforts?: Record<string, string>;
  /** CLI's own effort levels when reported. */
  rawEfforts?: string[];
  defaultEffort?: string;
  contextWindow?: number;
  inputTypes?: string[];
  tier?: string;
  pending?: boolean;
  restricted?: boolean;
  /** Runs for a call that names it, and for no other. */
  onlyNamed?: boolean;
  routable: boolean;
  movedAliases?: string[];
}

/** A model entry from an unverified/weak observation (diagnostic only, never used for routing). */
export interface WeakCatalogModel {
  id: string;
  name?: string;
  aliases?: string[];
  rawEfforts?: string[];
  defaultEffort?: string;
  contextWindow?: number;
  inputTypes?: string[];
}

export interface WeakModelCatalog {
  at: string;
  source: string;
  models: WeakCatalogModel[];
}

/** Stored model catalog of one account returned by GET /models and POST /accounts/{id}/discovery. */
export interface ModelCatalog {
  accountId: string;
  provider?: string;
  cli?: string;
  version?: string;
  source?: string;
  simulated?: boolean;
  available: boolean;
  stale?: boolean;
  aliasOnly?: boolean;
  liveAt?: string;
  expiresAt?: string;
  lastAttempt?: string;
  lastError?: string;
  weak?: WeakModelCatalog;
  models: CatalogModel[];
}

export interface ModelCatalogList {
  items: ModelCatalog[];
  simulated?: boolean;
}

export interface AccountsClient {
  readonly options: Readonly<ClientOptions>;
  providers(signal?: AbortSignal): Promise<Provider[]>;
  list(signal?: AbortSignal): Promise<AccountList>;
  models(signal?: AbortSignal): Promise<ModelCatalogList>;
  refreshModels(id: string, signal?: AbortSignal): Promise<ModelCatalog>;
  create(input: { profile: string } & AccountFields & AccountLogin, signal?: AbortSignal): Promise<Account>;
  update(id: string, patch: AccountPatch, signal?: AbortSignal): Promise<Account>;
  /** A re-login by import or API key; it clears a quarantine. */
  replaceCredentials(id: string, login: AccountLogin, signal?: AbortSignal): Promise<Account>;
  /** Gives the accounts priorities 10, 20, 30… in this order. All must share one provider. */
  reorder(ids: string[], signal?: AbortSignal): Promise<Account[]>;
  remove(id: string, opts?: { force?: boolean }, signal?: AbortSignal): Promise<void>;
  check(id: string, signal?: AbortSignal): Promise<CheckStatus>;
  clearCooldown(id: string, signal?: AbortSignal): Promise<Account>;
  /**
   * A single-use ticket for the host's login terminal: a new account from the fields, or a
   * re-login of `accountId`.
   */
  loginTicket(
    input: { profile: string; accountId?: string } & AccountFields,
    signal?: AbortSignal,
  ): Promise<{ ticket: string; accountId: string }>;
}

/** Creates a client for transport/accountapi mounted at `options.baseUrl`. */
export function createAccountsClient(options: ClientOptions): AccountsClient {
  const { json, empty, withBody, post, get } = makeHttp(options);
  const enc = encodeURIComponent;
  const sig = (signal?: AbortSignal) => (signal ? { signal } : {});
  return {
    options,
    providers: async (signal) => (await json<{ items: Provider[] }>("/providers", get(signal))).data.items,
    list: async (signal) => (await json<AccountList>("/accounts", get(signal))).data,
    models: async (signal) => (await json<ModelCatalogList>("/models", get(signal))).data,
    refreshModels: async (id, signal) =>
      (await json<ModelCatalog>(`/accounts/${enc(id)}/discovery`, { method: "POST", ...sig(signal) })).data,
    create: async (input, signal) => (await json<Account>("/accounts", post(input, signal))).data,
    update: async (id, patch, signal) => (await json<Account>(`/accounts/${enc(id)}`, withBody("PATCH", patch, signal))).data,
    replaceCredentials: async (id, login, signal) =>
      (await json<Account>(`/accounts/${enc(id)}/credentials`, withBody("PUT", login, signal))).data,
    reorder: async (ids, signal) => (await json<{ items: Account[] }>("/accounts/reorder", post({ ids }, signal))).data.items,
    remove: (id, opts = {}, signal) =>
      empty(`/accounts/${enc(id)}${opts.force ? "?force=1" : ""}`, { method: "DELETE", ...sig(signal) }),
    check: async (id, signal) =>
      (await json<{ status: CheckStatus }>(`/accounts/${enc(id)}/check`, { method: "POST", ...sig(signal) })).data.status,
    clearCooldown: async (id, signal) =>
      (await json<Account>(`/accounts/${enc(id)}/clear-cooldown`, { method: "POST", ...sig(signal) })).data,
    loginTicket: async (input, signal) =>
      (await json<{ ticket: string; accountId: string }>("/login/ticket", post(input, signal))).data,
  };
}
