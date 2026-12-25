// src/react/model.ts
/**
* Appends an event to an ordered list. An event whose seq is not above the last one is a
* duplicate (a reconnect replayed it) and leaves the list untouched, same reference.
*/
function addEvent(events, e) {
	const last = events[events.length - 1];
	if (last && e.seq <= last.seq) return events;
	return [...events, e];
}
/** Groups events into turns, in the order the turns started. Events without a turn are skipped. */
function buildTurns(events) {
	const turns = [];
	const byId = /* @__PURE__ */ new Map();
	const afterTool = /* @__PURE__ */ new Set();
	for (const e of events) {
		if (!e.turnId) continue;
		let t = byId.get(e.turnId);
		if (!t) {
			t = {
				id: e.turnId,
				assistant: "",
				tools: [],
				status: "running"
			};
			byId.set(e.turnId, t);
			turns.push(t);
		}
		switch (e.kind) {
			case "user.message":
				t.user = e.text ?? "";
				if (e.meta?.request_id) t.requestId = e.meta.request_id;
				break;
			case "assistant.text":
				if (afterTool.delete(e.turnId) && t.assistant) t.assistant += "\n\n";
				t.assistant += e.text ?? "";
				break;
			case "tool.use":
				afterTool.add(e.turnId);
				t.tools.push({
					name: e.tool?.name ?? "tool",
					...e.tool?.summary ? { summary: e.tool.summary } : {},
					done: false
				});
				break;
			case "tool.result": {
				const name = e.tool?.name;
				const open = [...t.tools].reverse().find((x) => !x.done && x.name === (name ?? x.name));
				if (open) {
					open.done = true;
					if (e.tool?.summary) open.summary = e.tool.summary;
					if (e.tool?.isError) open.isError = true;
					if (e.tool?.denied) open.denied = true;
				} else if (e.tool?.denied && name) {
					const prev = [...t.tools].reverse().find((x) => x.name === name);
					if (prev) {
						prev.denied = true;
						if (e.tool.isError) prev.isError = true;
					} else t.tools.push({
						name,
						...e.tool.summary ? { summary: e.tool.summary } : {},
						done: true,
						...e.tool.isError ? { isError: true } : {},
						denied: true
					});
				}
				break;
			}
			case "turn.completed": {
				t.status = "completed";
				const usage = parseUsage(e.meta);
				if (usage) t.usage = usage;
				const route = parseRoute(e.meta);
				if (route) t.route = route;
				if (e.meta?.history) t.history = e.meta.history;
				break;
			}
			case "turn.cancelled":
				t.status = "cancelled";
				break;
			case "turn.failed": {
				t.status = "failed";
				if (e.meta?.history) t.history = e.meta.history;
				if (e.meta?.failure) t.failure = e.meta.failure;
				if (e.meta?.reason) t.reason = e.meta.reason;
				const secs = Number(e.meta?.retry_after_seconds);
				if (Number.isFinite(secs) && secs > 0) t.retryAfterSeconds = secs;
				break;
			}
		}
	}
	return turns;
}
/** The turn that is still running, if any. */
function runningTurn(turns) {
	return turns.find((t) => t.status === "running");
}
/** True when a turn failed because the CLI session is gone: the conversation can only be read. */
function sessionExpired(turns) {
	return turns.some((t) => t.failure === "session_expired");
}
/** Sentences for the error kinds of a server that chooses routes; the same whether a request or a turn failed. */
const KINDS = {
	choice_expired: "The available models have changed. Check your choice and send again.",
	selection_conflict: "These choices do not go together. Change one of them.",
	no_eligible_route: "Nothing that you may use matches these choices.",
	unsupported_capability: "The chosen provider cannot do this. Choose another one.",
	unsupported_effort: "The chosen model does not have this effort level.",
	model_unavailable: "The chosen model is not available any more. Choose another one.",
	login_unavailable: "The AI login needed for this cannot be used now. Try another provider or a new conversation, or ask an administrator.",
	attempts_exhausted: "Several accounts were tried and none could answer.",
	busy: "All accounts are in use right now. Try again in a moment.",
	catalog_unavailable: "There is no usable list of models yet. Refresh the models of an account, then try again.",
	summary_unavailable: "The conversation could not be summarized, so it was not moved.",
	transfer_refused: "This conversation cannot be moved safely. It stays where it is. Start a new conversation to use another provider or login.",
	auth_failed: "The AI account needs to sign in again.",
	cli_failed: "The AI tool failed. Its output is not shown here.",
	output_limit: "The answer was too long and was stopped.",
	timeout: "It took too long and was stopped.",
	conflict: "Something changed in the meantime. Reload and try again."
};
/** The sentence for an error kind, or undefined for a code that is none. */
function kindMessage(code) {
	return Object.hasOwn(KINDS, code) ? KINDS[code] : void 0;
}
/** A short, user-facing sentence for a failure code. */
function failureMessage(code, retryAfterSeconds) {
	switch (code) {
		case "quota_exhausted":
		case "quota_exceeded": return retryAfterSeconds ? `The AI usage quota is used up. It should be available again in about ${formatDuration(retryAfterSeconds)}.` : "The AI usage quota is used up.";
		case "auth_invalid": return "The AI account needs to sign in again.";
		case "awaiting_input": return "The assistant stopped to ask a question that cannot be answered here. Try rephrasing your request.";
		case "session_expired": return "This conversation can no longer be continued. You can still read and export it.";
		case "interrupted": return "The turn was interrupted. Send your message again.";
		case "no_account": return "No AI account you may use has a working login. Add one or ask an administrator.";
		default: return code && kindMessage(code) || "The run failed.";
	}
}
/** Adds the ID that lets an operator find the request in the server's log. */
function withRequestId(text, requestId) {
	return requestId ? `${text} (Request ID: ${requestId})` : text;
}
/** What the reader should know about a new session that was not told every message word for word. */
function historyNote(t) {
	switch (t.history) {
		case "summary": return "A new session began here. It got a summary of the older messages and the latest ones in full.";
		case "partial": return "A new session began here. It did not get the older messages: they were too long and could not be summarized.";
		default: return;
	}
}
/** The sentence for a failed turn. The request ID follows, unless the user is the one who can help. */
function turnFailure(t) {
	const own = t.failure === "awaiting_input" || t.failure === "session_expired";
	return withRequestId(failureMessage(t.failure, t.retryAfterSeconds), own ? void 0 : t.requestId);
}
/** Adds the model the CLI said it ran to name, when that is not the one it was asked for. */
function withReported(name, rawModel, reportedModel) {
	return name && reportedModel && reportedModel !== rawModel ? `${name}, answered by ${reportedModel}` : name;
}
/** One line for a route: provider, model and effort. */
function describeRoute(r) {
	const model = r.model && r.model !== r.rawModel ? `${r.model} (${r.rawModel})` : r.rawModel;
	return [
		r.provider,
		withReported(model, r.rawModel, r.reportedModel),
		r.effort || r.rawEffort
	].filter(Boolean).join(" · ");
}
function parseRoute(meta) {
	if (!meta?.provider || !meta.raw_model) return void 0;
	return {
		provider: meta.provider,
		rawModel: meta.raw_model,
		...meta.model ? { model: meta.model } : {},
		...meta.tier ? { tier: meta.tier } : {},
		...meta.effort ? { rawEffort: meta.effort } : {},
		...meta.reported_model ? { reportedModel: meta.reported_model } : {}
	};
}
function parseUsage(meta) {
	if (!meta) return void 0;
	const num = (k) => {
		const raw = meta[k];
		if (raw === void 0 || raw === "") return void 0;
		const n = Number(raw);
		return Number.isFinite(n) && n >= 0 ? n : void 0;
	};
	const inputTokens = num("input_tokens");
	const outputTokens = num("output_tokens");
	const totalTokens = num("total_tokens");
	if (inputTokens === void 0 && outputTokens === void 0 && totalTokens === void 0) return void 0;
	return {
		...inputTokens !== void 0 ? { inputTokens } : {},
		...outputTokens !== void 0 ? { outputTokens } : {},
		...totalTokens !== void 0 ? { totalTokens } : {}
	};
}
function formatDuration(seconds) {
	if (seconds < 90) return `${Math.round(seconds)} seconds`;
	if (seconds < 5400) return `${Math.round(seconds / 60)} minutes`;
	return `${Math.round(seconds / 3600)} hours`;
}
export { addEvent, buildTurns, describeRoute, failureMessage, historyNote, kindMessage, runningTurn, sessionExpired, turnFailure, withReported, withRequestId };
