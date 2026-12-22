import { ApiError, type ClientOptions } from "./types";

/** @internal The authenticated fetch and JSON helpers both API clients share. */
export function makeHttp(options: ClientOptions) {
  const base = options.baseUrl.replace(/\/+$/, "");
  const doFetch = options.fetch ?? ((input, init) => globalThis.fetch(input, init));

  async function request(path: string, init: RequestInit): Promise<Response> {
    const extra = options.getHeaders ? await options.getHeaders() : {};
    const headers = new Headers(init.headers);
    for (const [k, v] of Object.entries(extra)) headers.set(k, v);
    const req: RequestInit = { ...init, headers };
    if (options.credentials) req.credentials = options.credentials;
    return doFetch(base + path, req);
  }

  async function json<T>(path: string, init: RequestInit): Promise<{ data: T; res: Response }> {
    const res = await request(path, init);
    if (!res.ok) throw await readError(res);
    return { data: (await res.json()) as T, res };
  }

  /** A request whose answer has no body worth reading (204, 202). */
  async function empty(path: string, init: RequestInit): Promise<void> {
    const res = await request(path, init);
    if (!res.ok) throw await readError(res);
  }

  const withBody = (method: string, body: unknown, signal?: AbortSignal): RequestInit => ({
    method,
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(body),
    ...(signal ? { signal } : {}),
  });
  const post = (body: unknown, signal?: AbortSignal): RequestInit => withBody("POST", body, signal);
  const get = (signal?: AbortSignal): RequestInit => ({
    method: "GET",
    headers: { Accept: "application/json" },
    ...(signal ? { signal } : {}),
  });
  return { request, json, empty, withBody, post, get };
}

/** Turns an error response into an ApiError, using the server's error envelope when present. */
export async function readError(res: Response): Promise<ApiError> {
  let code = "http_" + res.status;
  let message = res.statusText || "request failed";
  try {
    const body = (await res.json()) as { error?: { code?: string; message?: string } };
    if (body.error?.code) code = body.error.code;
    if (body.error?.message) message = body.error.message;
  } catch {
    /* not JSON: keep the defaults */
  }
  const wait = Number(res.headers.get("Retry-After") ?? "");
  return new ApiError(res.status, code, message, Number.isFinite(wait) && wait > 0 ? wait : undefined);
}
