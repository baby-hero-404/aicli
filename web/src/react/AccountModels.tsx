"use client";

import { useCallback, useEffect, useState } from "react";
import { ApiError, type Account, type AccountsClient, type ModelCatalog } from "../client";
import { describe } from "./describe";
import { cls } from "./MessageList";

const PROBE_REASONS: Record<string, string> = {
  unverified: "Not verified for this CLI version; discovery is disabled to protect the login.",
  unsupported: "This CLI does not support listing models.",
  failed: "Could not read the model list from the CLI.",
  timeout: "Model discovery timed out.",
  too_large: "The CLI response exceeded the size limit.",
  malformed: "The CLI returned an unreadable model list.",
  incomplete: "The CLI stopped before finishing the model list.",
  empty: "The CLI returned no models.",
  auth: "The login may need attention before listing models.",
  version_mismatch: "The CLI version changed during discovery.",
};

/** Human-readable explanation for a discovery error class. */
export function formatProbeReason(code?: string): string {
  if (!code) return "No model list has been collected yet.";
  return PROBE_REASONS[code] ?? `Unavailable (${code}).`;
}

export interface AccountModelsProps {
  /** Label shown in accessible names (typically the account label or ID). */
  accountName: string;
  catalog?: ModelCatalog;
  simulated?: boolean;
  canManage: boolean;
  refreshing?: boolean;
  onRefresh?: () => void;
  className?: string;
}

/**
 * Displays the discovered model catalog of one account, its availability/reason when unavailable,
 * and an optional Refresh button. All model names and metadata are rendered strictly as plain text.
 */
