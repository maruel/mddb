// Tests in-place identity re-reads and the logout-recovery fallbacks when revoking the browser session fails.

import { afterEach, beforeEach, describe, it } from "node:test";
import { createEffect } from "solid-js";
import { cleanup, render } from "@solidjs/testing-library";
import { expect, vi, waitFor } from "@tests/expect";
import { sessionFromMe } from "@tests/session";
import { wireResponse } from "@tests/wire";
import type { UserResponse } from "@sdk/types.gen";
import { I18nProvider } from "../i18n";
import { AuthProvider, useAuth } from "./AuthContext";

const account = {
  id: "account-a",
  email: "account-a@example.com",
  name: "Account A",
  session_id: "session-a",
  settings: { theme: "system", language: "en" },
  created: new Date(0),
  modified: new Date(0),
} satisfies UserResponse;
const messages: Record<string, unknown>[] = [];
// Queued /auth/me responses: served to identity probes in the order they arrive.
let responses: Array<Response | Error> = [];
// Queued /auth/browser/logout responses.
let logoutResponses: Array<Response | Error> = [];
let auth: ReturnType<typeof useAuth> | null = null;
// Each session a mounted view saw: null while signed out, "loading" while the identity is unknown.
const views: Array<string | null> = [];

function nextResponse(queue: Array<Response | Error>): Response {
  const response = queue.shift();
  if (response instanceof Error) throw response;
  if (!response) throw new Error("No cookie identity response queued");
  return response;
}

function currentAuth(): ReturnType<typeof useAuth> {
  if (auth === null) throw new Error("Auth context did not render");
  return auth;
}

function Probe() {
  const value = useAuth();
  auth = value;
  createEffect(() => views.push(value.ready() ? (value.user()?.session_id ?? null) : "loading"));
  return null;
}

function mount() {
  render(() => (
    <I18nProvider initialLocale="en">
      <AuthProvider>
        <Probe />
      </AuthProvider>
    </I18nProvider>
  ));
}

