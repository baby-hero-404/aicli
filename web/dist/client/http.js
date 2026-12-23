import { ApiError } from "./types.js";
// src/client/http.ts
/** @internal The authenticated fetch and JSON helpers both API clients share. */
function makeHttp(options) {
	const base = options.baseUrl.replace(/\/+$/, "");
	const doFetch = options.fetch ?? ((input, init) => globalThis.fetch(input, init));
	async function request(path, init) {
		const extra = options.getHeaders ? await options.getHeaders() : {};
		const headers = new Headers(init.headers);
		for (const [k, v] of Object.entries(extra)) headers.set(k, v);
		const req = {
			...init,
			headers
		};
		if (options.credentials) req.credentials = options.credentials;
		return doFetch(base + path, req);
	}
	async function json(path, init) {
		const res = await request(path, init);
		if (!res.ok) throw await readError(res);
		return {
			data: await res.json(),
			res
		};
	}
	/** A request whose answer has no body worth reading (204, 202). */
	async function empty(path, init) {
		const res = await request(path, init);
		if (!res.ok) throw await readError(res);
	}
	const withBody = (method, body, signal) => ({
		method,
		headers: {
			"Content-Type": "application/json",
			Accept: "application/json"
		},
		body: JSON.stringify(body),
		...signal ? { signal } : {}
	});
	const post = (body, signal) => withBody("POST", body, signal);
	const get = (signal) => ({
		method: "GET",
		headers: { Accept: "application/json" },
		...signal ? { signal } : {}
	});
	return {
		request,
		json,
		empty,
		withBody,
		post,
		get
	};
}
/** Turns an error response into an ApiError, using the server's error envelope when present. */
async function readError(res) {
	let code = "http_" + res.status;
	let message = res.statusText || "request failed";
	let requestId = res.headers.get("X-Request-ID") ?? void 0;
	let attempts;
	try {
		const body = await res.json();
		if (body.error?.code) code = body.error.code;
		if (body.error?.message) message = body.error.message;
		if (body.error?.requestId) requestId = body.error.requestId;
		if (Array.isArray(body.attempts)) attempts = body.attempts;
	} catch {}
	const wait = Number(res.headers.get("Retry-After") ?? "");
	return new ApiError(res.status, code, message, Number.isFinite(wait) && wait > 0 ? wait : void 0, requestId, attempts);
}
export { makeHttp, readError };
