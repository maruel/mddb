// Test fetch stub that serves routes, records requests, and fails a test whose requests and routes disagree.

import { expect } from "./expect";

type Respond = (url: string, init?: RequestInit) => Response | Promise<Response>;

interface Route {
  method: string;
  match: string | RegExp;
  respond: Respond;
  required: boolean;
  hits: number;
}

/**
 * Serves fetch requests from registered routes. Code under test often turns a failed request into a recoverable
 * error that its assertions cannot tell apart from the one they expect, so a mocked path that drifts from the
 * client's would pass silently. verify fails the test instead when a request reached no route, or a required route
 * received no request.
 */
export class FetchRoutes {
  /** Every request in order. */
  readonly calls: Array<{ method: string; url: string; init?: RequestInit }> = [];
  readonly #routes: Route[] = [];
  readonly #unexpected: string[] = [];
  readonly #fallback: Respond | undefined;

  /** fallback answers requests no route matches instead of failing the test. */
  constructor(fallback?: Respond) {
    this.#fallback = fallback;
  }

  /** Serves a request the test makes; verify fails when none reaches it. match is an exact URL or a pattern. */
  route(method: string, match: string | RegExp, respond: Respond): void {
    this.#routes.push({ method, match, respond, required: true, hits: 0 });
  }

  /** Serves a request the test may not make, such as one of a shared fixture. */
  serve(method: string, match: string | RegExp, respond: Respond): void {
    this.#routes.push({ method, match, respond, required: false, hits: 0 });
  }

  /** Registers each "METHOD url" key of table as a required route. */
  table(table: Record<string, Respond>): void {
    for (const [key, respond] of Object.entries(table)) {
      const [method, url] = key.split(" ", 2) as [string, string];
      this.route(method, url, respond);
    }
  }

  /** Reports whether a request with method reached url. */
  requested(method: string, url: string): boolean {
    return this.calls.some((call) => call.method === method && call.url === url);
  }

  /** Records a request no route serves and rejects it; for handwritten stubs. */
  unexpected(url: string, init?: RequestInit): never {
    const call = `${init?.method ?? "GET"} ${url}`;
    this.#unexpected.push(call);
    throw new Error(`Unexpected request ${call}`);
  }

  /** Answers a request from the first matching route, without recording it as a call. */
  async dispatch(url: string, init?: RequestInit): Promise<Response> {
    const method = init?.method ?? "GET";
    const route = this.#routes.find(
      (r) => r.method === method && (typeof r.match === "string" ? url === r.match : r.match.test(url)),
    );
    if (route) {
      route.hits++;
      return route.respond(url, init);
    }
    if (this.#fallback) return this.#fallback(url, init);
    return this.unexpected(url, init);
  }

  /** The fetch to install; records each request and dispatches it. */
  readonly fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    this.calls.push({ method: init?.method ?? "GET", url, init });
    return this.dispatch(url, init);
  }) as typeof fetch;

  /** Fails when a request reached no route or a required route received none. Call it after cleanup. */
  verify(): void {
    const unused = this.#routes.filter((r) => r.required && r.hits === 0).map((r) => `${r.method} ${String(r.match)}`);
    expect(this.#unexpected, "requests no route served").toEqual([]);
    expect(unused, "required routes no request reached").toEqual([]);
  }
}
