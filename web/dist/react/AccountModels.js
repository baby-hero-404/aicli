"use client";
import { ApiError } from "../client/types.js";
import { describe } from "./describe.js";
import { cls } from "./MessageList.js";
import { useCallback, useEffect, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/AccountModels.tsx
const PROBE_REASONS = {
	unverified: "Not verified for this CLI version; discovery is disabled to protect the login.",
	unsupported: "This CLI does not support listing models.",
	failed: "Could not read the model list from the CLI.",
	timeout: "Model discovery timed out.",
	too_large: "The CLI response exceeded the size limit.",
	malformed: "The CLI returned an unreadable model list.",
	incomplete: "The CLI stopped before finishing the model list.",
	empty: "The CLI returned no models.",
	auth: "The login may need attention before listing models.",
	version_mismatch: "The CLI version changed during discovery."
};
/** Human-readable explanation for a discovery error class. */
function formatProbeReason(code) {
	if (!code) return "No model list has been collected yet.";
	return PROBE_REASONS[code] ?? `Unavailable (${code}).`;
}
/**
* Displays the discovered model catalog of one account, its availability/reason when unavailable,
* and an optional Refresh button. All model names and metadata are rendered strictly as plain text.
*/
function AccountModels({ accountName, catalog, simulated = false, canManage, refreshing = false, onRefresh, className }) {
	const isSimulated = simulated || Boolean(catalog?.simulated);
	const weak = catalog?.weak;
	const available = Boolean(catalog?.available);
	const reason = !catalog ? "No model list has been collected yet." : !available ? formatProbeReason(catalog.lastError) : null;
	return /* @__PURE__ */ jsxs("div", {
		className: cls("aicli-models", className),
		role: "group",
		"aria-label": `Models for ${accountName}`,
		children: [
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-models-head",
				children: [
					/* @__PURE__ */ jsx("span", {
						className: "aicli-models-title",
						children: "Models"
					}),
					isSimulated && /* @__PURE__ */ jsx("span", {
						className: "aicli-badge",
						"data-simulated": "true",
						children: "Simulated"
					}),
					available ? /* @__PURE__ */ jsxs("span", {
						className: "aicli-badge",
						"data-state": "ok",
						children: [catalog?.source, catalog?.stale ? " · stale" : ""]
					}) : /* @__PURE__ */ jsxs("span", {
						className: "aicli-badge",
						"data-available": "false",
						children: ["Unavailable", catalog?.lastError ? ` · ${catalog.lastError}` : ""]
					}),
					catalog?.version && /* @__PURE__ */ jsx("code", {
						className: "aicli-models-version",
						children: catalog.version
					}),
					canManage && onRefresh && /* @__PURE__ */ jsx("button", {
						type: "button",
						className: "aicli-models-refresh",
						"aria-label": `Refresh models for ${accountName}`,
						disabled: refreshing,
						onClick: onRefresh,
						children: refreshing ? "Refreshing…" : "Refresh models"
					})
				]
			}),
			isSimulated && /* @__PURE__ */ jsx("p", {
				className: "aicli-models-note",
				children: "Simulated discovery data — does not query a real CLI or prove account access."
			}),
			available && catalog ? catalog.models.length === 0 ? /* @__PURE__ */ jsx("p", {
				className: "aicli-models-reason",
				children: "No models listed for this login."
			}) : /* @__PURE__ */ jsx("ul", {
				className: "aicli-models-list",
				children: catalog.models.map((m) => /* @__PURE__ */ jsxs("li", {
					className: "aicli-model-item",
					children: [
						/* @__PURE__ */ jsx("span", {
							className: "aicli-model-name",
							children: m.name || m.id
						}),
						m.name && /* @__PURE__ */ jsx("code", { children: m.id }),
						m.tier && /* @__PURE__ */ jsx("span", {
							className: "aicli-badge",
							children: m.tier
						}),
						m.pending && /* @__PURE__ */ jsx("span", {
							className: "aicli-badge",
							children: "pending"
						}),
						m.restricted && /* @__PURE__ */ jsx("span", {
							className: "aicli-badge",
							"data-available": "false",
							children: "restricted"
						}),
						m.onlyNamed && /* @__PURE__ */ jsx("span", {
							className: "aicli-badge",
							children: "only when chosen"
						}),
						m.rawEfforts && m.rawEfforts.length > 0 && /* @__PURE__ */ jsxs("span", {
							className: "aicli-models-meta",
							children: ["efforts: ", m.rawEfforts.join(", ")]
						}),
						m.defaultEffort && /* @__PURE__ */ jsxs("span", {
							className: "aicli-models-meta",
							children: ["default: ", m.defaultEffort]
						}),
						m.contextWindow !== void 0 && m.contextWindow > 0 && /* @__PURE__ */ jsxs("span", {
							className: "aicli-models-meta",
							children: [m.contextWindow.toLocaleString(), " tokens"]
						}),
						m.movedAliases && m.movedAliases.length > 0 && /* @__PURE__ */ jsxs("span", {
							className: "aicli-badge",
							"data-state": "cooldown",
							children: ["alias moved: ", m.movedAliases.join(", ")]
						})
					]
				}, m.id))
			}) : reason && !weak && /* @__PURE__ */ jsx("p", {
				className: "aicli-models-reason",
				children: reason
			}),
			weak && /* @__PURE__ */ jsxs("div", {
				className: "aicli-models-weak",
				children: [/* @__PURE__ */ jsxs("p", {
					className: "aicli-models-reason",
					children: [isSimulated ? `Simulated list (source: ${weak.source}, not live, not used for routing)` : `Unverified observation (source: ${weak.source}, not used for routing)`, !available && catalog?.lastError ? ` · ${formatProbeReason(catalog.lastError)}` : ""]
				}), weak.models.length === 0 ? /* @__PURE__ */ jsx("p", {
					className: "aicli-models-reason",
					children: "No models in observation."
				}) : /* @__PURE__ */ jsx("ul", {
					className: "aicli-models-list",
					children: weak.models.map((m) => /* @__PURE__ */ jsxs("li", {
						className: "aicli-model-item",
						children: [
							/* @__PURE__ */ jsx("span", {
								className: "aicli-model-name",
								children: m.name || m.id
							}),
							m.name && /* @__PURE__ */ jsx("code", { children: m.id }),
							m.rawEfforts && m.rawEfforts.length > 0 && /* @__PURE__ */ jsxs("span", {
								className: "aicli-models-meta",
								children: ["efforts: ", m.rawEfforts.join(", ")]
							}),
							m.defaultEffort && /* @__PURE__ */ jsxs("span", {
								className: "aicli-models-meta",
								children: ["default: ", m.defaultEffort]
							}),
							m.contextWindow !== void 0 && m.contextWindow > 0 && /* @__PURE__ */ jsxs("span", {
								className: "aicli-models-meta",
								children: [m.contextWindow.toLocaleString(), " tokens"]
							})
						]
					}, m.id))
				})]
			})
		]
	});
}
/**
* Standalone view showing the model catalog for every account the caller is allowed to use,
* with per-account refresh for accounts the caller manages.
*/
function ModelCatalogView({ client, refreshKey = 0, className }) {
	const [accounts, setAccounts] = useState([]);
	const [catalogs, setCatalogs] = useState({});
	const [simulated, setSimulated] = useState(false);
	const [loading, setLoading] = useState(true);
	const [unsupported, setUnsupported] = useState(false);
	const [error, setError] = useState(null);
	const [refreshingId, setRefreshingId] = useState(null);
	const [notice, setNotice] = useState(null);
	const [version, setVersion] = useState(0);
	const reload = useCallback(() => setVersion((v) => v + 1), []);
	useEffect(() => {
		const ac = new AbortController();
		Promise.all([client.list(ac.signal), client.models(ac.signal).catch((err) => {
			if (err instanceof ApiError && err.status === 501) return null;
			throw err;
		})]).then(([list, modelsRes]) => {
			setAccounts(list.items);
			if (modelsRes === null) {
				setUnsupported(true);
				setCatalogs({});
				setSimulated(false);
			} else {
				setUnsupported(false);
				setSimulated(Boolean(modelsRes.simulated));
				const map = {};
				for (const c of modelsRes.items) map[c.accountId] = c;
				setCatalogs(map);
			}
			setError(null);
			setLoading(false);
		}, (err) => {
			if (!ac.signal.aborted) {
				setError(describe(err));
				setLoading(false);
			}
		});
		return () => ac.abort();
	}, [
		client,
		refreshKey,
		version
	]);
	async function refresh(acc) {
		setRefreshingId(acc.id);
		setError(null);
		setNotice(null);
		try {
			const updated = await client.refreshModels(acc.id);
			setCatalogs((prev) => ({
				...prev,
				[acc.id]: updated
			}));
			if (updated.available) setNotice(`Refreshed models for ${acc.label || acc.id} (${updated.source}).`);
			else if (updated.weak) setNotice(updated.simulated || simulated ? `Refreshed simulated model list for ${acc.label || acc.id}.` : `Updated observation for ${acc.label || acc.id} (not live).`);
			else setNotice(`Discovery for ${acc.label || acc.id}: ${formatProbeReason(updated.lastError)}`);
		} catch (err) {
			setError(describe(err));
		} finally {
			setRefreshingId(null);
		}
	}
	if (loading) return /* @__PURE__ */ jsx("section", {
		className: cls("aicli-model-catalog", className),
		"aria-label": "Models and discovery",
		children: /* @__PURE__ */ jsx("p", { children: "Loading model catalogs…" })
	});
	if (unsupported) return /* @__PURE__ */ jsx("section", {
		className: cls("aicli-model-catalog", className),
		"aria-label": "Models and discovery",
		children: /* @__PURE__ */ jsx("p", {
			className: "aicli-empty",
			children: "Model discovery is not configured on this server."
		})
	});
	const visibleAccounts = accounts.filter((a) => catalogs[a.id] !== void 0);
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-model-catalog", className),
		"aria-label": "Models and discovery",
		children: [
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-accounts-head",
				children: [/* @__PURE__ */ jsxs("div", { children: [/* @__PURE__ */ jsxs("h2", {
					className: "aicli-catalog-heading",
					children: [
						"Models & discovery",
						" ",
						simulated && /* @__PURE__ */ jsx("span", {
							className: "aicli-badge",
							"data-simulated": "true",
							children: "Simulated"
						})
					]
				}), /* @__PURE__ */ jsx("p", {
					className: "aicli-models-reason",
					children: simulated ? "Showing fixed simulated model lists. Real CLIs are never marked safe or live." : "Only accounts you may use appear here. Hidden models are omitted. Real CLIs currently report unverified until Phase 0 records exist."
				})] }), /* @__PURE__ */ jsx("button", {
					type: "button",
					onClick: reload,
					children: "Reload"
				})]
			}),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			notice && /* @__PURE__ */ jsx("p", {
				role: "status",
				children: notice
			}),
			visibleAccounts.length === 0 ? /* @__PURE__ */ jsx("p", {
				className: "aicli-empty",
				children: "No eligible accounts with model catalogs."
			}) : /* @__PURE__ */ jsx("ol", {
				className: "aicli-catalog-list",
				children: visibleAccounts.map((a) => {
					const name = a.label || a.id;
					const catalog = catalogs[a.id];
					return /* @__PURE__ */ jsxs("li", {
						className: "aicli-account",
						children: [/* @__PURE__ */ jsxs("div", {
							className: "aicli-account-main",
							children: [
								/* @__PURE__ */ jsx("strong", { children: name }),
								a.label && /* @__PURE__ */ jsx("code", { children: a.id }),
								a.provider && /* @__PURE__ */ jsx("span", {
									className: "aicli-badge",
									children: a.provider
								}),
								a.scope && /* @__PURE__ */ jsx("span", {
									className: "aicli-badge",
									children: a.scope === "group" ? `Group ${(a.groups ?? []).join(", ")}` : a.scope === "global" ? "Everyone" : "Private"
								})
							]
						}), /* @__PURE__ */ jsx(AccountModels, {
							accountName: name,
							...catalog ? { catalog } : {},
							simulated: simulated || Boolean(catalog?.simulated),
							canManage: a.canManage && a.state !== "corrupt",
							refreshing: refreshingId === a.id,
							onRefresh: () => void refresh(a)
						})]
					}, a.id);
				})
			})
		]
	});
}
export { AccountModels, ModelCatalogView, formatProbeReason };
