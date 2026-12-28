// Tests workspace event delivery, SSE connection recovery, and identity refresh after access changes.

import { afterEach, describe, it } from "node:test";
import { expect, vi } from "@tests/expect";
import { createSignal, Show } from "solid-js";
import { cleanup, render, screen } from "@solidjs/testing-library";
import { AuthContext, type AuthContextValue } from "./AuthContext";
import { EventSourceProvider, PageRevisionProvider, useEventSource } from "./EventSourceContext";
import type { ServerEvent, UserResponse } from "@sdk/types.gen";
import { InvalidResponseError } from "@gomodedev/gomode/web/Errors";
import { createApi, localWriteHeaders } from "../useApi";

const testUser: UserResponse = {
  id: "user-1",
  email: "test@example.com",
  name: "Test User",
  organization_id: "org-1",
  org_role: "org:member",
  workspace_id: "workspace-1",
  workspace_name: "Test Workspace",
  workspace_role: "ws:viewer",
  organizations: [],
  workspaces: [],
} as unknown as UserResponse;

// Canned auth state provided through the real AuthContext instead of a module mock.
const authValue: AuthContextValue = {
  frontendIdentity: () => null,
  user: () => testUser,
  identity: () => 1,
  ready: () => true,
  api: () => {
    throw new Error("api is not used by these tests");
  },
  wsApi: () => createApi().ws("workspace-1"),
  orgApi: () => null,
  login: () => undefined,
  logout: async () => undefined,
  setUser: () => undefined,
  refreshUser: async () => undefined,
};

// A server event that opens a stream which did not resume.
const fresh: ServerEvent = { revision: "rev-a", heartbeat_interval: 30, change_id: "c0", resumed: false };

class MockEventSource {
  static instances: MockEventSource[] = [];
  onopen: ((event: Event) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  readonly close = vi.fn();
  readonly listeners = new Map<string, (event: MessageEvent<string>) => void>();

  constructor(readonly url: string) {
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (event: MessageEvent<string>) => void) {
    this.listeners.set(type, listener);
  }

  workspace(actorId: string, source: string | null) {
    this.message({
      type: "node_updated",
      node_id: "node-1",
      actor_id: actorId,
      modified: 123.456,
      request_id: source ?? undefined,
    });
  }

  // change delivers a workspace change whose cursor is changeId.
  change(changeId: string, actorId: string, source: string | null) {
    this.message({
      type: "node_updated",
      node_id: "node-1",
      actor_id: actorId,
      modified: 1,
      change_id: changeId,
      request_id: source ?? undefined,
    });
  }

  server(payload: ServerEvent) {
    this.listeners.get("server")?.(new MessageEvent("server", { data: JSON.stringify(payload) }));
  }

  heartbeat() {
    this.listeners.get("heartbeat")?.(new MessageEvent("heartbeat", { data: "{}" }));
  }

  message(payload: unknown) {
    this.raw(JSON.stringify(payload));
  }

  raw(data: string) {
    this.listeners.get("message")?.(new MessageEvent("message", { data }));
  }

  open() {
    this.onopen?.(new Event("open"));
  }

  fail() {
    this.onerror?.(new Event("error"));
  }
}

function ConnectionStatus() {
  const { connected } = useEventSource();
  return <output data-testid="connection-status">{connected() ? "Connected" : "Reconnecting"}</output>;
}

function LatestEvent() {
  const { lastEvent } = useEventSource();
  return <output data-testid="latest-event">{lastEvent()?.actor_id}</output>;
}

function LatestEventModified() {
  const { lastEvent } = useEventSource();
  return <output data-testid="latest-modified">{lastEvent()?.modified.getTime()}</output>;
}

function LatestEventType() {
  const { lastEvent } = useEventSource();
  return <output data-testid="latest-type">{lastEvent()?.type}</output>;
}

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  MockEventSource.instances = [];
  vi.unstubAllGlobals();
});

