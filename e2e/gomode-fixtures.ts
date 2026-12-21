// Drives the production asynchronous native frontend-tool envelope in built-browser host journeys.

import type { APIRequestContext, Page } from "@playwright/test";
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

interface BrowserToolFixture {
  sent: Array<Record<string, unknown>>;
  receive(frame: Record<string, unknown>): void;
  peerCount: number;
  closed: boolean;
  tracks: MediaStreamTrack[];
}
declare global {
  interface Window {
    browserToolFixture: BrowserToolFixture;
  }
}

/** Replace only the WebRTC peer boundary; speech capture and the Go Mode runtime remain real. */
export async function installBrowserTools(page: Page) {
  await page.addInitScript(() => {
    const fixture: BrowserToolFixture = {
      sent: [],
      receive() {
        throw new Error("Voice transport is not connected");
      },
      peerCount: 0,
      closed: false,
      tracks: [],
    };
    window.browserToolFixture = fixture;
    const RealWebSocket = window.WebSocket;
    class FakeVoiceWebSocket extends EventTarget {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSING = 2;
      static readonly CLOSED = 3;
      readonly CONNECTING = 0;
      readonly OPEN = 1;
      readonly CLOSING = 2;
      readonly CLOSED = 3;
      readyState = 0;
      protocol = "gomode.session.v3";
      url: string;
      onopen: ((event: Event) => void) | null = null;
      onclose: ((event: CloseEvent) => void) | null = null;
      onmessage: ((event: MessageEvent<string>) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      constructor(url: string | URL) {
        super();
        this.url = String(url);
        fixture.receive = (frame) => this.receive(frame);
        setTimeout(() => {
          if (this.readyState !== 0) return;
          this.readyState = 1;
          const ev = new Event("open");
          this.onopen?.(ev);
          this.dispatchEvent(ev);
        }, 0);
      }
      send(raw: string) {
        const frame = JSON.parse(raw) as Record<string, unknown>;
        fixture.sent.push(frame);
        if (frame.kind === "session.setup") {
          queueMicrotask(() =>
            this.receive({ kind: "peer.plan", id: "fixture-plan", remote: "gateway", iceServers: [] }),
          );
        }
        if (frame.kind === "peer.offer") {
          queueMicrotask(() => {
            this.receive({ kind: "peer.answer", planID: frame.planID, sdp: "fixture-answer" });
            this.receive({ kind: "session.ready" });
          });
        }
        if (frame.kind === "session.close") {
          queueMicrotask(() => this.close(1000));
          return;
        }
        // Complete greeting and tool turns as a gateway with no generated
        // audio does. Quiet context received during a tool waits for turn idle.
        if (frame.kind === "user.message" || frame.kind === "tool.result")
          queueMicrotask(() => this.receive({ kind: "turn.status", state: "idle" }));
      }
      receive(frame: Record<string, unknown>) {
        const ev = new MessageEvent("message", { data: JSON.stringify(frame) });
        this.onmessage?.(ev);
        this.dispatchEvent(ev);
      }
      close(code?: number, reason?: string) {
        if (this.readyState === 3) return;
        this.readyState = 3;
        const ev = new CloseEvent("close", { code: code ?? 1000, reason: reason ?? "", wasClean: true });
        queueMicrotask(() => {
          this.onclose?.(ev);
          this.dispatchEvent(ev);
        });
      }
    }
    const PatchedWebSocket = new Proxy(RealWebSocket, {
      construct(target, args: [string | URL, (string | string[])?], newTarget) {
        const url = String(args[0]);
        if (url.includes("/api/voicegateway/v3/voice/session/browser")) return new FakeVoiceWebSocket(url);
        return Reflect.construct(target, args, newTarget);
      },
    });
    Object.defineProperty(window, "WebSocket", { value: PatchedWebSocket, configurable: true });
    class Peer extends EventTarget {
      iceGatheringState = "complete";
      connectionState = "connected";
      iceConnectionState = "connected";
      localDescription: RTCSessionDescriptionInit | null = null;
      constructor() {
        super();
        fixture.peerCount++;
        fixture.closed = false;
      }
      addTrack(track: MediaStreamTrack) {
        fixture.tracks.push(track);
      }
      getSenders() {
        return [];
      }
      async createOffer() {
        return {
          type: "offer",
          sdp: "v=0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=candidate:1 1 udp 2130706431 192.0.2.2 50000 typ host\r\n",
        };
      }
      async setLocalDescription(offer: RTCSessionDescriptionInit) {
        this.localDescription = offer;
      }
      async setRemoteDescription() {}
      close() {
        fixture.closed = true;
        this.connectionState = "closed";
        this.iceConnectionState = "closed";
      }
    }
    Object.defineProperty(window, "RTCPeerConnection", { value: Peer, configurable: true });
    localStorage.setItem("mddb_pwa_dismissed", new Date().toISOString());
  });
  await page.route("**/.well-known/gomode.json", async (route) => {
    const response = await route.fetch();
    const manifest = await response.json();
    manifest.webShell.voiceGateway = { url: "/" };
    await route.fulfill({ response, json: manifest });
  });
  await page.route("**/api/voicegateway/v3/**", async (route) => {
    const url = route.request().url();
    if (url.endsWith("/voice/choices"))
      await route.fulfill({
        json: {
          choices: [{ id: "fixture", label: "Fixture voice", transports: ["webrtc"] }],
          defaults: [{ transport: "webrtc", id: "fixture" }],
        },
      });
    else if (url.endsWith("/voice/info")) await route.fulfill({ json: {} });
    else if (url.endsWith("/voice/session/ticket")) await route.fulfill({ json: { ticket: "fixture-ticket" } });
    else throw new Error(`Unexpected voice transport request ${url}`);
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
