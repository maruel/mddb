// Drives the production asynchronous native frontend-tool envelope in built-browser host journeys.

import type { APIRequestContext, Page } from "@playwright/test";
import { installFakeVoiceTransport, type FakeVoiceTransportFixture } from "@gomodedev/gomode/web/VoicePlaywright";
import { expect, installAuthBridge } from "./helpers";

export interface NativeInvocation {
  document: string;
  token: string;
  scope: string;
  invocation: string;
  sessionID?: string;
}
export interface NativeResult extends NativeInvocation {
  result: Record<string, unknown>;
}
interface NativeReadiness {
  document: string;
  token: string;
  scope: string;
  ready: boolean;
  tools: Array<{ name: string }>;
  voiceSessionVersion?: number;
  voiceSessionPrepared?: string | null;
}
interface NativeFixture {
  readiness: NativeReadiness[];
  results: NativeResult[];
  sessionID: string | null;
}
declare global {
  interface Window {
    nativeToolFixture: NativeFixture;
  }
}

export async function installNativeTools(page: Page, request: APIRequestContext, sessionID?: string) {
  const manifest = await request.get("/.well-known/gomode.json");
  expect(manifest.ok()).toBe(true);
  expect(await manifest.json()).toMatchObject({ apiVersion: 1, webShell: { bridgeVersion: 3 } });
  await installAuthBridge(page, {
    document: "focus-document",
    token: "identity-",
    appendRequest: true,
    voiceConnected: true,
    voiceSessionVersion: sessionID === undefined ? undefined : 1,
  });
  await page.addInitScript((initialSessionID) => {
    const fixture: NativeFixture = { readiness: [], results: [], sessionID: initialSessionID ?? null };
    const readiness: { onmessage?: ((event: { data: string }) => void) | null; postMessage(message: string): void } = {
      postMessage(message) {
        const value: NativeReadiness = JSON.parse(message);
        fixture.readiness.push(value);
        if (value.ready && value.voiceSessionVersion === 1)
          queueMicrotask(() =>
            readiness.onmessage?.({
              data: JSON.stringify({ ...value, sessionID: fixture.sessionID }),
            }),
          );
      },
    };
    Object.assign(window, {
      nativeToolFixture: fixture,
      gomodeFrontendReadiness: readiness,
      gomodeFrontendToolResult: { postMessage: (message: string) => fixture.results.push(JSON.parse(message)) },
    });
  }, sessionID);
}

export async function changeNativeVoiceSession(page: Page, sessionID: string | null) {
  await page.evaluate((nextSessionID) => {
    const fixture = window.nativeToolFixture;
    fixture.sessionID = nextSessionID;
    const bound = fixture.readiness.at(-1);
    const bridge = (window as unknown as { gomodeFrontendReadiness: { onmessage(event: { data: string }): void } })
      .gomodeFrontendReadiness;
    bridge.onmessage({ data: JSON.stringify({ ...bound, sessionID: nextSessionID }) });
  }, sessionID);
}

export async function waitNativeReady(page: Page) {
  // Initial preparation includes first-workspace provisioning and canonical roots.
  await expect
    .poll(() => page.evaluate(() => window.nativeToolFixture.readiness.slice(-1)[0]), { timeout: 15000 })
    .toMatchObject({ ready: true, tools: [{ name: "focus_node" }] });
}

export async function invokeNativeFocus(
  page: Page,
  nodeId: unknown,
  invocation: string,
  sessionID: string | null,
): Promise<NativeInvocation> {
  return page.evaluate(
    ({ id, call, conversation }) => {
      const ready = window.nativeToolFixture.readiness.slice(-1)[0];
      if (!ready?.ready) throw new Error("Frontend preparation is incomplete");
      const envelope = {
        document: ready.document,
        token: ready.token,
        scope: ready.scope,
        invocation: call,
        ...(conversation === null ? {} : { sessionID: conversation }),
      };
      const host = window as unknown as {
        dispatchGoModeVoiceTool(request: NativeInvocation & { name: string; args: Record<string, unknown> }): void;
      };
      host.dispatchGoModeVoiceTool({ ...envelope, name: "focus_node", args: { nodeId: id } });
      return envelope;
    },
    { id: nodeId, call: invocation, conversation: sessionID },
  );
}

export async function nativeResult(page: Page, invocation: string): Promise<Record<string, unknown>> {
  await expect
    .poll(() =>
      page.evaluate((call) => window.nativeToolFixture.results.find((entry) => entry.invocation === call), invocation),
    )
    .toBeDefined();
  return page.evaluate(
    (call) => window.nativeToolFixture.results.find((entry) => entry.invocation === call)!.result,
    invocation,
  );
}
export async function cancelNativeFocus(page: Page, envelope: NativeInvocation) {
  await page.evaluate((request) => {
    (window as unknown as { cancelGoModeVoiceTool(request: NativeInvocation): void }).cancelGoModeVoiceTool(request);
  }, envelope);
}

export function gate() {
  let resolve!: () => void;
  const promise = new Promise<void>((complete) => {
    resolve = complete;
  });
  return { promise, resolve };
}

declare global {
  interface Window {
    browserToolFixture: FakeVoiceTransportFixture;
  }
}

/** Replace only the WebRTC peer and control-WebSocket boundary; speech capture and the Go Mode runtime remain real. */
export async function installBrowserTools(page: Page) {
  await installFakeVoiceTransport(page, "browserToolFixture");
  await page.addInitScript(() => {
    localStorage.setItem("mddb_pwa_dismissed", new Date().toISOString());
  });
  await page.route("**/.well-known/gomode.json", async (route) => {
    const response = await route.fetch();
    const manifest = await response.json();
    manifest.webShell.voiceGateway = { url: "/" };
    await route.fulfill({ response, json: manifest });
  });
}

export async function browserFocus(page: Page, nodeId: string, id: string) {
  await page.evaluate((frame) => window.browserToolFixture.receive(frame), {
    kind: "tool.call",
    id,
    name: "focus_node",
    args: { nodeId },
  });
}
export async function browserResult(page: Page, id: string): Promise<Record<string, unknown>> {
  await expect
    .poll(() =>
      page.evaluate(
        (call) => window.browserToolFixture.sent.find((entry) => entry.kind === "tool.result" && entry.id === call),
        id,
      ),
    )
    .toBeDefined();
  return page.evaluate(
    (call) =>
      window.browserToolFixture.sent.find((entry) => entry.kind === "tool.result" && entry.id === call)!
        .result as Record<string, unknown>,
    id,
  );
}
