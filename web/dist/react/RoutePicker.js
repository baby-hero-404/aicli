"use client";
import { selectKeys } from "../client/routing.js";
import { failureMessage } from "./model.js";
import { describe } from "./describe.js";
import { cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { useCallback, useEffect, useId, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/RoutePicker.tsx
/** Loads what the user may choose, again shortly before the keys expire, and whenever `reload` is called. */
function useChoices(use, enabled = true) {
	const client = useClient();
	const [catalog, setCatalog] = useState();
	const { list, error } = catalog?.use === use ? catalog : {};
	const [version, setVersion] = useState(0);
	const reload = useCallback(() => setVersion((v) => v + 1), []);
	useEffect(() => {
		if (!enabled) return;
		const ac = new AbortController();
		let timer;
		client.choices(use, ac.signal).then((next) => {
			if (ac.signal.aborted) return;
			setCatalog({
				use,
				list: next
			});
			const left = Date.parse(next.expiresAt) - Date.now() - 6e4;
			if (Number.isFinite(left)) timer = setTimeout(reload, Math.max(left, 6e4));
		}, (err) => {
			if (ac.signal.aborted) return;
			setCatalog({
				use,
				error: describe(err)
			});
		});
		return () => {
			ac.abort();
			clearTimeout(timer);
		};
	}, [
		client,
		use,
		enabled,
		version,
		reload
	]);
	return {
		reload,
		resolve: useCallback((choice) => selectKeys(list, choice), [list]),
		...list ? { list } : {},
		...error ? { error } : {}
	};
}
/** What to tell the user when `resolve` names missing parts. */
function missingMessage(choices, missing) {
	const what = missing.join(", ");
	return choices.list ? `Not available any more: ${what}. Choose again.` : `The models are not loaded, so your choice (${what}) cannot be used now. Reload them and try again.`;
}
const AUTO = "";
const FALLBACK_LABELS = {
	tier: "Lower quality when quota runs out",
	effort: "Less reasoning effort"
};
function ChoiceStatus({ choices: { error, reload }, className }) {
	if (error) return /* @__PURE__ */ jsxs("div", {
		className: cls("aicli-picker", className),
		children: [/* @__PURE__ */ jsx("p", {
			role: "alert",
			className: "aicli-error",
			children: error
		}), /* @__PURE__ */ jsx("button", {
			type: "button",
			onClick: reload,
			children: "Reload models"
		})]
	});
	return /* @__PURE__ */ jsx("p", {
		role: "status",
		className: cls("aicli-picker", className),
		children: "Loading models…"
	});
}
/**
* Selects for quality, provider, model and effort. Each starts on Auto, which leaves the choice to the
* settings. It only filters what the server offers: whether choices go together is the server's to say.
*/
function RoutePicker({ choices, value, onChange, provider, hide = [], exclude = [], disabled = false, className, legend = "Model choice" }) {
	const id = useId();
	const { list } = choices;
	if (!list) return /* @__PURE__ */ jsx(ChoiceStatus, {
		choices,
		className
	});
	const providers = list.providers.filter((p) => !exclude.includes(p.name));
	const at = provider ?? value.provider;
	const chosen = list.providers.find((p) => p.name === at);
	const models = chosen ? chosen.models : [];
	const raw = models.find((m) => m.rawId === value.rawModel);
	const matching = (chosen ? models : providers.flatMap((p) => p.models)).filter((m) => raw ? m === raw : (value.model ? m.id === value.model : !m.onlyNamed) && (!value.tier || m.tier === value.tier));
	const efforts = list.efforts.filter((e) => matching.some((m) => m.efforts?.includes(e.name)));
	const unavailable = providers.filter((p) => p.unavailable);
	/** Drops what an earlier choice leaves empty; the rest of a value is kept. */
	const set = (next) => onChange(Object.fromEntries(Object.entries(next).filter(([, v]) => v !== AUTO && v !== void 0)));
	function chooseProvider(name) {
		const shared = raw?.id ?? value.model;
		const same = list?.providers.find((p) => p.name === name)?.models.find((m) => m.id && m.id === shared);
		set({
			...value,
			provider: name,
			model: name || !shared ? AUTO : shared,
			rawModel: name ? same?.rawId ?? AUTO : AUTO,
			rawEffort: AUTO
		});
	}
	function chooseModel(v) {
		const target = chosen ? {
			provider: chosen.name,
			rawModel: v,
			model: AUTO
		} : {
			model: v,
			rawModel: AUTO
		};
		set({
			...value,
			...target,
			tier: v ? AUTO : value.tier ?? AUTO,
			rawEffort: AUTO,
			...v || !provider ? {} : { provider: AUTO }
		});
	}
	function chooseEffort(v) {
		const own = v.startsWith("raw:");
		set({
			...value,
			effort: own ? AUTO : v,
			rawEffort: own ? v.slice(4) : AUTO
		});
	}
	const select = (label, current, options, change, off = false) => /* @__PURE__ */ jsxs("label", {
		className: "aicli-picker-field",
		htmlFor: `${id}-${label}`,
		children: [/* @__PURE__ */ jsx("span", { children: label }), /* @__PURE__ */ jsxs("select", {
			id: `${id}-${label}`,
			value: current,
			disabled: disabled || off,
			onChange: (e) => change(e.target.value),
			children: [
				/* @__PURE__ */ jsx("option", {
					value: AUTO,
					children: "Auto"
				}),
				current !== AUTO && !options.some((o) => o.value === current) && /* @__PURE__ */ jsxs("option", {
					value: current,
					children: [current.replace(/^raw:/, ""), " (not available)"]
				}),
				options.map((o) => /* @__PURE__ */ jsx("option", {
					value: o.value,
					disabled: o.disabled,
					children: o.label
				}, o.value))
			]
		})]
	});
	const fallbacksSet = Object.keys(value.fallbacks ?? {}).length;
	const exact = Boolean(value.model || value.rawModel);
	return /* @__PURE__ */ jsxs("fieldset", {
		className: cls("aicli-picker", className),
		children: [
			/* @__PURE__ */ jsx("legend", { children: legend }),
			!hide.includes("model") && select("Quality", exact ? AUTO : value.tier ?? AUTO, list.tiers.map((t) => ({
				value: t.name,
				label: t.name
			})), (tier) => set({
				...value,
				tier
			}), exact),
			provider === void 0 && select("Provider", value.provider ?? AUTO, providers.map((p) => ({
				value: p.name,
				label: p.unavailable ? `${p.name} (unavailable)` : p.name,
				disabled: Boolean(p.unavailable)
			})), chooseProvider),
			!hide.includes("model") && select("Model", value.rawModel ?? value.model ?? AUTO, chosen ? models.map((m) => ({
				value: m.rawId,
				label: m.name + (m.hidden ? " (hidden)" : "") + (m.onlyNamed ? " (only when chosen)" : "")
			})) : list.models.map((m) => ({
				value: m.name,
				label: m.name
			})), chooseModel),
			!hide.includes("effort") && select("Effort", value.rawEffort ? `raw:${value.rawEffort}` : value.effort ?? AUTO, [...efforts.map((e) => ({
				value: e.name,
				label: e.name
			})), ...(raw?.rawEfforts ?? []).map((e) => ({
				value: `raw:${e.name}`,
				label: `${e.name} (${chosen?.name} only)`
			}))], chooseEffort),
			exact && !hide.includes("model") && /* @__PURE__ */ jsx("p", {
				className: "aicli-hint",
				children: "Set Model to Auto to choose a quality instead."
			}),
			!hide.includes("fallbacks") && list.fallbacks.length > 0 && /* @__PURE__ */ jsxs("details", {
				className: "aicli-picker-fallbacks",
				children: [
					/* @__PURE__ */ jsxs("summary", { children: ["Fallback options", fallbacksSet > 0 ? ` (${fallbacksSet} set)` : ""] }),
					/* @__PURE__ */ jsx("div", {
						className: "aicli-picker-fields",
						children: list.fallbacks.map((f) => /* @__PURE__ */ jsxs("label", {
							className: "aicli-picker-field",
							children: [/* @__PURE__ */ jsx("span", { children: FALLBACK_LABELS[f.name] ?? `Another ${f.name}` }), /* @__PURE__ */ jsxs("select", {
								disabled,
								value: value.fallbacks?.[f.name] ?? AUTO,
								onChange: (e) => {
									const fallbacks = { ...value.fallbacks };
									const v = e.target.value;
									if (v === "allow" || v === "never") fallbacks[f.name] = v;
									else delete fallbacks[f.name];
									set({
										...value,
										fallbacks: Object.keys(fallbacks).length > 0 ? fallbacks : void 0
									});
								},
								children: [
									/* @__PURE__ */ jsx("option", {
										value: AUTO,
										children: "Default"
									}),
									/* @__PURE__ */ jsx("option", {
										value: "allow",
										children: "Allow"
									}),
									/* @__PURE__ */ jsx("option", {
										value: "never",
										children: "Never"
									})
								]
							})]
						}, f.name))
					}),
					/* @__PURE__ */ jsx("p", {
						className: "aicli-hint",
						children: "What may change when your choice cannot serve the request. Default follows your saved settings."
					})
				]
			}),
			(chosen ? [chosen] : providers).some((p) => p.stale) && /* @__PURE__ */ jsx("p", {
				className: "aicli-hint",
				children: "Some model lists are out of date."
			}),
			unavailable.map((p) => /* @__PURE__ */ jsxs("p", {
				className: "aicli-hint",
				children: [
					p.name,
					": ",
					p.unavailable === "unsupported_capability" ? "Unavailable for this type of request." : failureMessage(p.unavailable)
				]
			}, p.name)),
			providers.every((p) => p.models.length === 0) && unavailable.length === 0 && /* @__PURE__ */ jsx("p", {
				className: "aicli-empty",
				children: "There is no model that you may use."
			})
		]
	});
}
export { ChoiceStatus, RoutePicker, missingMessage, useChoices };