describe("EventSourceProvider", () => {
  it("waits offline, replaces routes immediately, and ignores retired callbacks", async (t) => {
    vi.useFakeTimers();
    let online = false;
    t.mock.getter(navigator, "onLine", () => online);
    const network = Object.assign(new EventTarget(), { type: "wifi" });
    Object.defineProperty(navigator, "connection", { configurable: true, value: network });
    t.after(() => Reflect.deleteProperty(navigator, "connection"));
    vi.stubGlobal("EventSource", MockEventSource);
    const view = render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <ConnectionStatus />
            <LatestEvent />
            <LatestEventType />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    expect(MockEventSource.instances).toHaveLength(0);
    online = true;
    window.dispatchEvent(new Event("online"));
    const first = MockEventSource.instances[0]!;
    first.open();
    network.type = "cellular";
    network.dispatchEvent(new Event("change"));
    expect(first.close).toHaveBeenCalledOnce();
    const next = MockEventSource.instances[1]!;
    next.open();
    next.server(fresh);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");
    first.fail();
    first.workspace("retired", null);
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Connected");
    expect(screen.getByTestId("latest-event")).toHaveTextContent("0");
    network.dispatchEvent(new Event("change"));
    expect(MockEventSource.instances).toHaveLength(2);
    online = false;
    window.dispatchEvent(new Event("offline"));
    await vi.advanceTimersByTimeAsync(300_000);
    expect(next.close).toHaveBeenCalledOnce();
    expect(MockEventSource.instances).toHaveLength(2);
    view.unmount();
    online = true;
    window.dispatchEvent(new Event("online"));
    expect(MockEventSource.instances).toHaveLength(2);
  });

  it("replaces a silent stream but keeps heartbeat traffic alive", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <ConnectionStatus />
            <LatestEventType />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const first = MockEventSource.instances[0]!;
    first.open();
    // The watchdog waits for the period the server event announces.
    await vi.advanceTimersByTimeAsync(300_000);
    expect(MockEventSource.instances).toHaveLength(1);
    first.server({ ...fresh, heartbeat_interval: 10 });
    for (let i = 0; i < 4; i++) {
      await vi.advanceTimersByTimeAsync(10_000);
      first.heartbeat();
    }
    await vi.advanceTimersByTimeAsync(29_999);
    expect(MockEventSource.instances).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(first.close).toHaveBeenCalledOnce();
    expect(MockEventSource.instances).toHaveLength(2);
    MockEventSource.instances[1]!.open();
    MockEventSource.instances[1]!.server(fresh);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");
  });

  it("leaves reported connection errors to native retry and terminal HTTP handling", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <ConnectionStatus />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const first = MockEventSource.instances[0]!;
    first.open();
    first.server(fresh);
    first.fail();
    await vi.advanceTimersByTimeAsync(180_000);
    expect(MockEventSource.instances).toHaveLength(1);
    expect(first.close).not.toHaveBeenCalled();
    first.open();
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Connected");
  });

  for (const recovery of ["offline", "native"] as const) {
    it(`resynchronizes after ${recovery} before the initial stream opens`, async (t) => {
      vi.useFakeTimers();
      let online = true;
      t.mock.getter(navigator, "onLine", () => online);
      vi.stubGlobal("EventSource", MockEventSource);
      render(() => (
        <AuthContext.Provider value={authValue}>
          <PageRevisionProvider>
            <EventSourceProvider>
              <LatestEventType />
            </EventSourceProvider>
          </PageRevisionProvider>
        </AuthContext.Provider>
      ));
      if (recovery === "offline") {
        online = false;
        window.dispatchEvent(new Event("offline"));
        online = true;
        window.dispatchEvent(new Event("online"));
      } else MockEventSource.instances[0]!.fail();
      MockEventSource.instances.at(-1)!.open();
      MockEventSource.instances.at(-1)!.server(fresh);
      expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");
    });
  }

  it("re-reads the identity before reconnecting a stream ended for access", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    let refreshed = () => {};
    const refreshUser = vi.fn(() => new Promise<void>((resolve) => (refreshed = resolve)));
    render(() => (
      <AuthContext.Provider value={{ ...authValue, refreshUser }}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <ConnectionStatus />
            <LatestEvent />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const revoked = MockEventSource.instances[0]!;
    revoked.open();
    revoked.server(fresh);
    revoked.listeners.get("access")?.(new MessageEvent("access", { data: "{}" }));
    expect(revoked.close).toHaveBeenCalledOnce();
    expect(refreshUser).toHaveBeenCalledOnce();
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Reconnecting");
    // Native retry is closed: nothing reconnects until the identity is known.
    revoked.workspace("user-2", null);
    expect(screen.getByTestId("latest-event")).toHaveTextContent("0");
    expect(MockEventSource.instances).toHaveLength(1);
    refreshed();
    await Promise.resolve();
    await Promise.resolve();
    expect(MockEventSource.instances).toHaveLength(2);
  });

  it("delivers edits from the same account as well as other users", () => {
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <LatestEvent />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const source = MockEventSource.instances[0]!;
    source.workspace("user-2", null);
    expect(screen.getByTestId("latest-event")).toHaveTextContent("user-2");
    source.workspace(testUser.id, null);
    expect(screen.getByTestId("latest-event")).toHaveTextContent(testUser.id);
    const requestID = localWriteHeaders(undefined).get("X-Request-ID");
    expect(requestID).toBeTruthy();
    source.workspace("user-2", requestID);
    expect(screen.getByTestId("latest-event")).toHaveTextContent("user-2");
    source.workspace(testUser.id, requestID);
    expect(screen.getByTestId("latest-event")).toHaveTextContent("user-2");
    source.workspace(testUser.id, "independent-mcp-request");
    expect(screen.getByTestId("latest-event")).toHaveTextContent(testUser.id);
  });

  it("reads the event time in seconds as a Date", () => {
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <LatestEventModified />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    MockEventSource.instances[0]!.workspace("user-2", null);
    expect(screen.getByTestId("latest-modified")).toHaveTextContent("123456");
  });

  it("reports a malformed workspace event as an invalid answer and keeps the stream", (t) => {
    vi.stubGlobal("EventSource", MockEventSource);
    const logged = t.mock.method(console, "error", () => undefined);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <LatestEvent />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const source = MockEventSource.instances[0]!;
    source.message({ type: "node_updated", node_id: "node-1", actor_id: "user-2", modified: "yesterday" });
    source.raw("{not json");
    expect(screen.getByTestId("latest-event").textContent).toBe("");
    expect(logged.mock.calls.map((c) => c.arguments.at(-1))).toEqual([
      expect.any(InvalidResponseError),
      expect.any(InvalidResponseError),
    ]);
    source.workspace("user-2", null);
    expect(screen.getByTestId("latest-event")).toHaveTextContent("user-2");
  });

  for (const reconnect of ["native", "reopened"] as const) {
    it(`reloads the page when a ${reconnect} stream reports another server revision`, (t) => {
      const network = Object.assign(new EventTarget(), { type: "wifi" });
      Object.defineProperty(navigator, "connection", { configurable: true, value: network });
      t.after(() => Reflect.deleteProperty(navigator, "connection"));
      vi.stubGlobal("EventSource", MockEventSource);
      // jsdom cannot replace location.reload; it reports the navigation through
      // console.error instead.
      const logged = t.mock.method(console, "error", () => undefined);
      render(() => (
        <AuthContext.Provider value={authValue}>
          <PageRevisionProvider>
            <EventSourceProvider>
              <LatestEvent />
            </EventSourceProvider>
          </PageRevisionProvider>
        </AuthContext.Provider>
      ));
      const first = MockEventSource.instances[0]!;
      first.server({ ...fresh, revision: "rev-c" });
      first.server({ ...fresh, revision: "rev-c" });
      expect(logged.mock.callCount()).toBe(0);
      if (reconnect === "reopened") {
        network.type = "cellular";
        network.dispatchEvent(new Event("change"));
      }
      MockEventSource.instances.at(-1)!.server({ ...fresh, revision: "rev-b" });
      expect(logged.mock.calls.map((c) => String(c.arguments[0]))).toEqual([
        "Not implemented: navigation to another Document",
      ]);
    });
  }

  for (const [name, remounted, reloads] of [
    ["keeps the page when a remounted provider sees the page's revision", "rev-a", 0],
    ["reloads the page when a remounted provider first sees another revision", "rev-b", 1],
  ] as const) {
    it(name, (t) => {
      vi.stubGlobal("EventSource", MockEventSource);
      const logged = t.mock.method(console, "error", () => undefined);
      // The page outlives the workspace routes that mount the provider, such
      // as while the user visits settings.
      const [mounted, setMounted] = createSignal(true);
      render(() => (
        <AuthContext.Provider value={authValue}>
          <PageRevisionProvider>
            <Show when={mounted()}>
              <EventSourceProvider>
                <LatestEvent />
              </EventSourceProvider>
            </Show>
          </PageRevisionProvider>
        </AuthContext.Provider>
      ));
      MockEventSource.instances[0]!.server(fresh);
      setMounted(false);
      setMounted(true);
      expect(MockEventSource.instances).toHaveLength(2);
      MockEventSource.instances[1]!.server({ ...fresh, revision: remounted });
      expect(logged.mock.callCount()).toBe(reloads);
    });
  }

  it("resynchronizes only when a stream did not resume", () => {
    vi.stubGlobal("EventSource", MockEventSource);

    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <ConnectionStatus />
            <LatestEventType />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));

    expect(MockEventSource.instances).toHaveLength(1);
    const eventSource = MockEventSource.instances[0]!;
    // The first stream of a page carries no cursor, so it cannot resume.
    expect(eventSource.url).toBe("/api/mddb/v1/workspaces/workspace-1/events");
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Reconnecting");

    eventSource.open();
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Connected");
    expect(screen.getByTestId("latest-type")).toHaveTextContent("");
    eventSource.server(fresh);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");

    eventSource.change("c1", "user-2", null);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("node_updated");
    // A native reconnect that resumed replays the missed changes instead.
    eventSource.fail();
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Reconnecting");
    eventSource.open();
    eventSource.server({ ...fresh, change_id: "c1", resumed: true });
    expect(screen.getByTestId("connection-status")).toHaveTextContent("Connected");
    expect(screen.getByTestId("latest-type")).toHaveTextContent("node_updated");

    // One that could not resume, such as after a server restart, resyncs.
    eventSource.fail();
    eventSource.open();
    eventSource.server(fresh);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");
  });

  it("passes the latest cursor to a stream it reopens itself", async (t) => {
    vi.useFakeTimers();
    const network = Object.assign(new EventTarget(), { type: "wifi" });
    Object.defineProperty(navigator, "connection", { configurable: true, value: network });
    t.after(() => Reflect.deleteProperty(navigator, "connection"));
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <LatestEventType />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const first = MockEventSource.instances[0]!;
    first.open();
    first.server(fresh);
    // A network change reopens the stream after the server event's cursor.
    network.type = "cellular";
    network.dispatchEvent(new Event("change"));
    const second = MockEventSource.instances[1]!;
    expect(new URL(second.url, "http://host").searchParams.get("cursor")).toBe("c0");
    second.open();
    second.server({ ...fresh, resumed: true });
    second.change("c1", "user-2", null);
    // An own write the page suppresses still advances the cursor.
    second.change("c2", testUser.id, localWriteHeaders(undefined).get("X-Request-ID"));
    expect(screen.getByTestId("latest-type")).toHaveTextContent("node_updated");
    // The watchdog reopens a silent stream after the latest change.
    await vi.advanceTimersByTimeAsync(90_000);
    const third = MockEventSource.instances[2]!;
    expect(new URL(third.url, "http://host").searchParams.get("cursor")).toBe("c2");
  });

  it("reconnects without a cursor after an access change, so the page resyncs", async () => {
    vi.stubGlobal("EventSource", MockEventSource);
    render(() => (
      <AuthContext.Provider value={authValue}>
        <PageRevisionProvider>
          <EventSourceProvider>
            <LatestEventType />
          </EventSourceProvider>
        </PageRevisionProvider>
      </AuthContext.Provider>
    ));
    const revoked = MockEventSource.instances[0]!;
    revoked.open();
    revoked.server(fresh);
    revoked.change("c1", "user-2", null);
    revoked.listeners.get("access")?.(new MessageEvent("access", { data: "{}" }));
    await Promise.resolve();
    await Promise.resolve();
    const next = MockEventSource.instances[1]!;
    expect(next.url).toBe("/api/mddb/v1/workspaces/workspace-1/events");
    next.open();
    next.server(fresh);
    expect(screen.getByTestId("latest-type")).toHaveTextContent("resync");
  });
});