describe("AuthContext", () => {
  beforeEach(() => {
    messages.length = 0;
    views.length = 0;
    responses = [];
    logoutResponses = [];
    window.goModeFrontendDocument = Promise.resolve("auth-document");
    window.gomodeAuth = {
      postMessage(message) {
        const { frontendDocument, frontendRequest, ...authFields } = JSON.parse(message) as Record<string, unknown>;
        expect(frontendDocument).toBe("auth-document");
        expect(typeof frontendRequest).toBe("string");
        messages.push(authFields);
      },
    };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      if (url === "/api/mddb/v1/auth/browser/logout") return nextResponse(logoutResponses);
      if (url === "/api/mddb/v1/auth/session") return sessionFromMe(nextResponse(responses));
      expect(url).toBe("/api/mddb/v1/auth/me");
      return nextResponse(responses);
    });
  });

  afterEach(() => {
    cleanup();
    auth = null;
    delete window.goModeFrontendDocument;
    delete window.gomodeAuth;
    vi.restoreAllMocks();
  });

  it("re-reads a changed account or session in place", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    const epoch = currentAuth().identity();
    const published = messages.length;
    responses.push(wireResponse({ ...account, session_id: "session-b" }));
    responses.push(wireResponse({ ...account, id: "account-b", name: "Account B", session_id: "session-c" }));

    await currentAuth().refreshUser();
    await currentAuth().refreshUser();
    expect(views).toEqual(["loading", "session-a", "session-b", "session-c"]);
    expect(currentAuth().user()?.id).toBe("account-b");
    expect(currentAuth().identity()).toBe(epoch + 2);
    expect(messages.slice(published)).toEqual([
      { authChanging: true },
      { authChanged: true, nativeAccess: true },
      { authChanging: true },
      { authChanged: true, nativeAccess: true },
    ]);
  });

  it("re-reads another tab's sign-in in place and ignores a sign-out it already shows", async () => {
    responses.push(Response.json({ error: { code: "UNAUTHORIZED", message: "gone" } }, { status: 401 }));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    const published = messages.length;
    responses.push(Response.json({ error: { code: "UNAUTHORIZED", message: "gone" } }, { status: 401 }));
    responses.push(wireResponse(account));
    for (const expected of [null, "session-a"]) {
      // jsdom's StorageEvent is not global here; the listener reads only key and storageArea.
      window.dispatchEvent(
        Object.assign(new Event("storage"), { key: "mddb_auth_changed", storageArea: localStorage }),
      );
      await waitFor(() => expect(views.at(-1)).toBe(expected));
      await waitFor(() => expect(responses).toHaveLength(expected === null ? 1 : 0));
    }
    expect(views).toEqual(["loading", null, "session-a"]);
    expect(messages.slice(published)).toEqual([{ authChanging: true }, { authChanged: true, nativeAccess: true }]);
  });

  it("re-reads an unchanged session without an identity change", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    const epoch = currentAuth().identity();
    const published = messages.length;
    responses.push(wireResponse({ ...account, name: "Renamed" }));

    await currentAuth().refreshUser();
    expect(currentAuth().user()?.name).toBe("Renamed");
    expect(currentAuth().identity()).toBe(epoch);
    expect(messages.length).toBe(published);
  });

  it("re-reads a refused session as signed out in place", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    const published = messages.length;
    responses.push(Response.json({ error: { code: "UNAUTHORIZED", message: "gone" } }, { status: 401 }));

    await currentAuth().refreshUser();
    expect(views).toEqual(["loading", "session-a", null]);
    expect(messages.slice(published)).toEqual([{ authChanging: true }, { authChanged: true, nativeAccess: false }]);
  });

  it("keeps the recovered account when revoking the browser session fails", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    vi.spyOn(console, "error").mockImplementation(() => {});
    logoutResponses.push(Response.json({ error: { code: "BAD_REQUEST", message: "revoke failed" } }, { status: 400 }));
    responses.push(wireResponse({ ...account, session_id: "session-b" }));

    await expect(currentAuth().logout()).rejects.toThrow("revoke failed");
    expect(currentAuth().ready()).toBe(true);
    expect(currentAuth().user()?.session_id).toBe("session-b");
    expect(document.querySelector('[role="alert"]')?.textContent).toBe("Sign-out failed. Try again.");
  });

  it("restores an unchanged session after a failed revocation", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    vi.spyOn(console, "error").mockImplementation(() => {});
    const published = messages.length;
    logoutResponses.push(Response.json({ error: { code: "BAD_REQUEST", message: "revoke failed" } }, { status: 400 }));
    responses.push(wireResponse(account));

    await expect(currentAuth().logout()).rejects.toThrow("revoke failed");
    expect(currentAuth().ready()).toBe(true);
    expect(currentAuth().user()?.session_id).toBe("session-a");
    expect(messages.slice(published)).toEqual([{ authChanging: true }, { authChanged: true, nativeAccess: true }]);
  });

  it("adopts a different account after a failed revocation", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    vi.spyOn(console, "error").mockImplementation(() => {});
    logoutResponses.push(Response.json({ error: { code: "BAD_REQUEST", message: "revoke failed" } }, { status: 400 }));
    responses.push(wireResponse({ ...account, id: "account-b", session_id: "session-b" }));

    await expect(currentAuth().logout()).rejects.toThrow("revoke failed");
    expect(currentAuth().ready()).toBe(true);
    expect(currentAuth().user()?.id).toBe("account-b");
    expect(currentAuth().user()?.session_id).toBe("session-b");
  });

  it("settles signed out when revocation recovery is unreachable", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    vi.spyOn(console, "error").mockImplementation(() => {});
    logoutResponses.push(Response.json({ error: { code: "BAD_REQUEST", message: "revoke failed" } }, { status: 400 }));
    responses.push(new Error("network unavailable"));

    await expect(currentAuth().logout()).rejects.toThrow("revoke failed");
    expect(currentAuth().ready()).toBe(true);
    expect(currentAuth().user()).toBeNull();
  });

  it("settles signed out when revocation fails and no cookie identity resolves", async () => {
    responses.push(wireResponse(account));
    mount();
    await waitFor(() => expect(currentAuth().ready()).toBe(true));
    vi.spyOn(console, "error").mockImplementation(() => {});
    logoutResponses.push(Response.json({ error: { code: "BAD_REQUEST", message: "revoke failed" } }, { status: 400 }));
    responses.push(Response.json({ error: { code: "UNAUTHORIZED", message: "gone" } }, { status: 401 }));

    await expect(currentAuth().logout()).rejects.toThrow("revoke failed");
    expect(currentAuth().ready()).toBe(true);
    expect(currentAuth().user()).toBeNull();
    expect(document.querySelector('[role="alert"]')?.textContent).toBe("Sign-out failed. Try again.");
  });
});