export function AccountModels({
  accountName,
  catalog,
  simulated = false,
  canManage,
  refreshing = false,
  onRefresh,
  className,
}: AccountModelsProps) {
  const isSimulated = simulated || Boolean(catalog?.simulated);
  const weak = catalog?.weak;
  const available = Boolean(catalog?.available);
  const reason = !catalog
    ? "No model list has been collected yet."
    : !available
      ? formatProbeReason(catalog.lastError)
      : null;

  return (
    <div className={cls("aicli-models", className)} role="group" aria-label={`Models for ${accountName}`}>
      <div className="aicli-models-head">
        <span className="aicli-models-title">Models</span>
        {isSimulated && (
          <span className="aicli-badge" data-simulated="true">
            Simulated
          </span>
        )}
        {available ? (
          <span className="aicli-badge" data-state="ok">
            {catalog?.source}
            {catalog?.stale ? " · stale" : ""}
          </span>
        ) : (
          <span className="aicli-badge" data-available="false">
            Unavailable
            {catalog?.lastError ? ` · ${catalog.lastError}` : ""}
          </span>
        )}
        {catalog?.version && <code className="aicli-models-version">{catalog.version}</code>}
        {canManage && onRefresh && (
          <button
            type="button"
            className="aicli-models-refresh"
            aria-label={`Refresh models for ${accountName}`}
            disabled={refreshing}
            onClick={onRefresh}
          >
            {refreshing ? "Refreshing…" : "Refresh models"}
          </button>
        )}
      </div>

      {isSimulated && (
        <p className="aicli-models-note">Simulated discovery data — does not query a real CLI or prove account access.</p>
      )}

      {available && catalog ? (
        catalog.models.length === 0 ? (
          <p className="aicli-models-reason">No models listed for this login.</p>
        ) : (
          <ul className="aicli-models-list">
            {catalog.models.map((m) => (
              <li key={m.id} className="aicli-model-item">
                <span className="aicli-model-name">{m.name || m.id}</span>
                {m.name && <code>{m.id}</code>}
                {m.tier && <span className="aicli-badge">{m.tier}</span>}
                {m.pending && <span className="aicli-badge">pending</span>}
                {m.restricted && <span className="aicli-badge" data-available="false">restricted</span>}
                {m.onlyNamed && <span className="aicli-badge">only when chosen</span>}
                {m.rawEfforts && m.rawEfforts.length > 0 && (
                  <span className="aicli-models-meta">efforts: {m.rawEfforts.join(", ")}</span>
                )}
                {m.defaultEffort && <span className="aicli-models-meta">default: {m.defaultEffort}</span>}
                {m.contextWindow !== undefined && m.contextWindow > 0 && (
                  <span className="aicli-models-meta">{m.contextWindow.toLocaleString()} tokens</span>
                )}
                {m.movedAliases && m.movedAliases.length > 0 && (
                  <span className="aicli-badge" data-state="cooldown">
                    alias moved: {m.movedAliases.join(", ")}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )
      ) : (
        reason && !weak && <p className="aicli-models-reason">{reason}</p>
      )}

      {weak && (
        <div className="aicli-models-weak">
          <p className="aicli-models-reason">
            {isSimulated
              ? `Simulated list (source: ${weak.source}, not live, not used for routing)`
              : `Unverified observation (source: ${weak.source}, not used for routing)`}
            {!available && catalog?.lastError ? ` · ${formatProbeReason(catalog.lastError)}` : ""}
          </p>
          {weak.models.length === 0 ? (
            <p className="aicli-models-reason">No models in observation.</p>
          ) : (
            <ul className="aicli-models-list">
              {weak.models.map((m) => (
                <li key={m.id} className="aicli-model-item">
                  <span className="aicli-model-name">{m.name || m.id}</span>
                  {m.name && <code>{m.id}</code>}
                  {m.rawEfforts && m.rawEfforts.length > 0 && (
                    <span className="aicli-models-meta">efforts: {m.rawEfforts.join(", ")}</span>
                  )}
                  {m.defaultEffort && <span className="aicli-models-meta">default: {m.defaultEffort}</span>}
                  {m.contextWindow !== undefined && m.contextWindow > 0 && (
                    <span className="aicli-models-meta">{m.contextWindow.toLocaleString()} tokens</span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

export interface ModelCatalogViewProps {
  client: AccountsClient;
  refreshKey?: number;
  className?: string;
}

/**
 * Standalone view showing the model catalog for every account the caller is allowed to use,
 * with per-account refresh for accounts the caller manages.
 */
export function ModelCatalogView({ client, refreshKey = 0, className }: ModelCatalogViewProps) {
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [catalogs, setCatalogs] = useState<Record<string, ModelCatalog>>({});
  const [simulated, setSimulated] = useState(false);
  const [loading, setLoading] = useState(true);
  const [unsupported, setUnsupported] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [refreshingId, setRefreshingId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [version, setVersion] = useState(0);

  const reload = useCallback(() => setVersion((v) => v + 1), []);

  useEffect(() => {
    const ac = new AbortController();
    Promise.all([
      client.list(ac.signal),
      client.models(ac.signal).catch((err: unknown) => {
        if (err instanceof ApiError && err.status === 501) return null;
        throw err;
      }),
    ]).then(
      ([list, modelsRes]) => {
        setAccounts(list.items);
        if (modelsRes === null) {
          setUnsupported(true);
          setCatalogs({});
          setSimulated(false);
        } else {
          setUnsupported(false);
          setSimulated(Boolean(modelsRes.simulated));
          const map: Record<string, ModelCatalog> = {};
          for (const c of modelsRes.items) map[c.accountId] = c;
          setCatalogs(map);
        }
        setError(null);
        setLoading(false);
      },
      (err: unknown) => {
        if (!ac.signal.aborted) {
          setError(describe(err));
          setLoading(false);
        }
      },
    );
    return () => ac.abort();
  }, [client, refreshKey, version]);

  async function refresh(acc: Account) {
    setRefreshingId(acc.id);
    setError(null);
    setNotice(null);
    try {
      const updated = await client.refreshModels(acc.id);
      setCatalogs((prev) => ({ ...prev, [acc.id]: updated }));
      if (updated.available) {
        setNotice(`Refreshed models for ${acc.label || acc.id} (${updated.source}).`);
      } else if (updated.weak) {
        setNotice(
          updated.simulated || simulated
            ? `Refreshed simulated model list for ${acc.label || acc.id}.`
            : `Updated observation for ${acc.label || acc.id} (not live).`,
        );
      } else {
        setNotice(`Discovery for ${acc.label || acc.id}: ${formatProbeReason(updated.lastError)}`);
      }
    } catch (err) {
      setError(describe(err));
    } finally {
      setRefreshingId(null);
    }
  }

  if (loading) {
    return (
      <section className={cls("aicli-model-catalog", className)} aria-label="Models and discovery">
        <p>Loading model catalogs…</p>
      </section>
    );
  }

  if (unsupported) {
    return (
      <section className={cls("aicli-model-catalog", className)} aria-label="Models and discovery">
        <p className="aicli-empty">Model discovery is not configured on this server.</p>
      </section>
    );
  }

  const visibleAccounts = accounts.filter((a) => catalogs[a.id] !== undefined);

  return (
    <section className={cls("aicli-model-catalog", className)} aria-label="Models and discovery">
      <div className="aicli-accounts-head">
        <div>
          <h2 className="aicli-catalog-heading">
            Models &amp; discovery{" "}
            {simulated && (
              <span className="aicli-badge" data-simulated="true">
                Simulated
              </span>
            )}
          </h2>
          <p className="aicli-models-reason">
            {simulated
              ? "Showing fixed simulated model lists. Real CLIs are never marked safe or live."
              : "Only accounts you may use appear here. Hidden models are omitted. Real CLIs currently report unverified until Phase 0 records exist."}
          </p>
        </div>
        <button type="button" onClick={reload}>
          Reload
        </button>
      </div>
      {error && (
        <p role="alert" className="aicli-error">
          {error}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
      {visibleAccounts.length === 0 ? (
        <p className="aicli-empty">No eligible accounts with model catalogs.</p>
      ) : (
        <ol className="aicli-catalog-list">
          {visibleAccounts.map((a) => {
            const name = a.label || a.id;
            const catalog = catalogs[a.id];
            return (
              <li key={a.id} className="aicli-account">
                <div className="aicli-account-main">
                  <strong>{name}</strong>
                  {a.label && <code>{a.id}</code>}
                  {a.provider && <span className="aicli-badge">{a.provider}</span>}
                  {a.scope && (
                    <span className="aicli-badge">
                      {a.scope === "group" ? `Group ${(a.groups ?? []).join(", ")}` : a.scope === "global" ? "Everyone" : "Private"}
                    </span>
                  )}
                </div>
                <AccountModels
                  accountName={name}
                  {...(catalog ? { catalog } : {})}
                  simulated={simulated || Boolean(catalog?.simulated)}
                  canManage={a.canManage && a.state !== "corrupt"}
                  refreshing={refreshingId === a.id}
                  onRefresh={() => void refresh(a)}
                />
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

