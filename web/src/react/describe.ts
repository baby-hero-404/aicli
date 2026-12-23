import { ApiError } from "../client";
import { failureMessage, kindMessage, withRequestId } from "./model";

/**
 * A user-facing sentence for an error; details of unexpected failures are not shown. When the server or
 * its routing failed, the request ID follows, so that the user can pass it on.
 */
export function describe(err: unknown): string {
  const text = sentence(err);
  if (!(err instanceof ApiError)) return text;
  const routing = err.code === "quota_exhausted" || kindMessage(err.code) !== undefined;
  return err.status >= 500 || routing ? withRequestId(text, err.requestId) : text;
}

function sentence(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case "turn_in_progress":
        return "A message is already being processed. Wait for it to finish.";
      case "rate_limited":
        return "You are sending too fast. Wait a moment and try again.";
      case "not_resumable":
        return "This conversation can no longer be continued.";
      case "message_too_large":
        return "That message is too long.";
      case "unauthenticated":
        return "You are signed out. Sign in again to continue.";
      case "not_found":
      case "forbidden":
        return "This conversation does not exist, or you do not have access to it.";
      case "turn_not_running":
        return "The turn had already finished.";
      case "quota_exhausted":
        return failureMessage(err.code, err.retryAfterSeconds);
      default:
        return kindMessage(err.code) ?? (err.status >= 500 ? "The server had a problem. Try again in a moment." : err.message);
    }
  }
  return "Something went wrong. Check your connection and try again.";
}

/** describe for requests that are not about one conversation. */
export function describeRequest(err: unknown): string {
  if (err instanceof ApiError && err.code === "forbidden") return "You are not allowed to do this.";
  if (err instanceof ApiError && err.code === "not_found") return "The server does not offer this.";
  return describe(err);
}
