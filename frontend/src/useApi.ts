// Creates authenticated API clients with cancellable transport retries and UI write correlation.

import { fetchServer, retryAfterMs, validatedClient } from "@gomodedev/gomode/web/Errors";
import { createApiClient, APIError, type FetchFn } from "@sdk/api.gen";

export { APIError };

// Keep recent UI writes so SSE echoes are recognized before and after their HTTP
// responses. This is bounded per document and does not register MCP requests.
const localWriteRequestIDs = new Set<string>();
const MAX_LOCAL_WRITE_REQUESTS = 1024;

/**
 * Registers one UI write by its X-Request-ID, which also correlates its change events. A generated
 * client call already carries one; a raw request, such as an upload, gets 16 random bytes in unpadded
 * base64url, the generated clients' format.
 */
export function localWriteHeaders(input: HeadersInit | undefined): Headers {
  const headers = new Headers(input);
  let id = headers.get("X-Request-ID");
  if (!id) {
    id = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(16))))
      .replace(/\+/g, "-")
      .replace(/\//g, "_")
      .replace(/=+$/, "");
    headers.set("X-Request-ID", id);
  }
  localWriteRequestIDs.add(id);
  if (localWriteRequestIDs.size > MAX_LOCAL_WRITE_REQUESTS) {
    const oldest = localWriteRequestIDs.values().next().value;
    if (oldest !== undefined) localWriteRequestIDs.delete(oldest);
  }
  return headers;
}

/** Reports whether this document's UI owns the write identified by an event. */
export function isLocalWriteRequest(id: string | undefined): boolean {
  return id !== undefined && localWriteRequestIDs.has(id);
}

/** The generated API client. */
export type Api = ReturnType<typeof createApiClient>;

/**
 * Returns the generated client whose calls, including those of its org and ws scopes, send through fetchFn and
 * reject an answer that fails the client's validation with Go Mode's InvalidResponseError.
 */
export function validatedApiClient(fetchFn: FetchFn): Api {
  // validatedClient wraps the client's own methods; a scope's methods are those of the plain object it returns.
  return {
    ...validatedClient(createApiClient, fetchFn),
    org: (orgID: string) => validatedClient((scoped) => createApiClient(scoped).org(orgID), fetchFn),
    ws: (wsID: string) => validatedClient((scoped) => createApiClient(scoped).ws(wsID), fetchFn),
  };
}

/** Default retry configuration */
const RETRY_CONFIG = {
  maxRetries: 3,
  baseDelayMs: 1000,
  maxDelayMs: 30000,
};

/**
 * Retries a 429 only when it says when to retry: rate limit rejections carry Retry-After, while a
 * quota rejection has none and fails again until the quota changes. A read also retries a server
 * error. A write does not, since a server error can follow a committed write; a 429 refuses the write
 * before it runs.
 *
 * TODO: generated client writes carry an Idempotency-Key, but the backend does not yet replay a
 * retried key, so resending a write after a 502 or 504 could run it twice. Once the authenticated
 * wrappers in backend/internal/server/handler_wrapper.go replay by key, retry a keyed write's server
 * error too. The idempotency branch in the local gomode, mddb, and caic checkouts holds a
 * tested implementation: gomode httpserver/idempotency, its wiring, and a test that a retried page
 * create makes one page.
 */
function isRetryable(response: Response, method: string): boolean {
  if (response.status === 429) return response.headers.has("Retry-After");
  return (method === "GET" || method === "HEAD") && response.status >= 500 && response.status < 600;
}

/** Calculates delay for next retry with exponential backoff */
function getRetryDelay(attempt: number, retryAfter: number | null): number {
  if (retryAfter !== null) {
    return Math.min(retryAfter, RETRY_CONFIG.maxDelayMs);
  }
  // Exponential backoff: 1s, 2s, 4s...
  const delay = RETRY_CONFIG.baseDelayMs * Math.pow(2, attempt);
  return Math.min(delay, RETRY_CONFIG.maxDelayMs);
}

/** Wraps a fetch function with retries for rate limits and failed reads */
function withRetry(fetchFn: FetchFn): FetchFn {
  return async (url: string, init?: RequestInit): Promise<Response> => {
    const signal = init?.signal;
    const method = (init?.method ?? "GET").toUpperCase();
    let attempt = 0;
    for (;;) {
      signal?.throwIfAborted();
      const response = await fetchFn(url, init);
      signal?.throwIfAborted();
      if (!isRetryable(response, method) || attempt >= RETRY_CONFIG.maxRetries) {
        return response;
      }
      const delay = getRetryDelay(attempt, retryAfterMs(response.headers.get("Retry-After")));
      await response.body?.cancel();
      await waitForRetry(delay, signal);
      attempt++;
    }
  };
}

function waitForRetry(delay: number, signal: AbortSignal | null | undefined): Promise<void> {
  signal?.throwIfAborted();
  return new Promise((resolve, reject) => {
    const cancel = () => {
      clearTimeout(timer);
      // eslint-disable-next-line @typescript-eslint/prefer-promise-reject-errors -- AbortSignal and throwIfAborted preserve the caller's rejection reason.
      reject(signal?.reason);
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", cancel);
      resolve();
    }, delay);
    signal?.addEventListener("abort", cancel, { once: true });
  });
}

/**
 * Creates an authenticated fetch function for use with the API client.
 * @param onUnauthorized - Callback when a 401 response is received
 */
export function createAuthFetch(onUnauthorized?: () => void, expectedSession?: string): FetchFn {
  const baseFetch: FetchFn = async (url, init) => {
    const headers = new Headers(init?.headers);
    if (expectedSession) headers.set("X-MDDB-Session", expectedSession);
    const response = await fetchServer(url, { ...init, headers, credentials: "same-origin", cache: "no-store" });
    if (response.status === 401) onUnauthorized?.();
    return response;
  };
  return withRetry(baseFetch);
}

/**
 * Creates an API client with authentication.
 * @param onUnauthorized - Callback when a 401 response is received
 */
export function createApi(onUnauthorized?: () => void, expectedSession?: string): Api {
  const authFetch = createAuthFetch(onUnauthorized, expectedSession);
  return validatedApiClient((url, init) => {
    // Only the generated UI mutation methods own optimistic updates. Generic
    // authenticated fetches (including MCP transports) must remain observable.
    if (init?.method && ["DELETE", "PATCH", "POST", "PUT"].includes(init.method.toUpperCase())) {
      return authFetch(url, { ...init, headers: localWriteHeaders(init.headers) });
    }
    return authFetch(url, init);
  });
}
