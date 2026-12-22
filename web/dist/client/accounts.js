import { makeHttp } from "./http.js";
// src/client/accounts.ts
/** Creates a client for transport/accountapi mounted at `options.baseUrl`. */
function createAccountsClient(options) {
	const { json, empty, withBody, post, get } = makeHttp(options);
	const enc = encodeURIComponent;
	const sig = (signal) => signal ? { signal } : {};
	return {
		options,
		providers: async (signal) => (await json("/providers", get(signal))).data.items,
		list: async (signal) => (await json("/accounts", get(signal))).data,
		models: async (signal) => (await json("/models", get(signal))).data,
		refreshModels: async (id, signal) => (await json(`/accounts/${enc(id)}/discovery`, {
			method: "POST",
			...sig(signal)
		})).data,
		create: async (input, signal) => (await json("/accounts", post(input, signal))).data,
		update: async (id, patch, signal) => (await json(`/accounts/${enc(id)}`, withBody("PATCH", patch, signal))).data,
		replaceCredentials: async (id, login, signal) => (await json(`/accounts/${enc(id)}/credentials`, withBody("PUT", login, signal))).data,
		reorder: async (ids, signal) => (await json("/accounts/reorder", post({ ids }, signal))).data.items,
		remove: (id, opts = {}, signal) => empty(`/accounts/${enc(id)}${opts.force ? "?force=1" : ""}`, {
			method: "DELETE",
			...sig(signal)
		}),
		check: async (id, signal) => (await json(`/accounts/${enc(id)}/check`, {
			method: "POST",
			...sig(signal)
		})).data.status,
		clearCooldown: async (id, signal) => (await json(`/accounts/${enc(id)}/clear-cooldown`, {
			method: "POST",
			...sig(signal)
		})).data,
		loginTicket: async (input, signal) => (await json("/login/ticket", post(input, signal))).data
	};
}
export { createAccountsClient };
