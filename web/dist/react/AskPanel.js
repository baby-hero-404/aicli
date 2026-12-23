"use client";
import { ApiError } from "../client/types.js";
import { describeRequest } from "./describe.js";
import { cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { PromptRoute, usePromptRoute } from "./PromptRoute.js";
import { useId, useRef, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/AskPanel.tsx
const pre = {
	whiteSpace: "pre-wrap",
	overflowWrap: "anywhere"
};
function describeSelection({ provider, model, rawModel, tier, effort, rawEffort }) {
	const name = model && rawModel && model !== rawModel ? `${model} (${rawModel})` : model || rawModel;
	return [
		provider && `Provider: ${provider}`,
		name && `Model: ${name}`,
		tier && `Quality: ${tier}`,
		(effort || rawEffort) && `Effort: ${effort || rawEffort}`
	].filter(Boolean).join(" · ") || "Automatic";
}
/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
function AskPanel({ tasks = [], task: assigned, examplePrompt, className }) {
	const client = useClient();
	const promptId = useId();
	const input = useRef(null);
	const [prompt, setPrompt] = useState("");
	const [selected, setSelected] = useState("");
	const task = assigned?.key ?? selected;
	const isJob = assigned !== void 0 || task !== "";
	const missingTask = isJob && !task;
	const route = usePromptRoute(isJob ? "jobs" : "ask", !missingTask);
	const [result, setResult] = useState(null);
	const [error, setError] = useState(null);
	const [working, setWorking] = useState(false);
	const running = useRef(null);
	const canSubmit = !working && prompt.trim() !== "" && !missingTask && route.ready;
	async function submit(e) {
		e.preventDefault();
		if (!canSubmit) return;
		const { selection, error: invalid } = route.resolve();
		if (invalid) {
			setError(invalid);
			return;
		}
		const ac = new AbortController();
		running.current = ac;
		setWorking(true);
		setError(null);
		setResult(null);
		try {
			setResult(await (isJob ? client.run({
				task,
				prompt,
				selection
			}, ac.signal) : client.ask({
				prompt,
				selection
			}, ac.signal)));
		} catch (err) {
			if (err instanceof ApiError && err.code === "choice_expired") route.reload();
			setError(ac.signal.aborted ? "Cancelled." : describeRequest(err));
		} finally {
			setWorking(false);
		}
	}
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-ask", className),
		"aria-label": isJob ? "Run task" : "Ask",
		children: [
			/* @__PURE__ */ jsxs("form", {
				onSubmit: (e) => void submit(e),
				children: [
					assigned ? /* @__PURE__ */ jsxs("p", {
						className: "aicli-task",
						children: ["Work on: ", /* @__PURE__ */ jsx("strong", { children: assigned.label })]
					}) : tasks.length > 0 && /* @__PURE__ */ jsxs("label", {
						className: "aicli-picker-field",
						children: [/* @__PURE__ */ jsx("span", { children: "Work on" }), /* @__PURE__ */ jsxs("select", {
							value: task,
							disabled: working,
							onChange: (e) => setSelected(e.target.value),
							children: [/* @__PURE__ */ jsx("option", {
								value: "",
								children: "Nothing, only answer"
							}), tasks.map((t) => /* @__PURE__ */ jsx("option", {
								value: t.key,
								children: t.label
							}, t.key))]
						})]
					}),
					/* @__PURE__ */ jsxs("div", {
						className: "aicli-prompt",
						children: [/* @__PURE__ */ jsxs("div", {
							className: "aicli-prompt-heading",
							children: [/* @__PURE__ */ jsx("label", {
								htmlFor: promptId,
								children: "Prompt"
							}), examplePrompt && !prompt && /* @__PURE__ */ jsx("button", {
								type: "button",
								onClick: () => {
									setPrompt(examplePrompt);
									input.current?.focus();
								},
								children: "Use example"
							})]
						}), /* @__PURE__ */ jsx("textarea", {
							id: promptId,
							ref: input,
							rows: 4,
							value: prompt,
							placeholder: isJob ? "Describe the task…" : "What would you like to know?",
							readOnly: working,
							onChange: (e) => setPrompt(e.target.value),
							onKeyDown: (e) => {
								if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
									e.preventDefault();
									e.currentTarget.form?.requestSubmit();
								}
							}
						})]
					}),
					missingTask ? /* @__PURE__ */ jsx("p", {
						role: "alert",
						className: "aicli-error",
						children: "This workspace is missing its task key. The host must configure it before you can run a task."
					}) : /* @__PURE__ */ jsx(PromptRoute, {
						fields: route.fields,
						disabled: working
					}),
					/* @__PURE__ */ jsxs("div", {
						className: "aicli-submit",
						children: [/* @__PURE__ */ jsxs("span", {
							className: "aicli-hint",
							children: ["Ctrl / ⌘ + Enter to ", isJob ? "run" : "ask"]
						}), /* @__PURE__ */ jsx("button", {
							type: working ? "button" : "submit",
							disabled: !working && !canSubmit,
							onClick: working ? () => running.current?.abort() : void 0,
							children: working ? "Cancel" : isJob ? "Run" : "Ask"
						})]
					})
				]
			}),
			/* @__PURE__ */ jsx("p", {
				role: "status",
				children: working ? "Working…" : ""
			}),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			result && /* @__PURE__ */ jsxs("div", {
				className: "aicli-assistant",
				children: [
					/* @__PURE__ */ jsx("span", {
						className: "aicli-author",
						children: "Response"
					}),
					/* @__PURE__ */ jsx("p", {
						style: pre,
						children: result.text
					}),
					/* @__PURE__ */ jsxs("dl", {
						className: "aicli-route aicli-route-result",
						children: [
							/* @__PURE__ */ jsx("dt", { children: "Requested" }),
							/* @__PURE__ */ jsx("dd", { children: describeSelection(result.requested) }),
							/* @__PURE__ */ jsx("dt", { children: "Used" }),
							/* @__PURE__ */ jsx("dd", { children: describeSelection(result.route) })
						]
					}),
					/* @__PURE__ */ jsxs("p", {
						className: "aicli-usage",
						children: [
							result.elapsedMs,
							" ms · ",
							result.dispatches,
							" ",
							result.dispatches === 1 ? "dispatch" : "dispatches",
							result.usage && ` · ${result.usage.tokens} tokens`
						]
					}),
					result.route.relaxed && result.route.relaxed.length > 0 && /* @__PURE__ */ jsxs("p", {
						className: "aicli-hint",
						children: [
							"Your first choice could not serve this. Changed: ",
							result.route.relaxed.join(", "),
							"."
						]
					}),
					result.dropped && result.dropped.length > 0 && /* @__PURE__ */ jsxs("p", {
						className: "aicli-hint",
						children: [
							"Saved preferences that did not fit: ",
							result.dropped.join(", "),
							"."
						]
					})
				]
			})
		]
	});
}
export { AskPanel };
