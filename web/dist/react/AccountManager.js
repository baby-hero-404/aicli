"use client";
import { ApiError } from "../client/types.js";
import { describe } from "./describe.js";
import { cls } from "./MessageList.js";
import { AccountModels, formatProbeReason } from "./AccountModels.js";
import { useCallback, useEffect, useMemo, useState } from "react";
import { Fragment, jsx, jsxs } from "react/jsx-runtime";
// src/react/AccountManager.tsx
const TAB_LABELS = {
	mine: "My accounts",
	groups: "Groups",
	global: "Global pool",
	others: "Other users"
};
const STATE_LABELS = {
	ok: "Ready",
	busy: "In use",
	cooldown: "Cooling down",
	auth_invalid: "Sign-in needed",
	uncertain: "Sign-in needed (a run was cut off)",
	disabled: "Disabled",
	corrupt: "Unreadable"
};
function tabOf(a) {
	if (a.mine) return "mine";
	if (a.scope === "group") return "groups";
	if (a.scope === "global") return "global";
	return "others";
}
function byPriority(a, b) {
	return a.priority - b.priority || a.id.localeCompare(b.id);
}
/** "1 h 5 min", "3 min 20 s", "12 s". */
function formatRemaining(ms) {
	const s = Math.max(0, Math.ceil(ms / 1e3));
	const h = Math.floor(s / 3600);
	const m = Math.floor(s % 3600 / 60);
	if (h > 0) return `${h} h ${m} min`;
	if (m > 0) return `${m} min ${s % 60} s`;
	return `${s} s`;
}
/** The access choices a subject may give an account. */
function scopeChoices(list, account) {
	const canPublish = list.subject.isAdmin || list.policy.allowUserPublish;
	const out = [{
		value: "private",
		label: "Private"
	}];
	if (!canPublish) return out;
	const groups = new Set(list.subject.groups);
	if (list.subject.isAdmin) for (const g of account?.groups ?? []) groups.add(g);
	for (const g of groups) out.push({
		value: "group:" + g,
		label: "Group " + g
	});
	out.push({
		value: "global",
		label: "Everyone"
	});
	return out;
}
function scopeValue(a) {
	if (a.scope === "group") return "group:" + (a.groups?.[0] ?? "");
	return a.scope ?? "global";
}
function parseScope(v) {
	if (v.startsWith("group:")) return {
		scope: "group",
		groups: [v.slice(6)]
	};
	return { scope: v };
}
/**
* Lists the accounts the caller may see, by tab (their own, group, global, and for an
* administrator other users' private ones) and by provider, with their state and the actions
* the caller is allowed: reorder, check, re-login, clear cooldown, enable or disable, change
* access, restrict models, delete, and add an account.
*/
function AccountManager({ client, onStartLogin, refreshKey = 0, hide = [], className }) {
	const showCatalog = !hide.includes("catalog");
	const showLogin = !hide.includes("login");
	const [list, setList] = useState(null);
	const [providers, setProviders] = useState([]);
	const [catalogs, setCatalogs] = useState({});
	const [discoveryEnabled, setDiscoveryEnabled] = useState(false);
	const [discoverySimulated, setDiscoverySimulated] = useState(false);
	const [refreshingModels, setRefreshingModels] = useState(null);
	const [tab, setTab] = useState("mine");
	const [error, setError] = useState(null);
	const [notice, setNotice] = useState(null);
	const [busy, setBusy] = useState(null);
	const [form, setForm] = useState(null);
	const [confirmDelete, setConfirmDelete] = useState(null);
	const [now, setNow] = useState(() => Date.now());
	const [version, setVersion] = useState(0);
	const reload = useCallback(() => setVersion((v) => v + 1), []);
	useEffect(() => {
		const ac = new AbortController();
		Promise.all([
			client.list(ac.signal),
			client.providers(ac.signal),
			showCatalog ? client.models(ac.signal).catch((err) => {
				if (err instanceof ApiError && err.status === 501) return null;
				throw err;
			}) : null
		]).then(([l, p, m]) => {
			setList(l);
			setProviders(p);
			if (m) {
				setDiscoveryEnabled(true);
				setDiscoverySimulated(Boolean(m.simulated));
				const map = {};
				for (const c of m.items) map[c.accountId] = c;
				setCatalogs(map);
			} else {
				setDiscoveryEnabled(false);
				setDiscoverySimulated(false);
				setCatalogs({});
			}
		}, (err) => {
			if (!ac.signal.aborted) setError(describe(err));
		});
		return () => ac.abort();
	}, [
		client,
		refreshKey,
		version,
		showCatalog
	]);
	const cooling = list?.items.some((a) => a.cooldownUntil || a.modelCooldowns || a.groupCooldowns) ?? false;
	useEffect(() => {
		if (!cooling) return;
		const id = setInterval(() => setNow(Date.now()), 1e3);
		return () => clearInterval(id);
	}, [cooling]);
	const tabs = useMemo(() => {
		const t = [
			"mine",
			"groups",
			"global"
		];
		if (list?.subject.isAdmin) t.push("others");
		return t;
	}, [list]);
	if (!showLogin && form !== null) setForm(null);
	async function act(id, what, fn) {
		setBusy(id);
		setError(null);
		setNotice(null);
		try {
			const res = await fn();
			if (typeof res === "string") setNotice(`${what}: ${res}`);
			reload();
		} catch (err) {
			setError(describe(err));
		} finally {
			setBusy(null);
		}
	}
	async function refreshAccountModels(a) {
		const name = a.label || a.id;
		setRefreshingModels(a.id);
		setError(null);
		setNotice(null);
		try {
			const updated = await client.refreshModels(a.id);
			setCatalogs((prev) => ({
				...prev,
				[a.id]: updated
			}));
			if (updated.available) setNotice(`Models ${name}: ${updated.source}`);
			else if (updated.weak) setNotice(`Models ${name}: ${updated.simulated || discoverySimulated ? "simulated" : "unverified"} observation`);
			else setNotice(`Models ${name}: ${formatProbeReason(updated.lastError)}`);
		} catch (err) {
			setError(describe(err));
		} finally {
			setRefreshingModels(null);
		}
	}
	async function move(group, index, delta) {
		const ids = group.map((a) => a.id);
		const [moved] = ids.splice(index, 1);
		ids.splice(index + delta, 0, moved);
		await act(group[index].id, "Reorder", () => client.reorder(ids));
	}
	if (!list) return /* @__PURE__ */ jsx("section", {
		className: cls("aicli-accounts", className),
		"aria-label": "Accounts",
		children: error ? /* @__PURE__ */ jsx("p", {
			role: "alert",
			className: "aicli-error",
			children: error
		}) : /* @__PURE__ */ jsx("p", { children: "Loading accounts…" })
	});
	const providerLabel = (id) => providers.find((p) => p.provider === id)?.label ?? id ?? "unknown";
	const shown = list.items.filter((a) => tabOf(a) === tab);
	const byProvider = /* @__PURE__ */ new Map();
	for (const a of [...shown].sort(byPriority)) {
		const key = a.provider ?? "";
		byProvider.set(key, [...byProvider.get(key) ?? [], a]);
	}
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-accounts", className),
		"aria-label": "Accounts",
		children: [
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-accounts-head",
				children: [/* @__PURE__ */ jsx("div", {
					role: "tablist",
					"aria-label": "Account groups",
					children: tabs.map((t) => /* @__PURE__ */ jsxs("button", {
						type: "button",
						role: "tab",
						id: `aicli-tab-${t}`,
						"aria-selected": t === tab,
						"aria-controls": "aicli-accounts-panel",
						onKeyDown: (e) => {
							const i = tabs.indexOf(t);
							let target;
							if (e.key === "ArrowLeft") target = (i + tabs.length - 1) % tabs.length;
							else if (e.key === "ArrowRight") target = (i + 1) % tabs.length;
							else if (e.key === "Home") target = 0;
							else if (e.key === "End") target = tabs.length - 1;
							else return;
							e.preventDefault();
							setTab(tabs[target]);
							e.currentTarget.parentElement?.querySelectorAll("button")[target]?.focus();
						},
						tabIndex: tab === t ? 0 : -1,
						onClick: () => setTab(t),
						children: [
							TAB_LABELS[t],
							" (",
							list.items.filter((a) => tabOf(a) === t).length,
							")"
						]
					}, t))
				}), showLogin && /* @__PURE__ */ jsx("button", {
					type: "button",
					onClick: () => setForm({}),
					children: "Add account"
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
			showLogin && form && /* @__PURE__ */ jsx(AccountForm, {
				client,
				list,
				providers,
				...form.account ? { account: form.account } : {},
				...onStartLogin ? { onStartLogin } : {},
				onDone: (message) => {
					setForm(null);
					if (message) setNotice(message);
					reload();
				},
				onCancel: () => setForm(null)
			}, form.account?.id ?? "new"),
			/* @__PURE__ */ jsxs("div", {
				role: "tabpanel",
				id: "aicli-accounts-panel",
				"aria-labelledby": `aicli-tab-${tab}`,
				children: [byProvider.size === 0 && /* @__PURE__ */ jsx("p", {
					className: "aicli-empty",
					children: "No accounts here."
				}), [...byProvider.entries()].map(([provider, accounts]) => {
					const movable = accounts.filter((a) => a.canManage);
					const prov = providers.find((p) => p.provider === provider);
					return /* @__PURE__ */ jsxs("section", {
						"aria-label": providerLabel(provider),
						className: "aicli-accounts-provider",
						children: [/* @__PURE__ */ jsx("h2", { children: providerLabel(provider) }), /* @__PURE__ */ jsx("ol", { children: accounts.map((a) => {
							const name = a.label || a.id;
							const mi = movable.indexOf(a);
							const disabled = busy !== null;
							const until = a.cooldownUntil ? Date.parse(a.cooldownUntil) - now : 0;
							return /* @__PURE__ */ jsxs("li", {
								className: cls("aicli-account", "aicli-state-" + a.state),
								children: [
									/* @__PURE__ */ jsxs("div", {
										className: "aicli-account-main",
										children: [
											/* @__PURE__ */ jsx("strong", { children: name }),
											a.label && /* @__PURE__ */ jsx("code", { children: a.id }),
											/* @__PURE__ */ jsxs("span", {
												className: "aicli-badge",
												"data-state": a.state,
												children: [STATE_LABELS[a.state], a.state === "cooldown" && until > 0 && ` · ${formatRemaining(until)}`]
											}),
											a.scope && /* @__PURE__ */ jsx("span", {
												className: "aicli-badge",
												children: a.scope === "group" ? `Group ${(a.groups ?? []).join(", ")}` : a.scope === "global" ? "Everyone" : "Private"
											}),
											a.owner && !a.mine && /* @__PURE__ */ jsxs("span", {
												className: "aicli-badge",
												children: ["Owner ", a.owner]
											}),
											a.models && a.models.length > 0 && /* @__PURE__ */ jsxs("span", {
												className: "aicli-badge",
												children: ["Models ", a.models.join(", ")]
											}),
											Object.entries(a.modelCooldowns ?? {}).map(([m, t]) => /* @__PURE__ */ jsxs("span", {
												className: "aicli-badge",
												"data-state": "cooldown",
												children: [
													m,
													" cooling · ",
													formatRemaining(Date.parse(t) - now)
												]
											}, m)),
											Object.entries(a.groupCooldowns ?? {}).map(([g, t]) => /* @__PURE__ */ jsxs("span", {
												className: "aicli-badge",
												"data-state": "cooldown",
												children: [
													g,
													" models cooling · ",
													formatRemaining(Date.parse(t) - now)
												]
											}, g))
										]
									}),
									a.canManage && a.state !== "corrupt" && /* @__PURE__ */ jsxs("div", {
										className: "aicli-account-actions",
										role: "group",
										"aria-label": `Actions for ${name}`,
										children: [
											/* @__PURE__ */ jsx("button", {
												type: "button",
												"aria-label": `Move ${name} up`,
												disabled: disabled || mi <= 0,
												onClick: () => void move(movable, mi, -1),
												children: "↑"
											}),
											/* @__PURE__ */ jsx("button", {
												type: "button",
												"aria-label": `Move ${name} down`,
												disabled: disabled || mi < 0 || mi >= movable.length - 1,
												onClick: () => void move(movable, mi, 1),
												children: "↓"
											}),
											!hide.includes("check") && /* @__PURE__ */ jsx("button", {
												type: "button",
												disabled,
												onClick: () => void act(a.id, `Check ${name}`, () => client.check(a.id)),
												children: "Check"
											}),
											showLogin && /* @__PURE__ */ jsx("button", {
												type: "button",
												disabled,
												onClick: () => setForm({ account: a }),
												children: "Re-login"
											}),
											(a.cooldownUntil || a.modelCooldowns || a.groupCooldowns) && /* @__PURE__ */ jsx("button", {
												type: "button",
												disabled,
												onClick: () => void act(a.id, "Clear cooldown", () => client.clearCooldown(a.id)),
												children: "Clear cooldown"
											}),
											/* @__PURE__ */ jsx("button", {
												type: "button",
												disabled,
												onClick: () => void act(a.id, a.state === "disabled" ? "Enable" : "Disable", () => client.update(a.id, { disabled: a.state !== "disabled" })),
												children: a.state === "disabled" ? "Enable" : "Disable"
											}),
											scopeChoices(list, a).length > 1 && /* @__PURE__ */ jsx("select", {
												"aria-label": `Access of ${name}`,
												value: scopeValue(a),
												disabled,
												onChange: (e) => void act(a.id, "Access", () => client.update(a.id, parseScope(e.target.value))),
												children: scopeChoices(list, a).map((c) => /* @__PURE__ */ jsx("option", {
													value: c.value,
													children: c.label
												}, c.value))
											}),
											prov && prov.models.length > 0 && /* @__PURE__ */ jsxs("details", { children: [/* @__PURE__ */ jsx("summary", { children: "Models" }), /* @__PURE__ */ jsxs("fieldset", { children: [/* @__PURE__ */ jsxs("legend", { children: [
												"Models ",
												name,
												" may serve (none: any)"
											] }), prov.models.map((m) => /* @__PURE__ */ jsxs("label", { children: [/* @__PURE__ */ jsx("input", {
												type: "checkbox",
												checked: a.models?.includes(m) ?? false,
												disabled,
												onChange: (e) => {
													const next = new Set(a.models ?? []);
													if (e.target.checked) next.add(m);
													else next.delete(m);
													act(a.id, "Models", () => client.update(a.id, { models: [...next] }));
												}
											}), m] }, m))] })] }),
											confirmDelete === a.id ? /* @__PURE__ */ jsxs(Fragment, { children: [/* @__PURE__ */ jsx("button", {
												type: "button",
												className: "aicli-danger",
												disabled,
												onClick: () => {
													setConfirmDelete(null);
													act(a.id, "Delete", () => client.remove(a.id));
												},
												children: "Confirm delete"
											}), /* @__PURE__ */ jsx("button", {
												type: "button",
												onClick: () => setConfirmDelete(null),
												children: "Keep"
											})] }) : /* @__PURE__ */ jsx("button", {
												type: "button",
												disabled,
												onClick: () => setConfirmDelete(a.id),
												children: "Delete"
											})
										]
									}),
									a.state === "corrupt" && a.canManage && /* @__PURE__ */ jsx("button", {
										type: "button",
										disabled: busy !== null,
										onClick: () => void act(a.id, "Delete", () => client.remove(a.id, { force: true })),
										children: "Remove unreadable record"
									}),
									showCatalog && discoveryEnabled && a.state !== "corrupt" && (catalogs[a.id] !== void 0 || a.canManage) && /* @__PURE__ */ jsx(AccountModels, {
										accountName: name,
										...catalogs[a.id] ? { catalog: catalogs[a.id] } : {},
										simulated: discoverySimulated || Boolean(catalogs[a.id]?.simulated),
										canManage: a.canManage,
										refreshing: refreshingModels === a.id,
										onRefresh: () => void refreshAccountModels(a)
									})
								]
							}, a.id);
						}) })]
					}, provider);
				})]
			})
		]
	});
}
const METHOD_LABELS = {
	pty: "Sign in in a terminal",
	import: "Paste login file",
	apiKey: "API key"
};
/** Adds an account, or re-logs one, with the methods its provider offers. */
function AccountForm({ client, list, providers, account, onStartLogin, onDone, onCancel }) {
	const [providerId, setProviderId] = useState(account?.provider ?? providers[0]?.provider ?? "");
	const provider = providers.find((p) => p.provider === providerId);
	const methods = [
		"pty",
		"import",
		"apiKey"
	].filter((m) => provider?.methods[m] && (m !== "pty" || onStartLogin));
	const [method, setMethod] = useState("");
	const activeMethod = methods.includes(method) ? method : methods[0];
	const [label, setLabel] = useState("");
	const [id, setId] = useState("");
	const [scope, setScope] = useState("private");
	const [models, setModels] = useState([]);
	const [apiKey, setApiKey] = useState("");
	const [files, setFiles] = useState({});
	const [error, setError] = useState(null);
	const [sending, setSending] = useState(false);
	const title = account ? `Re-login ${account.label || account.id}` : "Add account";
	const profile = account?.profile ?? provider?.profiles[0] ?? "";
	async function submit(e) {
		e.preventDefault();
		if (!provider || !activeMethod) return;
		setSending(true);
		setError(null);
		try {
			const fields = {
				...label ? { label } : {},
				...id ? { id } : {},
				...parseScope(scope),
				...models.length ? { models } : {}
			};
			if (activeMethod === "pty") {
				const t = await client.loginTicket(account ? {
					profile,
					accountId: account.id
				} : {
					profile,
					...fields
				});
				onStartLogin?.({
					...t,
					profile,
					provider
				});
				onDone();
				return;
			}
			const login = activeMethod === "apiKey" ? { apiKey } : { files: Object.fromEntries(Object.entries(files).filter(([, v]) => v.trim() !== "")) };
			if (account) {
				await client.replaceCredentials(account.id, login);
				onDone(`Signed in again: ${account.label || account.id}`);
			} else {
				const created = await client.create({
					profile,
					...fields,
					...login
				});
				onDone(`Added ${created.label || created.id}`);
			}
		} catch (err) {
			setError(describe(err));
		} finally {
			setSending(false);
		}
	}
	return /* @__PURE__ */ jsxs("form", {
		className: "aicli-account-form",
		"aria-label": title,
		onSubmit: (e) => void submit(e),
		children: [
			/* @__PURE__ */ jsx("h2", { children: title }),
			!account && /* @__PURE__ */ jsxs("label", { children: ["Provider", /* @__PURE__ */ jsx("select", {
				value: providerId,
				onChange: (e) => setProviderId(e.target.value),
				children: providers.map((p) => /* @__PURE__ */ jsx("option", {
					value: p.provider,
					children: p.label
				}, p.provider))
			})] }),
			methods.length === 0 ? /* @__PURE__ */ jsx("p", { children: "This provider offers no sign-in method here." }) : /* @__PURE__ */ jsxs("fieldset", { children: [/* @__PURE__ */ jsx("legend", { children: "Sign-in method" }), methods.map((m) => /* @__PURE__ */ jsxs("label", { children: [/* @__PURE__ */ jsx("input", {
				type: "radio",
				name: "aicli-method",
				value: m,
				checked: m === activeMethod,
				onChange: () => setMethod(m)
			}), METHOD_LABELS[m]] }, m))] }),
			!account && /* @__PURE__ */ jsxs(Fragment, { children: [
				/* @__PURE__ */ jsxs("label", { children: ["Name", /* @__PURE__ */ jsx("input", {
					value: label,
					maxLength: 64,
					onChange: (e) => setLabel(e.target.value)
				})] }),
				/* @__PURE__ */ jsxs("label", { children: ["ID (optional)", /* @__PURE__ */ jsx("input", {
					value: id,
					maxLength: 64,
					pattern: "[A-Za-z0-9][A-Za-z0-9._\\-]*",
					onChange: (e) => setId(e.target.value)
				})] }),
				scopeChoices(list).length > 1 && /* @__PURE__ */ jsxs("label", { children: ["Who may use it", /* @__PURE__ */ jsx("select", {
					value: scope,
					onChange: (e) => setScope(e.target.value),
					children: scopeChoices(list).map((c) => /* @__PURE__ */ jsx("option", {
						value: c.value,
						children: c.label
					}, c.value))
				})] }),
				provider && provider.models.length > 0 && /* @__PURE__ */ jsxs("fieldset", { children: [/* @__PURE__ */ jsx("legend", { children: "Models it may serve (none: any)" }), provider.models.map((m) => /* @__PURE__ */ jsxs("label", { children: [/* @__PURE__ */ jsx("input", {
					type: "checkbox",
					checked: models.includes(m),
					onChange: (e) => setModels((prev) => e.target.checked ? [...prev, m] : prev.filter((x) => x !== m))
				}), m] }, m))] })
			] }),
			activeMethod === "apiKey" && /* @__PURE__ */ jsxs("label", { children: ["API key", /* @__PURE__ */ jsx("input", {
				type: "password",
				autoComplete: "off",
				required: true,
				value: apiKey,
				onChange: (e) => setApiKey(e.target.value)
			})] }),
			activeMethod === "import" && provider?.credentialFiles.map((f) => /* @__PURE__ */ jsxs("label", { children: [
				"Content of ~/",
				f,
				/* @__PURE__ */ jsx("textarea", {
					spellCheck: false,
					autoComplete: "off",
					value: files[f] ?? "",
					onChange: (e) => setFiles((prev) => ({
						...prev,
						[f]: e.target.value
					}))
				})
			] }, f)),
			activeMethod === "pty" && /* @__PURE__ */ jsx("p", { children: "A terminal opens in a sandbox. Sign in there, then type exit to save the login." }),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-account-form-actions",
				children: [/* @__PURE__ */ jsx("button", {
					type: "submit",
					disabled: sending || !activeMethod,
					children: activeMethod === "pty" ? "Open terminal" : "Save"
				}), /* @__PURE__ */ jsx("button", {
					type: "button",
					onClick: onCancel,
					children: "Cancel"
				})]
			})
		]
	});
}
export { AccountManager, formatRemaining };
