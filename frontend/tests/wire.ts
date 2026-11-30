// Test support that encodes API responses as the server writes them.

/** Returns a JSON response holding each Date of body as seconds since the Unix epoch, as the server writes times. */
export function wireResponse(body: unknown, init?: ResponseInit): Response {
  const text = JSON.stringify(body, function (this: Record<string, unknown>, key: string, value: unknown) {
    const raw = this[key];
    return raw instanceof Date ? raw.getTime() / 1000 : value;
  });
  return Response.json(JSON.parse(text) as unknown, init);
}
