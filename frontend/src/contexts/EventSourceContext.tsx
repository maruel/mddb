// Owns workspace event streams, resumption, route recovery, heartbeat liveness, access-change identity refresh, and retired callback isolation.

import {
  createContext,
  useContext,
  createSignal,
  createEffect,
  onCleanup,
  type ParentComponent,
  type Accessor,
} from "solid-js";
import { observeNetworkChanges } from "@gomodedev/gomode/web/NetworkChanges";
import { useAuth } from "./AuthContext";
import { EventResync, type WorkspaceEvent } from "@sdk/types.gen";
import { isLocalWriteRequest } from "../useApi";

interface EventSourceContextValue {
  lastEvent: Accessor<WorkspaceEvent | null>;
  connected: Accessor<boolean>;
}

const EventSourceCtx = createContext<EventSourceContextValue>();

// Module-level: persists across reconnects and workspace switches so we can
// detect when a new binary is deployed (revision changes on reconnect).
let knownRevision: string | null = null;

export const EventSourceProvider: ParentComponent = (props) => {
  const { user, wsApi, refreshUser } = useAuth();
  const [lastEvent, setLastEvent] = createSignal<WorkspaceEvent | null>(null);
  const [connected, setConnected] = createSignal(false);

  createEffect(() => {
    // wsApi follows the identity, the session and the active workspace.
    const ws = wsApi();
    const userId = user()?.id;
    if (!ws || typeof EventSource === "undefined") {
      setConnected(false);
      return;
    }

    const sessionId = user()?.session_id;
    // change_id of the latest frame this page handled. A stream this effect
    // opens itself resumes after it; a native reconnect sends it as
    // Last-Event-ID, which the server prefers. null opens a stream that cannot
    // resume, so the first stream of each identity and workspace resyncs.
    let cursor: string | null = null;
    let source: EventSource | null = null;
    let watchdog: ReturnType<typeof setTimeout> | null = null;
    let active = true;
    const close = () => {
      if (watchdog !== null) clearTimeout(watchdog);
      watchdog = null;
      const retired = source;
      source = null;
      retired?.close();
    };
    const connect = () => {
      close();
      setConnected(false);
      if (!active || !navigator.onLine) return;
      const es = ws.workspaceEvents(
        { session_id: sessionId, cursor: cursor ?? undefined },
        {
          onMessage: (evt) => {
            if (!current()) return;
            alive();
            if (evt.change_id !== undefined) cursor = evt.change_id;
            // Suppress only writes the UI explicitly owns. MCP calls remain visible.
            if (evt.actor_id === userId && isLocalWriteRequest(evt.request_id)) return;
            setLastEvent(evt);
          },
          onError: (err) => {
            if (current()) console.error("Invalid workspace stream event", err);
          },
          onServer: ({ revision, heartbeat_interval, change_id, resumed }) => {
            if (!current()) return;
            if (knownRevision === null) knownRevision = revision;
            else if (revision !== knownRevision) window.location.reload();
            heartbeat = heartbeat_interval;
            alive();
            cursor = change_id;
            // A stream that resumed replays every missed change next. Any other
            // stream establishes a new subscription boundary: changes before it,
            // and initial REST reads, may be stale. Refresh through the same
            // draft-preserving path.
            if (!resumed) setLastEvent({ type: EventResync, node_id: "0", actor_id: "0", modified: new Date(0) });
          },
          onHeartbeat: () => alive(),
          onAccess: () => {
            if (!current()) return;
            // The server ended this stream because its workspace membership, role or
            // login changed. Re-read the identity before reconnecting so the page
            // leaves a lost workspace, adopts a new role, or signs out in place.
            // An identity change replaces this effect; otherwise reconnect without
            // a cursor, so the page resyncs under the access that remains.
            close();
            setConnected(false);
            cursor = null;
            void refreshUser().finally(() => {
              if (active && source === null) connect();
            });
          },
        },
      );
      source = es;
      const current = () => active && source === es;
      // Heartbeat period in seconds from the latest server event; null until the
      // first one arrives.
      let heartbeat: number | null = null;
      const alive = () => {
        if (!current() || heartbeat === null) return;
        if (watchdog !== null) clearTimeout(watchdog);
        // Three missed heartbeats replace a socket that never reports its
        // broken route.
        watchdog = setTimeout(connect, 3 * heartbeat * 1000);
      };
      es.onopen = () => {
        if (!current()) return;
        // The server writes the server event in the same flush as the response
        // headers, so it arms the watchdog right after this open. Until then,
        // native EventSource error handling covers the connection.
        setConnected(true);
      };
      es.onerror = () => {
        if (!current()) return;
        setConnected(false);
        // Native EventSource owns reported transport retries and terminal HTTP
        // failures. The watchdog only detects sockets that stop reporting activity.
        if (watchdog !== null) clearTimeout(watchdog);
        watchdog = null;
      };
    };
    const stopObserving = observeNetworkChanges(connect);
    connect();
    onCleanup(() => {
      active = false;
      stopObserving();
      close();
      setConnected(false);
    });
  });

  return <EventSourceCtx.Provider value={{ lastEvent, connected }}>{props.children}</EventSourceCtx.Provider>;
};

export function useEventSource(): EventSourceContextValue {
  const ctx = useContext(EventSourceCtx);
  if (!ctx) {
    throw new Error("useEventSource must be used within an EventSourceProvider");
  }
  return ctx;
}
