"use client";
import { cls } from "./MessageList.js";
import { useRef, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/MessageInput.tsx
/** A message box. Enter inserts a line break; Ctrl/⌘+Enter or the button sends. */
function MessageInput({ onSend, disabled = false, hint, maxLength = 8e3, suggestions, className }) {
	const input = useRef(null);
	const [value, setValue] = useState("");
	const blank = value.trim() === "";
	async function submit(e) {
		e?.preventDefault();
		if (disabled || blank) return;
		const text = value;
		setValue("");
		try {
			await onSend(text);
		} catch {
			setValue(text);
		}
	}
	function onKeyDown(e) {
		if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
			e.preventDefault();
			submit();
		}
	}
	return /* @__PURE__ */ jsxs("form", {
		className: cls("aicli-input", className),
		onSubmit: submit,
		children: [
			!disabled && !value && suggestions && suggestions.length > 0 && /* @__PURE__ */ jsx("div", {
				role: "group",
				"aria-label": "Suggested messages",
				className: "aicli-suggestions",
				children: Array.from(new Set(suggestions), (text) => /* @__PURE__ */ jsx("button", {
					type: "button",
					disabled: text.length > maxLength,
					onClick: () => {
						setValue(text);
						input.current?.focus();
					},
					children: text
				}, text))
			}),
			/* @__PURE__ */ jsx("textarea", {
				ref: input,
				placeholder: "Write a message…",
				"aria-label": "Message",
				value,
				maxLength,
				disabled,
				rows: 3,
				onChange: (e) => setValue(e.target.value),
				onKeyDown
			}),
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-submit",
				children: [/* @__PURE__ */ jsx("span", {
					className: "aicli-hint",
					children: hint ?? "Ctrl / ⌘ + Enter to send"
				}), /* @__PURE__ */ jsx("button", {
					type: "submit",
					disabled: disabled || blank,
					children: "Send"
				})]
			})
		]
	});
}
export { MessageInput };
