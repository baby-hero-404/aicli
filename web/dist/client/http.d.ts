import { ApiError, ClientOptions } from "./types.js";
/** @internal The authenticated fetch and JSON helpers both API clients share. */
export declare function makeHttp(options: ClientOptions): {
  request: (path: string, init: RequestInit) => Promise<Response>;
  json: <T>(path: string, init: RequestInit) => Promise<{
    data: T;
    res: Response;
  }>;
  empty: (path: string, init: RequestInit) => Promise<void>;
  withBody: (method: string, body: unknown, signal?: AbortSignal) => RequestInit;
  post: (body: unknown, signal?: AbortSignal) => RequestInit;
  get: (signal?: AbortSignal) => RequestInit;
};
/** Turns an error response into an ApiError, using the server's error envelope when present. */
export declare function readError(res: Response): Promise<ApiError>;