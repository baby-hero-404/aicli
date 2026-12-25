"use client";
import { cls } from "./MessageList.js";
import { useEffect, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/TurnStatus.tsx
/** How long a CLI may show nothing before the status line says so. */
const SILENT_AFTER_MS = 15e3;
/** Connection and progress line, with the Cancel button while a turn runs. */
function TurnStatus({ connection, working, cancelling, silent = false, onCancel, className }) {
	const waiting = working && silent;
	const [overdue, setOverdue] = useState(false);
	useEffect(() => {
		if (!waiting) return;
		const timer = setTimeout(() => setOverdue(true), SILENT_AFTER_MS);
		return () => {
			clearTimeout(timer);
			setOverdue(false);
		};
	}, [waiting]);
	let text = "";
	if (connection === "connecting") text = "Connecting…";
	else if (connection === "reconnecting") text = "Connection lost. Reconnecting…";
	else if (cancelling) text = "Cancelling…";
	else if (waiting && overdue) text = "No output from the CLI yet. Still waiting…";
	else if (working) text = "Working…";
	return /* @__PURE__ */ jsxs("div", {
		role: "status",
		className: cls("aicli-status", className),
		"data-connection": connection,
		children: [/* @__PURE__ */ jsx("span", { children: text }), working && !cancelling && /* @__PURE__ */ jsx("button", {
			type: "button",
			onClick: onCancel,
			children: "Cancel"
		})]
	});
}
export { TurnStatus };
