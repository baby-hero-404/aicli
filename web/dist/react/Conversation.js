"use client";
import { ApiError } from "../client/types.js";
import { streamEvents } from "../client/events.js";
import { addEvent, buildTurns, describeRoute, runningTurn, sessionExpired } from "./model.js";
import { describe } from "./describe.js";
import { MessageList, cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { RoutePicker, missingMessage, useChoices } from "./RoutePicker.js";
import { ExportMenu, saveBlob } from "./ExportMenu.js";
import { MessageInput } from "./MessageInput.js";
import { TurnStatus } from "./TurnStatus.js";
import { useCallback, useEffect, useMemo, useState } from "react";
import { Fragment, jsx, jsxs } from "react/jsx-runtime";
// src/react/Conversation.tsx
/**
* A chat view for one conversation: history, live output, sending, cancelling and exporting.
* It opens a single event stream when mounted and keeps it across turns; switching
* `conversationId` starts over with the new conversation. On a routed conversation it also shows the
* route, lets a message choose another model or effort, and moves the conversation to another provider.
*/
function Conversation(props) {
	return /* @__PURE__ */ jsx(ConversationView, { ...props }, props.conversationId);
}
function ConversationView({ conversationId, suggestions, className }) {
	const client = useClient();
	const [events, setEvents] = useState([]);
	const [connection, setConnection] = useState("connecting");
	const [info, setInfo] = useState(null);
	const [error, setError] = useState(null);
	const [pendingTurn, setPendingTurn] = useState(null);
	const [cancellingTurn, setCancellingTurn] = useState(null);
	const [choice, setChoice] = useState({});
	const choices = useChoices("chat", info?.route !== void 0);
	const show = useCallback((next) => {
		const provider = next.switchTo ?? next.route?.provider;
		setInfo(next);
		setChoice((now) => now.provider && now.provider !== provider ? {} : now);
	}, []);
	useEffect(() => {
		const ac = new AbortController();
		const report = (err) => {
			if (!ac.signal.aborted) setError(describe(err));
		};
		client.conversations.get(conversationId, ac.signal).then(show, report);
		streamEvents(client, conversationId, {
			signal: ac.signal,
			onEvent: (e) => setEvents((prev) => addEvent(prev, e)),
			onStatus: setConnection
		}).catch(report);
		return () => ac.abort();
	}, [
		client,
		conversationId,
		show
	]);
	const turns = useMemo(() => buildTurns(events), [events]);
	const running = runningTurn(turns);
	const awaitingFirstEvent = pendingTurn !== null && !turns.some((t) => t.id === pendingTurn);
	const working = running !== void 0 || awaitingFirstEvent;
	const silent = !running || running.assistant === "" && running.tools.length === 0;
	const expired = sessionExpired(turns) || info?.resumable === false;
	const lastFinished = turns.findLast((t) => t.status !== "running")?.id;
	const routed = info?.route !== void 0;
	useEffect(() => {
		if (!routed || !lastFinished) return;
		const ac = new AbortController();
		const timer = setTimeout(() => {
			client.conversations.get(conversationId, ac.signal).then(show, () => {});
		}, 200);
		return () => {
			clearTimeout(timer);
			ac.abort();
		};
	}, [
		client,
		conversationId,
		routed,
		lastFinished,
		show
	]);
	const canSend = connection === "open" && !working && !expired;
	async function send(message) {
		setError(null);
		const { selection, missing } = choices.resolve(choice);
		if (missing.length > 0) {
			setError(missingMessage(choices, missing));
			throw new Error("the choice is gone");
		}
		try {
			const { turn } = await client.messages.send(conversationId, {
				message,
				selection
			});
			setPendingTurn(turn.id);
			setChoice((now) => now === choice ? {} : now);
		} catch (err) {
			if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
			setError(describe(err));
			throw err;
		}
	}
	function switched(next) {
		show(next);
		setChoice({});
	}
	function cancel() {
		const id = running?.id ?? pendingTurn;
		if (!id) return;
		setCancellingTurn(id);
		client.turns.cancel(conversationId, id).catch((err) => {
			setCancellingTurn(null);
			setError(describe(err));
		});
	}
	async function exportAs(format) {
		const file = await client.exportFile(conversationId, { format });
		saveBlob(file.blob, file.filename);
	}
	let hint;
	if (expired) hint = "This conversation can no longer be continued.";
	else if (connection !== "open") hint = "Waiting for the connection…";
	const activeTurn = running?.id ?? pendingTurn;
	return /* @__PURE__ */ jsxs("section", {
		className: cls("aicli-conversation", className),
		"aria-label": info?.title || "Conversation",
		children: [
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-toolbar",
				children: [
					info?.profile && /* @__PURE__ */ jsx("span", {
						className: "aicli-conversation-profile",
						children: info.profile
					}),
					info?.route && /* @__PURE__ */ jsx("span", {
						className: "aicli-route",
						children: describeRoute(info.route)
					}),
					/* @__PURE__ */ jsx(ExportMenu, {
						onExport: exportAs,
						disabled: turns.length === 0
					})
				]
			}),
			canSend && turns.length === 0 && /* @__PURE__ */ jsx("p", {
				className: "aicli-empty",
				children: "Send a message to start this conversation."
			}),
			/* @__PURE__ */ jsx(MessageList, { turns }),
			/* @__PURE__ */ jsx(TurnStatus, {
				connection,
				working,
				silent,
				cancelling: cancellingTurn !== null && cancellingTurn === activeTurn,
				onCancel: cancel
			}),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			info?.route && !expired && /* @__PURE__ */ jsxs("details", {
				className: "aicli-route-options",
				children: [/* @__PURE__ */ jsx("summary", { children: "Model for the next message" }), info.switchTo || info.anotherLogin ? /* @__PURE__ */ jsxs("p", { children: [
					"The next message goes to ",
					info.switchTo ?? `another ${info.route.provider} login`,
					"."
				] }) : /* @__PURE__ */ jsxs(Fragment, { children: [
					/* @__PURE__ */ jsx(RoutePicker, {
						choices,
						value: choice,
						onChange: setChoice,
						provider: info.route.provider,
						hide: ["fallbacks", ...info.locks ?? []],
						disabled: working
					}),
					/* @__PURE__ */ jsx(SwitchProvider, {
						info,
						choices,
						disabled: working,
						onSwitched: switched
					}),
					/* @__PURE__ */ jsx(SwitchLogin, {
						info,
						disabled: working,
						onSwitched: switched
					})
				] })]
			}),
			/* @__PURE__ */ jsx(MessageInput, {
				onSend: send,
				disabled: !canSend,
				...suggestions ? { suggestions } : {},
				...hint ? { hint } : {}
			})
		]
	});
}
/** Asks for another provider, after saying what that provider will be given. */
function SwitchProvider({ info, choices, disabled, onSwitched }) {
	const client = useClient();
	const [choice, setChoice] = useState({});
	const current = info.route?.provider ?? "";
	if (!choices.list?.providers.some((p) => p.name !== current && !p.unavailable)) return null;
	async function confirm() {
		const { selection, missing } = choices.resolve(choice);
		if (missing.length > 0) return missingMessage(choices, missing);
		try {
			onSwitched(await client.conversations.switchProvider(info.id, selection));
			return null;
		} catch (err) {
			if (err instanceof ApiError && err.code === "choice_expired") choices.reload();
			return err instanceof ApiError && err.code === "forbidden" ? "This conversation may not be shown to that provider." : describe(err);
		}
	}
	return /* @__PURE__ */ jsx(SwitchPanel, {
		title: "Switch provider",
		action: "Switch",
		stay: `Stay with ${current}`,
		ready: !!choice.provider,
		disabled,
		onConfirm: confirm,
		children: (busy) => /* @__PURE__ */ jsxs(Fragment, { children: [/* @__PURE__ */ jsx(RoutePicker, {
			legend: "Switch to",
			choices,
			value: choice,
			onChange: setChoice,
			exclude: [current],
			hide: ["fallbacks"],
			disabled: busy
		}), /* @__PURE__ */ jsxs("p", { children: [
			choice.provider ?? "The other provider",
			" will get the messages of this conversation and can work on the same files. ",
			tooMany
		] })] })
	});
}
/** Asks for another login of the provider. Which one is up to the server. */
function SwitchLogin({ info, disabled, onSwitched }) {
	const client = useClient();
	const current = info.route?.provider ?? "";
	if (!info.canSwitchLogin) return null;
	async function confirm() {
		try {
			onSwitched(await client.conversations.switchLogin(info.id));
			return null;
		} catch (err) {
			return err instanceof ApiError && err.code === "login_unavailable" ? `No other ${current} login can take this conversation now.` : describe(err);
		}
	}
	return /* @__PURE__ */ jsx(SwitchPanel, {
		title: "Use another login",
		action: "Use another login",
		stay: "Keep this login",
		ready: true,
		disabled,
		onConfirm: confirm,
		children: () => /* @__PURE__ */ jsxs("p", { children: [
			"The next message starts a new session under another ",
			current,
			" login. It gets the messages of this conversation. ",
			tooMany
		] })
	});
}
const tooMany = "If they are too long, the older ones are summarized.";
/** A button that first shows what a switch means. */
function SwitchPanel({ title, action, stay, ready, disabled, onConfirm, children }) {
	const [open, setOpen] = useState(false);
	const [error, setError] = useState(null);
	const [busy, setBusy] = useState(false);
	if (!open) return /* @__PURE__ */ jsxs("button", {
		type: "button",
		disabled,
		onClick: () => setOpen(true),
		children: [title, "…"]
	});
	async function confirm() {
		setBusy(true);
		setError(null);
		setError(await onConfirm());
		setBusy(false);
	}
	return /* @__PURE__ */ jsxs("div", {
		role: "group",
		"aria-label": title,
		className: "aicli-switch",
		children: [
			children(busy),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			/* @__PURE__ */ jsx("button", {
				type: "button",
				disabled: busy || disabled || !ready,
				onClick: () => void confirm(),
				children: action
			}),
			/* @__PURE__ */ jsx("button", {
				type: "button",
				disabled: busy,
				onClick: () => setOpen(false),
				children: stay
			})
		]
	});
}
export { Conversation };
