"use client";
import { ApiError } from "../client/types.js";
import { describeRequest } from "./describe.js";
import { cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { useEffect, useState } from "react";
import { Fragment, jsx, jsxs } from "react/jsx-runtime";
// src/react/RoutingSettingsEditor.tsx
const FIELDS = [
	{
		field: "tier",
		label: "Quality",
		kind: [
			"low",
			"medium",
			"high"
		]
	},
	{
		field: "provider",
		label: "Provider",
		kind: "text"
	},
	{
		field: "model",
		label: "Model",
		kind: "text",
		hint: "The shared name, as in the model list"
	},
	{
		field: "effort",
		label: "Effort",
		kind: [
			"low",
			"medium",
			"high",
			"xhigh",
			"max"
		]
	},
	{
		field: "provider_order",
		label: "Order of providers",
		kind: "list",
		hint: "Separated by commas, first choice first"
	},
	{
		field: "auto_tiers",
		label: "Order of qualities",
		kind: "list",
		hint: "For requests that name none; others are not used"
	},
	{
		field: "distribution",
		label: "Distribution",
		kind: "json",
		hint: "{\"mode\":\"fixed\"}, {\"mode\":\"round_robin\"} or {\"mode\":\"weighted\",\"weights\":{\"a\":3,\"b\":1}}"
	},
	{
		field: "model_priority",
		label: "Order of models",
		kind: "json",
		hint: "{\"provider/model\": 1}, lower first"
	},
	{
		field: "model_effort",
		label: "Effort by model",
		kind: "json",
		hint: "{\"model\": \"high\"}"
	},
	{
		field: "tier_effort",
		label: "Effort by quality",
		kind: "json",
		hint: "{\"high\": \"high\"}"
	},
	{
		field: "provider_fallback",
		label: "Use another provider if needed",
		kind: "switch"
	},
	{
		field: "model_fallback",
		label: "Use another model if needed",
		kind: "switch"
	},
	{
		field: "effort_fallback",
		label: "Use a lower effort if needed",
		kind: "switch"
	},
	{
		field: "tier_fallback",
		label: "Use a lower quality when quota is used up",
		kind: "switch"
	},
	{
		field: "auto_switch",
		label: "Move conversations to another provider automatically",
		kind: "switch"
	}
];
const SOURCES = {
	library: "built-in",
	host: "set by the host",
	administrator: "set by an administrator",
	personal: "your preference"
};
/** A value as the text of its input; "" when it is not set. */
function toText(kind, value) {
	if (value === void 0) return "";
	if (kind === "json") return JSON.stringify(value);
	return Array.isArray(value) ? value.join(", ") : String(value);
}
/** The value of an input's text. It throws on text that is no JSON where it must be. */
function fromText(kind, text) {
	if (kind === "json") return JSON.parse(text);
	if (kind === "switch") return text === "true";
	if (kind === "list") return text.split(",").map((s) => s.trim()).filter(Boolean);
	return text.trim();
}
const present = (kind, value) => kind === "switch" && value !== void 0 ? value ? "Yes" : "No" : toText(kind, value) || "—";
/** Shows the settings that apply and where each comes from, and edits those that the user may change. */
function RoutingSettingsEditor({ scope, className }) {
	return /* @__PURE__ */ jsx(Editor, {
		scope,
		...className ? { className } : {}
	}, scope);
}
function Editor({ scope, className }) {
	const client = useClient();
	const [current, setCurrent] = useState(null);
	/** Changed inputs by field; "" removes the saved value. */
	const [draft, setDraft] = useState({});
	const [error, setError] = useState(null);
	const [notice, setNotice] = useState("");
	const [saving, setSaving] = useState(false);
	const title = scope === "policy" ? "Routing policy" : "My preferences";
	useEffect(() => {
		const ac = new AbortController();
		client.settings.get(scope, ac.signal).then(setCurrent, (err) => {
			if (!ac.signal.aborted) setError(describeRequest(err));
		});
		return () => ac.abort();
	}, [client, scope]);
	async function save(e) {
		e.preventDefault();
		if (!current) return;
		const set = {};
		const reset = [];
		for (const { field, label, kind } of FIELDS) {
			const text = draft[field];
			if (text === void 0 || text === toText(kind, current.settings[field])) continue;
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
		const patch = { revision: current.revision };
		if (Object.keys(set).length > 0) patch.set = set;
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
			if (err instanceof ApiError && err.code === "conflict") try {
				setCurrent(await client.settings.get(scope));
				setError("Somebody else changed these settings. The current values are shown; check your changes and save again.");
			} catch (again) {
				setError(describeRequest(again));
			}
			else if (err instanceof ApiError && err.code === "invalid_request") setError(err.message);
			else setError(describeRequest(err));
		} finally {
			setSaving(false);
		}
	}
	const editable = current?.editable ?? [];
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-settings", className),
		"aria-label": title,
		children: [
			/* @__PURE__ */ jsx("h2", { children: title }),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			/* @__PURE__ */ jsx("p", {
				role: "status",
				children: notice
			}),
			!current && !error && /* @__PURE__ */ jsx("p", { children: "Loading settings…" }),
			current && /* @__PURE__ */ jsxs("form", {
				onSubmit: (e) => void save(e),
				children: [
					editable.length === 0 && /* @__PURE__ */ jsx("p", {
						className: "aicli-hint",
						children: "You can see these settings but not change them."
					}),
					/* @__PURE__ */ jsxs("table", { children: [/* @__PURE__ */ jsx("thead", { children: /* @__PURE__ */ jsxs("tr", { children: [
						/* @__PURE__ */ jsx("th", {
							scope: "col",
							children: "Setting"
						}),
						/* @__PURE__ */ jsx("th", {
							scope: "col",
							children: "In effect"
						}),
						editable.length > 0 && /* @__PURE__ */ jsx("th", {
							scope: "col",
							children: "Saved here"
						})
					] }) }), /* @__PURE__ */ jsx("tbody", { children: FIELDS.map(({ field, label, kind, hint }) => {
						const source = current.sources[field];
						const text = draft[field] ?? toText(kind, current.settings[field]);
						const change = (v) => setDraft((d) => ({
							...d,
							[field]: v
						}));
						const options = kind === "switch" ? ["true", "false"] : typeof kind === "object" ? kind : null;
						return /* @__PURE__ */ jsxs("tr", { children: [
							/* @__PURE__ */ jsx("th", {
								scope: "row",
								children: label
							}),
							/* @__PURE__ */ jsxs("td", { children: [present(kind, current.effective[field]), source && /* @__PURE__ */ jsx("span", {
								className: "aicli-badge",
								children: SOURCES[source] ?? source
							})] }),
							editable.length > 0 && /* @__PURE__ */ jsx("td", { children: editable.includes(field) && /* @__PURE__ */ jsxs(Fragment, { children: [options ? /* @__PURE__ */ jsxs("select", {
								"aria-label": label,
								value: text,
								disabled: saving,
								onChange: (e) => change(e.target.value),
								children: [/* @__PURE__ */ jsx("option", {
									value: "",
									children: "Not set"
								}), options.map((o) => /* @__PURE__ */ jsx("option", {
									value: o,
									children: kind === "switch" ? present(kind, o === "true") : o
								}, o))]
							}) : /* @__PURE__ */ jsx("input", {
								"aria-label": label,
								title: hint,
								placeholder: hint,
								value: text,
								disabled: saving,
								onChange: (e) => change(e.target.value)
							}), text !== "" && /* @__PURE__ */ jsx("button", {
								type: "button",
								"aria-label": `Reset ${label}`,
								disabled: saving,
								onClick: () => change(""),
								children: "Reset"
							})] }) })
						] }, field);
					}) })] }),
					editable.length > 0 && /* @__PURE__ */ jsx("button", {
						type: "submit",
						disabled: saving || Object.keys(draft).length === 0,
						children: "Save"
					})
				]
			})
		]
	});
}
export { RoutingSettingsEditor };
