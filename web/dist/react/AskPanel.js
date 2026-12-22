"use client";
import { ApiError } from "../client/types.js";
import { describeRoute } from "./model.js";
import { describeRequest } from "./describe.js";
import { cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { RoutePicker, missingMessage, useChoices } from "./RoutePicker.js";
import { useRef, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/AskPanel.tsx
const pre = {
	whiteSpace: "pre-wrap",
	overflowWrap: "anywhere"
};
/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
function AskPanel({ tasks = [], className }) {
	const client = useClient();
	const [prompt, setPrompt] = useState("");
	const [task, setTask] = useState("");
	const choices = useChoices(task ? "jobs" : "ask");
	const [choice, setChoice] = useState({});
	const [result, setResult] = useState(null);
	const [error, setError] = useState(null);
	const [working, setWorking] = useState(false);
	const running = useRef(null);
	async function submit(e) {
		e.preventDefault();
		if (working || prompt.trim() === "") return;
		const { selection, missing } = choices.resolve(choice);
		if (missing.length > 0) {
			setError(missingMessage(choices, missing));
			return;
		}
		const ac = new AbortController();
		running.current = ac;
		setWorking(true);
		setError(null);
		setResult(null);
		try {
			setResult(await (task ? client.run({
				task,
				prompt,
				selection
			}, ac.signal) : client.ask({
				prompt,
				selection
			}, ac.signal)));
		} catch (err) {
			if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
			setError(ac.signal.aborted ? "Cancelled." : describeRequest(err));
		} finally {
			setWorking(false);
		}
	}
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-ask", className),
		"aria-label": "Ask",
		children: [
			/* @__PURE__ */ jsxs("form", {
				onSubmit: (e) => void submit(e),
				children: [
					tasks.length > 0 && /* @__PURE__ */ jsxs("label", {
						className: "aicli-picker-field",
						children: [/* @__PURE__ */ jsx("span", { children: "Work on" }), /* @__PURE__ */ jsxs("select", {
							value: task,
							disabled: working,
							onChange: (e) => setTask(e.target.value),
							children: [/* @__PURE__ */ jsx("option", {
								value: "",
								children: "Nothing, only answer"
							}), tasks.map((t) => /* @__PURE__ */ jsx("option", {
								value: t.key,
								children: t.label
							}, t.key))]
						})]
					}),
					/* @__PURE__ */ jsx(RoutePicker, {
						choices,
						value: choice,
						onChange: setChoice,
						disabled: working
					}),
					/* @__PURE__ */ jsx("textarea", {
						"aria-label": "Prompt",
						rows: 4,
						value: prompt,
						disabled: working,
						onChange: (e) => setPrompt(e.target.value)
					}),
					/* @__PURE__ */ jsx("button", {
						type: "submit",
						disabled: working || prompt.trim() === "",
						children: task ? "Run" : "Ask"
					}),
					working && /* @__PURE__ */ jsx("button", {
						type: "button",
						onClick: () => running.current?.abort(),
						children: "Cancel"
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
					/* @__PURE__ */ jsx("p", {
						style: pre,
						children: result.text
					}),
					/* @__PURE__ */ jsx("p", {
						className: "aicli-route",
						children: describeRoute(result.route)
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
