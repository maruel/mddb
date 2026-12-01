// Owns workspace event streams, route recovery, heartbeat liveness, access-change identity refresh, and retired callback isolation.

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

    const query = { session_id: user()?.session_id };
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
      const es = ws.workspaceEvents(query, {
        onMessage: (evt) => {
          if (!current()) return;
          alive();
          // Suppress only writes the UI explicitly owns. MCP calls remain visible.
          if (evt.actor_id === userId && isLocalWriteRequest(evt.request_id)) return;
          setLastEvent(evt);
        },
        onError: (err) => {
          if (current()) console.error("Invalid workspace stream event", err);
        },
        onServer: ({ revision, heartbeat_interval }) => {
          if (!current()) return;
          if (knownRevision === null) knownRevision = revision;
          else if (revision !== knownRevision) window.location.reload();
          heartbeat = heartbeat_interval;
          alive();
        },
        onHeartbeat: () => alive(),
        onAccess: () => {
          if (!current()) return;
          // The server ended this stream because its workspace membership, role or
          // login changed. Re-read the identity before reconnecting so the page
          // leaves a lost workspace, adopts a new role, or signs out in place.
          // An identity change replaces this effect; otherwise reconnect.
          close();
          setConnected(false);
          void refreshUser().finally(() => {
            if (active && source === null) connect();
          });
        },
      });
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
        // Every open establishes the subscription boundary. Initial REST reads
        // can predate it too; refresh through the same draft-preserving path.
        setLastEvent({ type: EventResync, node_id: "0", actor_id: "0", modified: new Date(0) });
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
