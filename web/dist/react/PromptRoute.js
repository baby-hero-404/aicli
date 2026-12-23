"use client";
import { ChoiceStatus, RoutePicker, missingMessage, useChoices } from "./RoutePicker.js";
import { useId, useState } from "react";
import { Fragment, jsx, jsxs } from "react/jsx-runtime";
// src/react/PromptRoute.tsx
/** Keep drafts separate. Only the active mode can put constraints on a request. */
function usePromptRoute(kind, enabled = true) {
	const [mode, setMode] = useState("auto");
	const [tier, setTier] = useState("");
	const [custom, setAdvanced] = useState();
	const choices = useChoices(kind, enabled && mode !== "auto");
	const quality = tier ? { tier } : {};
	const advanced = custom ?? quality;
	const ready = mode === "auto" || !!choices.list && (mode === "advanced" || choices.list.tiers.some((t) => t.name === tier));
	function resolve() {
		if (mode === "auto") return {};
		const { selection, missing } = choices.resolve(mode === "quality" ? quality : advanced);
		return missing.length ? { error: missingMessage(choices, missing) } : { selection };
	}
	return {
		ready,
		resolve,
		reload: choices.reload,
		fields: {
			mode,
			setMode,
			tier,
			setTier,
			advanced,
			setAdvanced,
			choices
		}
	};
}
const examples = {
	low: "Simple rewrites",
	medium: "Everyday questions",
	high: "Complex analysis"
};
function PromptRoute({ fields, disabled, conversation = false }) {
	const id = useId();
	const { mode, setMode, tier, setTier, advanced, setAdvanced, choices } = fields;
	return /* @__PURE__ */ jsxs("div", {
		className: "aicli-routing",
		children: [
			/* @__PURE__ */ jsxs("fieldset", {
				className: "aicli-levels",
				disabled,
				children: [/* @__PURE__ */ jsx("legend", { children: "Model selection" }), /* @__PURE__ */ jsx("div", {
					className: "aicli-options",
					children: [
						[
							"auto",
							conversation ? "Automatic" : "Prompt only",
							"Let aicli choose"
						],
						[
							"quality",
							"By quality",
							"Pick a model tier"
						],
						[
							"advanced",
							"Advanced",
							"Provider, model & effort"
						]
					].map(([value, title, detail]) => /* @__PURE__ */ jsxs("label", { children: [
						/* @__PURE__ */ jsx("input", {
							type: "radio",
							name: id,
							value,
							"aria-label": title,
							"aria-describedby": `${id}-${value}`,
							checked: mode === value,
							onChange: () => setMode(value)
						}),
						/* @__PURE__ */ jsx("span", { children: title }),
						/* @__PURE__ */ jsx("small", {
							id: `${id}-${value}`,
							children: detail
						})
					] }, value))
				})]
			}),
			mode === "quality" && (!choices.list ? /* @__PURE__ */ jsx(ChoiceStatus, { choices }) : /* @__PURE__ */ jsxs("fieldset", {
				className: "aicli-levels",
				disabled,
				children: [
					/* @__PURE__ */ jsx("legend", { children: "Model quality" }),
					/* @__PURE__ */ jsx("div", {
						className: "aicli-options",
						children: choices.list.tiers.map(({ name }) => {
							const title = name.charAt(0).toUpperCase() + name.slice(1);
							return /* @__PURE__ */ jsxs("label", { children: [
								/* @__PURE__ */ jsx("input", {
									type: "radio",
									name: `${id}-tier`,
									value: name,
									"aria-label": title,
									checked: tier === name,
									onChange: () => setTier(name)
								}),
								/* @__PURE__ */ jsx("span", { children: title }),
								examples[name] && /* @__PURE__ */ jsx("small", { children: examples[name] })
							] }, name);
						})
					}),
					choices.list.tiers.length === 0 ? /* @__PURE__ */ jsx("p", {
						role: "status",
						className: "aicli-hint",
						children: "No quality tiers are available. Try choosing a model in Advanced."
					}) : tier && !choices.list.tiers.some((t) => t.name === tier) ? /* @__PURE__ */ jsxs("p", {
						role: "alert",
						className: "aicli-error",
						children: [
							"The ",
							tier,
							" tier is no longer available. Choose another tier."
						]
					}) : /* @__PURE__ */ jsx("p", {
						className: "aicli-hint",
						children: "Choose a model tier without setting a provider or reasoning effort."
					})
				]
			})),
			mode === "advanced" && /* @__PURE__ */ jsxs(Fragment, { children: [/* @__PURE__ */ jsx("p", {
				className: "aicli-hint",
				children: "Choose a model or a quality tier. Effort controls how much the model reasons. Leave any other setting on Auto."
			}), /* @__PURE__ */ jsx(RoutePicker, {
				choices,
				value: advanced,
				onChange: setAdvanced,
				disabled
			})] })
		]
	});
}
export { PromptRoute, usePromptRoute };
