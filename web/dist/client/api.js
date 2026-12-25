import { makeHttp, readError } from "./http.js";
// src/client/api.ts
/** Creates an API client. It never throws on construction. */
function createClient(options) {
	const { request, json, post, get, withBody } = makeHttp(options);
	const fail = async (res) => {
		throw await readError(res);
	};
	const enc = encodeURIComponent;
	const query = (params) => {
		const q = new URLSearchParams();
		for (const [k, v] of Object.entries(params)) if (v !== void 0) q.set(k, String(v));
		const s = q.toString();
		return s ? "?" + s : "";
	};
	return {
		options,
		request,
		profiles: { list: async (signal) => (await json("/profiles", get(signal))).data.items },
		choices: async (use, signal) => (await json("/models" + query({ for: use }), get(signal))).data,
		ask: async (input, signal) => (await json("/ask", post(input, signal))).data,
		run: async (input, signal) => (await json("/runs", post(input, signal))).data,
		settings: {
			get: async (scope, signal) => (await json(`/routing/${scope}`, get(signal))).data,
			update: async (scope, patch, signal) => (await json(`/routing/${scope}`, withBody("PATCH", patch, signal))).data
		},
		conversations: {
			switchProvider: async (id, selection, signal) => (await json(`/conversations/${enc(id)}/switch`, post({ selection }, signal))).data,
			switchLogin: async (id, signal) => (await json(`/conversations/${enc(id)}/switch`, post({ anotherLogin: true }, signal))).data,
			create: async (input, signal) => (await json("/conversations", post(input, signal))).data,
			list: async (input = {}, signal) => (await json("/conversations" + query({
				cursor: input.cursor,
				limit: input.limit
			}), get(signal))).data,
			get: async (id, signal) => (await json(`/conversations/${enc(id)}`, get(signal))).data
		},
		messages: { send: async (id, input, signal) => {
			const body = {
				message: input.message,
				clientMessageId: input.clientMessageId ?? newClientMessageId()
			};
			if (input.model) body.model = input.model;
			if (input.effort) body.effort = input.effort;
			if (input.selection && Object.keys(input.selection).length > 0) body.selection = input.selection;
			const { data, res } = await json(`/conversations/${enc(id)}/messages`, post(body, signal));
			return {
				turn: data,
				duplicate: res.status === 200
			};
		} },
		turns: { cancel: async (conversationId, turnId, signal) => {
			const res = await request(`/conversations/${enc(conversationId)}/turns/${enc(turnId)}/cancel`, {
				method: "POST",
				...signal ? { signal } : {}
			});
			if (!res.ok) await fail(res);
		} },
		events: { list: async (id, input = {}, signal) => (await json(`/conversations/${enc(id)}/events` + query({
			after: input.after,
			limit: input.limit
		}), get(signal))).data.items },
		exportFile: async (id, input, signal) => {
			const res = await request(`/conversations/${enc(id)}/export` + query({
				format: input.format,
				turnId: input.turnId
			}), {
				method: "GET",
				...signal ? { signal } : {}
			});
			if (!res.ok) return fail(res);
			const disposition = res.headers.get("Content-Disposition") ?? "";
			const filename = /filename="([^"]+)"/.exec(disposition)?.[1] ?? `conversation.${input.format}`;
			return {
				blob: await res.blob(),
				filename
			};
		}
	};
}
/** A fresh idempotency key: letters, digits, "-" and "_", at most 64 characters. */
function newClientMessageId() {
	const c = globalThis.crypto;
	if (typeof c?.randomUUID === "function") return c.randomUUID();
	const bytes = /* @__PURE__ */ new Uint8Array(16);
	c.getRandomValues(bytes);
	return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}
export { createClient, newClientMessageId, readError };
