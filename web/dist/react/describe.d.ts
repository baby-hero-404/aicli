/**
 * A user-facing sentence for an error; details of unexpected failures are not shown. When the server or
 * its routing failed, the request ID follows, so that the user can pass it on.
 */
export declare function describe(err: unknown): string;
/** describe for requests that are not about one conversation. */
export declare function describeRequest(err: unknown): string;