"use client";
import { describeRoute, historyNote, turnFailure } from "./model.js";
import { useLayoutEffect, useRef } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/MessageList.tsx
const pre = {
	whiteSpace: "pre-wrap",
	overflowWrap: "anywhere"
};
/**
* The transcript. Everything is rendered as text: output from a CLI is untrusted, so it is
* never interpreted as HTML or markdown.
*/
function MessageList({ turns, className }) {
	const log = useRef(null);
	const follow = useRef(true);
	const last = useRef(0);
	useLayoutEffect(() => {
		const el = log.current;
		if (!el || !follow.current) return;
		el.scrollTop = el.scrollHeight - el.clientHeight;
		last.current = el.scrollTop;
	});
	return /* @__PURE__ */ jsx("div", {
		ref: log,
		role: "log",
		"aria-live": "polite",
		"aria-relevant": "additions text",
		"aria-label": "Conversation",
		className: cls("aicli-messages", className),
		onScroll: ({ currentTarget: el }) => {
			if (el.scrollHeight - el.clientHeight - el.scrollTop <= 2) follow.current = true;
			else if (el.scrollTop < last.current) follow.current = false;
			last.current = el.scrollTop;
		},
		children: turns.map((t) => /* @__PURE__ */ jsxs("article", {
			className: "aicli-turn",
			"data-status": t.status,
			children: [
				t.user !== void 0 && /* @__PURE__ */ jsxs("div", {
					className: "aicli-user",
					children: [/* @__PURE__ */ jsx("span", {
						className: "aicli-author",
						children: "You"
					}), /* @__PURE__ */ jsx("p", {
						style: pre,
						children: t.user
					})]
				}),
				t.tools.length > 0 && /* @__PURE__ */ jsx("ul", {
					className: "aicli-tools",
					children: t.tools.map((tool, i) => /* @__PURE__ */ jsxs("li", {
						className: "aicli-tool",
						"data-done": tool.done,
						"data-error": tool.isError ? "true" : void 0,
						"data-denied": tool.denied ? "true" : void 0,
						children: [
							/* @__PURE__ */ jsx("span", {
								className: "aicli-tool-name",
								children: tool.name
							}),
							tool.denied && /* @__PURE__ */ jsx("span", {
								className: "aicli-tool-denied",
								children: " (denied)"
							}),
							tool.summary && /* @__PURE__ */ jsx("span", {
								className: "aicli-tool-summary",
								style: pre,
								children: ` ${tool.summary}`
							})
						]
					}, i))
				}),
				(t.assistant !== "" || t.status === "running") && /* @__PURE__ */ jsxs("div", {
					className: "aicli-assistant",
					children: [/* @__PURE__ */ jsx("span", {
						className: "aicli-author",
						children: "Assistant"
					}), /* @__PURE__ */ jsx("p", {
						style: pre,
						children: t.assistant
					})]
				}),
				t.route && /* @__PURE__ */ jsx("p", {
					className: "aicli-route",
					children: describeRoute(t.route)
				}),
				historyNote(t) && /* @__PURE__ */ jsx("p", {
					className: "aicli-history",
					children: historyNote(t)
				}),
				t.status === "completed" && t.usage && /* @__PURE__ */ jsx("p", {
					className: "aicli-usage",
					children: formatUsage(t.usage)
				}),
				t.status === "failed" && /* @__PURE__ */ jsx("p", {
					role: "alert",
					className: "aicli-failure",
					children: turnFailure(t)
				}),
				t.status === "cancelled" && /* @__PURE__ */ jsx("p", {
					className: "aicli-cancelled",
					children: "Cancelled."
				})
			]
		}, t.id))
	});
}
function cls(...names) {
	return names.filter(Boolean).join(" ");
}
function formatUsage(usage) {
	const parts = [];
	if (usage.inputTokens !== void 0) parts.push(`${usage.inputTokens} in`);
	if (usage.outputTokens !== void 0) parts.push(`${usage.outputTokens} out`);
	if (usage.totalTokens !== void 0) parts.push(`${usage.totalTokens} total`);
	return `Tokens: ${parts.join(" · ")}`;
}
export { MessageList, cls };
