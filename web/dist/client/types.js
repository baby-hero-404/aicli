// src/client/types.ts
/** The server answered with an error. `code` is the stable machine-readable reason. */
var ApiError = class extends Error {
	status;
	code;
	/** When trying again may help, if the server said so. */
	retryAfterSeconds;
	constructor(status, code, message, retryAfterSeconds) {
		super(message);
		this.name = "ApiError";
		this.status = status;
		this.code = code;
		if (retryAfterSeconds !== void 0) this.retryAfterSeconds = retryAfterSeconds;
	}
};
export { ApiError };
