// Test support that encodes API values as the server writes them.

/** Returns body as plain JSON with each Date as seconds since the Unix epoch, as the server writes times. */
export function wireJSON(body: unknown): unknown {
  const text = JSON.stringify(body, function (this: Record<string, unknown>, key: string, value: unknown) {
    const raw = this[key];
    return raw instanceof Date ? raw.getTime() / 1000 : value;
  });
  return JSON.parse(text) as unknown;
}

/** Returns a JSON response holding body as the server writes it. */
export function wireResponse(body: unknown, init?: ResponseInit): Response {
  return Response.json(wireJSON(body), init);
}
