// src/client/types.ts
/** The server answered with an error. `code` is the stable machine-readable reason. */
var ApiError = class extends Error {
	status;
	code;
	/** When trying again may help, if the server said so. */
	retryAfterSeconds;
	/** The ID under which the server logged the request: what an operator needs to look into it. */
	requestId;
	/** What was started before it failed, for AicliClient.ask and run. */
	attempts;
	constructor(status, code, message, retryAfterSeconds, requestId, attempts) {
		super(message);
		this.name = "ApiError";
		this.status = status;
		this.code = code;
		if (retryAfterSeconds !== void 0) this.retryAfterSeconds = retryAfterSeconds;
		if (requestId) this.requestId = requestId;
		if (attempts) this.attempts = attempts;
	}
};
export { ApiError };
