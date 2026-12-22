"use client";
import { ApiError } from "../client/types.js";
import { describe, describeRequest } from "./describe.js";
import { cls } from "./MessageList.js";
import { useClient } from "./AicliProvider.js";
import { RoutePicker, missingMessage, useChoices } from "./RoutePicker.js";
import { useEffect, useState } from "react";
import { jsx, jsxs } from "react/jsx-runtime";
// src/react/ConversationList.tsx
/**
* Your conversations, newest first, with a button to start a new one. When the server lists
* models or effort levels for the chosen profile (GET /profiles), selectors for them appear;
* a profile without them shows none.
*/
function ConversationList({ profile, profiles, tasks, selectedId, onSelect, pageSize = 20, className }) {
	const client = useClient();
	const options = profiles && profiles.length > 0 ? profiles : [profile ?? "antigravity"];
	const [chosenProfile, setChosenProfile] = useState(profile ?? options[0]);
	const activeProfile = options.includes(chosenProfile) ? chosenProfile : options[0];
	const [items, setItems] = useState([]);
	const [next, setNext] = useState();
	const [loading, setLoading] = useState(true);
	const [error, setError] = useState(null);
	const [choices, setChoices] = useState([]);
	const [model, setModel] = useState("");
	const [effort, setEffort] = useState("");
	const routed = tasks !== void 0;
	const [chosenTask, setTask] = useState("");
	const task = tasks?.find((t) => t.key === chosenTask)?.key ?? tasks?.[0]?.key ?? "";
	const [route, setRoute] = useState({});
	const routeChoices = useChoices("jobs", routed);
	const current = choices.find((c) => c.profile === activeProfile);
	const models = current?.models ?? [];
	const efforts = current?.efforts ?? [];
	const activeModel = models.includes(model) ? model : "";
	const activeEffort = efforts.includes(effort) ? effort : "";
	useEffect(() => {
		if (routed) return;
		const ac = new AbortController();
		client.profiles.list(ac.signal).then((items) => setChoices(items), () => {});
		return () => ac.abort();
	}, [client, routed]);
	useEffect(() => {
		const ac = new AbortController();
		client.conversations.list({ limit: pageSize }, ac.signal).then((page) => {
			setItems(page.items);
			setNext(page.nextCursor);
			setLoading(false);
		}, (err) => {
			if (ac.signal.aborted) return;
			setError(describe(err));
			setLoading(false);
		});
		return () => ac.abort();
	}, [client, pageSize]);
	async function loadMore() {
		if (!next) return;
		setLoading(true);
		try {
			const page = await client.conversations.list({
				cursor: next,
				limit: pageSize
			});
			setItems((prev) => [...prev, ...page.items]);
			setNext(page.nextCursor);
		} catch (err) {
			setError(describe(err));
		} finally {
			setLoading(false);
		}
	}
	async function create() {
		setError(null);
		const { selection, missing } = routeChoices.resolve(route);
		if (missing.length > 0) {
			setError(missingMessage(routeChoices, missing));
			return;
		}
		try {
			const c = await client.conversations.create(routed ? {
				task,
				selection
			} : {
				profile: activeProfile,
				...activeModel ? { model: activeModel } : {},
				...activeEffort ? { effort: activeEffort } : {}
			});
			setItems((prev) => [c, ...prev]);
			onSelect(c.id);
		} catch (err) {
			if (err instanceof ApiError && err.code === "choice_expired") routeChoices.reload();
			setError(describeRequest(err));
		}
	}
	return /* @__PURE__ */ jsxs("nav", {
		className: cls("aicli-list", className),
		"aria-label": "Conversations",
		children: [
			/* @__PURE__ */ jsxs("div", {
				className: "aicli-list-controls",
				children: [
					tasks && tasks.length > 1 && /* @__PURE__ */ jsx("select", {
						"aria-label": "Task",
						className: "aicli-task-select",
						value: task,
						onChange: (e) => setTask(e.target.value),
						children: tasks.map((t) => /* @__PURE__ */ jsx("option", {
							value: t.key,
							children: t.label
						}, t.key))
					}),
					routed && /* @__PURE__ */ jsx(RoutePicker, {
						choices: routeChoices,
						value: route,
						onChange: setRoute
					}),
					!routed && options.length > 1 && /* @__PURE__ */ jsx("select", {
						"aria-label": "Profile",
						className: "aicli-profile-select",
						value: activeProfile,
						onChange: (e) => setChosenProfile(e.target.value),
						children: options.map((p) => /* @__PURE__ */ jsx("option", {
							value: p,
							children: p
						}, p))
					}),
					models.length > 0 && /* @__PURE__ */ jsxs("select", {
						"aria-label": "Model",
						className: "aicli-model-select",
						value: activeModel,
						onChange: (e) => setModel(e.target.value),
						children: [/* @__PURE__ */ jsx("option", {
							value: "",
							children: "Default model"
						}), models.map((m) => /* @__PURE__ */ jsx("option", {
							value: m,
							children: m
						}, m))]
					}),
					efforts.length > 0 && /* @__PURE__ */ jsxs("select", {
						"aria-label": "Effort",
						className: "aicli-effort-select",
						value: activeEffort,
						onChange: (e) => setEffort(e.target.value),
						children: [/* @__PURE__ */ jsx("option", {
							value: "",
							children: "Default effort"
						}), efforts.map((m) => /* @__PURE__ */ jsx("option", {
							value: m,
							children: m
						}, m))]
					}),
					/* @__PURE__ */ jsx("button", {
						type: "button",
						disabled: routed && !task,
						onClick: () => void create(),
						children: "New conversation"
					})
				]
			}),
			error && /* @__PURE__ */ jsx("p", {
				role: "alert",
				className: "aicli-error",
				children: error
			}),
			/* @__PURE__ */ jsx("ul", { children: items.map((c) => /* @__PURE__ */ jsx("li", { children: /* @__PURE__ */ jsxs("button", {
				type: "button",
				"aria-current": c.id === selectedId ? "true" : void 0,
				onClick: () => onSelect(c.id),
				children: [
					/* @__PURE__ */ jsx("span", {
						className: "aicli-list-title",
						children: c.title || "Untitled"
					}),
					/* @__PURE__ */ jsx("span", {
						className: "aicli-list-profile",
						children: [
							c.profile,
							tasks?.find((t) => t.key === c.task)?.label ?? c.task,
							c.model,
							c.effort
						].filter(Boolean).join(" · ")
					}),
					/* @__PURE__ */ jsx("time", {
						dateTime: c.createdAt,
						children: new Date(c.createdAt).toLocaleString()
					})
				]
			}) }, c.id)) }),
			!loading && items.length === 0 && !error && /* @__PURE__ */ jsx("p", {
				className: "aicli-empty",
				children: "No conversations yet."
			}),
			next && /* @__PURE__ */ jsx("button", {
				type: "button",
				disabled: loading,
				onClick: () => void loadMore(),
				children: "Load more"
			})
		]
	});
}
export { ConversationList };
