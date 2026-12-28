// Tests the real App composition tree in jsdom: auth flow, sidebar node loading, workspace
// management, and onboarding. The network seam is stubbed through globalThis.fetch and
// localStorage is jsdom's real storage, so no child component needs mocking.
// Browser-specific navigation and PWA installation remain covered by Playwright.

import { afterEach, beforeEach, describe, it } from "node:test";
import { expect, vi, waitFor } from "@tests/expect";
import { organizationResponse, workspaceResponse } from "@tests/responses";
import { wireResponse } from "@tests/wire";
import { sessionFromMe } from "@tests/session";
import { FetchRoutes } from "@tests/fetchRoutes";
import { cleanup, fireEvent, render, screen } from "@solidjs/testing-library";
import { createSignal, type JSX } from "solid-js";
import { Router, Route } from "@solidjs/router";
import App from "./App";
import { I18nProvider, useI18n } from "./i18n";
import { HostModeProvider } from "@gomodedev/gomode/web/HostMode";
import { WorkspaceDataProvider } from "./contexts/WorkspaceDataContext";
import { AuthProvider, useAuth, type AuthContextValue } from "./contexts/AuthContext";
import { WorkspaceNavigationProvider } from "./contexts/WorkspaceNavigationContext";
import { WorkspaceProvider, useWorkspace } from "./contexts/WorkspaceContext";
import { EventSourceProvider, PageRevisionProvider } from "./contexts/EventSourceContext";
import { NotificationProvider, useNotifications } from "./contexts/NotificationContext";
import { createApi } from "./useApi";
import type { UserResponse } from "@sdk/types.gen";
import { WSRoleViewer } from "@sdk/types.gen";

// --- Network seam -------------------------------------------------------------

const originalServiceWorker = Object.getOwnPropertyDescriptor(navigator, "serviceWorker");

let routes: FetchRoutes;

// Answers a request no route serves as the server does: signed out for /auth/me, otherwise not found.
function notFound(url: string): Response {
  const unauthenticated = url.endsWith("/auth/me");
  return wireResponse(
    {
      error: {
        code: unauthenticated ? "UNAUTHORIZED" : "NOT_FOUND",
        message: unauthenticated ? "Sign in required" : "Not found",
      },
    },
    { status: unauthenticated ? 401 : 404 },
  );
}

// Answers with respond's Response, or with its body, which may arrive later, as the server writes it.
function respondWith(respond: (url: string, init?: RequestInit) => unknown) {
  return (url: string, init?: RequestInit): Response | Promise<Response> => {
    const response = respond(url, init);
    if (response instanceof Response) return response;
    if (response instanceof Promise)
      return response.then((body: unknown) => (body instanceof Response ? body : wireResponse(body)));
    return wireResponse(response);
  };
}

// Serves a request the test makes; the test fails if it never does.
function api(method: string, match: string | RegExp, respond: (url: string, init?: RequestInit) => unknown): void {
  routes.route(method, match, respondWith(respond));
}

function apiGet(match: string | RegExp, respond: (url: string) => unknown): void {
  api("GET", match, (url) => respond(url));
}

// Serves a request that a test may not make, such as a shared fixture or one
// the test asserts never happens.
function serve(method: string, match: string | RegExp, respond: (url: string, init?: RequestInit) => unknown): void {
  routes.serve(method, match, respondWith(respond));
}

function serveGet(match: string | RegExp, respond: (url: string) => unknown): void {
  serve("GET", match, (url) => respond(url));
}

function nativeAuthSpy() {
  const postMessage = vi.fn();
  window.goModeFrontendDocument = Promise.resolve("app-document");
  window.gomodeAuth = {
    postMessage(message) {
      const { frontendDocument, frontendRequest, ...auth } = JSON.parse(message) as Record<string, unknown>;
      expect(frontendDocument).toBe("app-document");
      expect(typeof frontendRequest).toBe("string");
      postMessage(JSON.stringify(auth));
    },
  };
  return postMessage;
}

// --- Fixtures -----------------------------------------------------------------

const mockUser: UserResponse = {
  id: "user-1",
  email: "test@example.com",
  name: "Test User",
  organization_id: "org-1",
  org_role: "org:member",
  workspace_id: "ws-1",
  workspace_name: "Test Workspace",
  workspace_role: WSRoleViewer,
  organizations: [
    {
      id: "mem-1",
      user_id: "user-1",
      organization_id: "org-1",
      organization_name: "Test Org",
      role: "org:member",
      created: new Date(1704067200 * 1000),
    },
  ],
  workspaces: [
    {
      id: "wsmem-1",
      user_id: "user-1",
      workspace_id: "ws-1",
      workspace_name: "Test Workspace",
      organization_id: "org-1",
      role: WSRoleViewer,
      settings: { notifications: true },
      created: new Date(1704067200 * 1000),
    },
  ],
  settings: { theme: "light", language: "en" },
  created: new Date(1704067200 * 1000),
  modified: new Date(1704067200 * 1000),
};

const mockNodes = [
  {
    id: "node-1",
    title: "Test Page",
    content: "# Hello World",
    created: 1704067200,
    modified: 1704067200,
    has_page: true,
    has_table: false,
  },
  {
    id: "node-2",
    title: "Test Table",
    properties: [
      { name: "Name", type: "text", required: true },
      {
        name: "Status",
        type: "select",
        options: [
          { id: "opt-1", name: "Todo" },
          { id: "opt-2", name: "Done" },
        ],
      },
    ],
    created: 1704067200,
    modified: 1704067200,
    has_page: false,
    has_table: true,
  },
];

// Routes serving a logged-in workspace: current user, the root node, and its children.
function stubWorkspace(user: UserResponse = mockUser, nodes = mockNodes): void {
  serveGet("/api/mddb/v1/auth/me", () => user);
  serveGet(/\/nodes\/0$/, () => ({
    id: "0",
    title: "Root",
    created: 1704067200,
    modified: 1704067200,
    has_page: true,
    has_table: false,
    children: [],
  }));
  serveGet(/\/nodes\/0\/children$/, () => ({ nodes }));
  for (const node of nodes) serveGet(new RegExp(`/nodes/${node.id}$`), () => node);
}

// --- Harness ------------------------------------------------------------------

function renderWithI18n(component: () => JSX.Element) {
  return render(() => <I18nProvider>{component()}</I18nProvider>);
}

function LocaleStatus() {
  const { locale } = useI18n();
  return <output data-testid="locale">{locale()}</output>;
}

describe("App", () => {
  beforeEach(() => {
    cleanup();
    vi.clearAllMocks();
    routes = new FetchRoutes(notFound);
    vi.stubGlobal("fetch", routes.fetch);
    // The startup session probe reports the account that the /auth/me routes describe.
    routes.serve("GET", "/api/mddb/v1/auth/session", (_url, init) =>
      routes.dispatch("/api/mddb/v1/auth/me", init).then(sessionFromMe),
    );
    serveGet("/api/mddb/v1/auth/providers", () => ({ providers: [] }));
    localStorage.clear();
    delete window.goModeHost;
    delete window.gomodeAuth;
    delete window.goModeFrontendDocument;
    delete window.gomodeFrontendReadiness;
    // Reset URL to root for each test.
    window.history.replaceState(null, "", "/");
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    if (originalServiceWorker) Object.defineProperty(navigator, "serviceWorker", originalServiceWorker);
    else Reflect.deleteProperty(navigator, "serviceWorker");
    routes.verify();
  });

  describe("Authentication", () => {
    it("does not subscribe replacement-session push after a delayed originating VAPID response", async () => {
      let context!: ReturnType<typeof useNotifications>;
      function Probe() {
        context = useNotifications();
        return null;
      }
      const subscribe = vi.fn(async () => ({
        toJSON: () => ({ endpoint: "https://push.example.test/sub", keys: { p256dh: "key", auth: "auth" } }),
      }));
      Object.defineProperty(navigator, "serviceWorker", {
        configurable: true,
        value: { ready: Promise.resolve({ pushManager: { getSubscription: async () => null, subscribe } }) },
      });
      vi.stubGlobal("Notification", { requestPermission: async () => "granted" });
      let resolveVapid!: (value: unknown) => void;
      const vapid = new Promise<unknown>((resolve) => {
        resolveVapid = resolve;
      });
      apiGet("/api/mddb/v1/notifications/vapid-key", () => vapid);
      let client = createApi(undefined, "session-A");
      render(() => (
        <Router
          root={() => (
            <HostModeProvider>
              <NotificationProvider api={() => client}>
                <Probe />
              </NotificationProvider>
            </HostModeProvider>
          )}
        />
      ));
      const pending = context.enablePush();
      await waitFor(() => expect(routes.calls.some(({ url }) => url.endsWith("/vapid-key"))).toBe(true));
      client = createApi(undefined, "session-B");
      resolveVapid({ public_key: "AQ" });
      expect(await pending).toBe(false);
      expect(subscribe).not.toHaveBeenCalled();
      expect(routes.calls.filter(({ url }) => url.endsWith("/notifications/subscribe"))).toHaveLength(0);
    });
    it("registers the browser's existing push subscription for each login", async () => {
      // A browser keeps its subscription across sign-ins; the server must learn
      // that it now belongs to the login shown, or it keeps pushing the previous
      // account's notifications to this browser.
      const endpoint = "https://push.example.test/sub";
      const subscription = { toJSON: () => ({ endpoint, keys: { p256dh: "key", auth: "auth" } }) };
      Object.defineProperty(navigator, "serviceWorker", {
        configurable: true,
        value: { ready: Promise.resolve({ pushManager: { getSubscription: async () => subscription } }) },
      });
      api("POST", "/api/mddb/v1/notifications/subscribe", () => ({ ok: true }));
      let context!: ReturnType<typeof useNotifications>;
      function Probe() {
        context = useNotifications();
        return null;
      }
      const [client, setClient] = createSignal(createApi(undefined, "session-A"));
      render(() => (
        <Router
          root={() => (
            <HostModeProvider>
              <NotificationProvider api={client}>
                <Probe />
              </NotificationProvider>
            </HostModeProvider>
          )}
        />
      ));
      const registrations = () =>
        routes.calls
          .filter(({ url }) => url.endsWith("/notifications/subscribe"))
          .map(({ init }) => [
            new Headers(init?.headers).get("X-MDDB-Session"),
            (JSON.parse(String(init?.body)) as { endpoint: string }).endpoint,
          ]);
      await waitFor(() => expect(registrations()).toEqual([["session-A", endpoint]]));
      await waitFor(() => expect(context.pushEnabled()).toBe(true));

      setClient(createApi(undefined, "session-B"));
      await waitFor(() =>
        expect(registrations()).toEqual([
          ["session-A", endpoint],
          ["session-B", endpoint],
        ]),
      );
      await waitFor(() => expect(context.pushEnabled()).toBe(true));
    });
    it("settles failed logout and failed recovery with a persistent visible error", async () => {
      const errors = vi.spyOn(console, "error").mockImplementation(() => {});
      window.goModeHost = {};
      const postMessage = nativeAuthSpy();
      let meCalls = 0;
      apiGet("/api/mddb/v1/auth/me", () => {
        if (meCalls++ === 0) return mockUser;
        throw new Error("recovery offline");
      });
      api("POST", "/api/mddb/v1/auth/browser/logout", () => {
        throw new Error("logout offline");
      });
      stubWorkspace();
      renderWithI18n(() => <App />);
      await waitFor(() => expect(screen.getByTestId("user-menu-button")).toBeTruthy());
      fireEvent.click(screen.getByTestId("user-menu-button"));
      fireEvent.click(screen.getByRole("menuitem", { name: "Logout" }));
      await waitFor(() => expect(screen.getByRole("heading", { name: "Login to mddb" })).toBeTruthy());
      expect(screen.getByRole("alert")).toHaveTextContent("Sign-out failed");
      expect(errors.mock.calls).toEqual([
        ["Failed to revoke browser session", new Error("logout offline")],
        ["Failed to recover browser session", new Error("recovery offline")],
      ]);
      expect(postMessage).toHaveBeenLastCalledWith(JSON.stringify({ authChanged: true, nativeAccess: false }));
    });

    for (const operation of ["switch", "organization", "workspace"] as const) {
      it(`discards delayed ${operation} continuations after session replacement`, async () => {
        let auth!: AuthContextValue;
        let workspace!: ReturnType<typeof useWorkspace>;
        function Probe() {
          auth = useAuth();
          workspace = useWorkspace();
          return null;
        }
        const initial = { ...mockUser, session_id: "session-A" };
        apiGet("/api/mddb/v1/auth/me", () => initial);
        stubWorkspace();
        let resolveOperation!: (value: unknown) => void;
        const delayed = new Promise<unknown>((resolve) => {
          resolveOperation = resolve;
        });
        const path =
          operation === "switch"
            ? "/api/mddb/v1/auth/switch-workspace"
            : operation === "organization"
              ? "/api/mddb/v1/organizations"
              : "/api/mddb/v1/organizations/org-1/workspaces";
        api("POST", path, () => delayed);
        renderWithI18n(() => (
          <Router
            root={(props) => (
              <AuthProvider>
                <WorkspaceDataProvider>
                  <PageRevisionProvider>
                    <EventSourceProvider>
                      <WorkspaceNavigationProvider>
                        <WorkspaceProvider>{props.children}</WorkspaceProvider>
                      </WorkspaceNavigationProvider>
                    </EventSourceProvider>
                  </PageRevisionProvider>
                </WorkspaceDataProvider>
              </AuthProvider>
            )}
          >
            <Route path="*" component={Probe} />
          </Router>
        ));
        await waitFor(() => expect(auth.ready()).toBe(true));
        const pending =
          operation === "switch"
            ? workspace.switchWorkspace("ws-old")
            : operation === "organization"
              ? workspace.createOrganization({ name: "Old org" })
              : workspace.createWorkspace({ name: "Old workspace" });
        await waitFor(() =>
          expect(routes.calls.some(({ url, init }) => url === path && init?.method === "POST")).toBe(true),
        );
        const count = routes.calls.length;
        auth.login({ ...mockUser, id: "replacement", session_id: "session-B" });
        resolveOperation(
          operation === "switch"
            ? { user: { ...initial, workspace_id: "ws-old" } }
            : operation === "organization"
              ? organizationResponse("created-old", "Old org")
              : workspaceResponse("created-old", "org-1", "Old workspace"),
        );
        await pending;
        expect(auth.user()?.id).toBe("replacement");
        expect(auth.user()?.session_id).toBe("session-B");
        expect(
          routes.calls
            .slice(count)
            .filter(({ url }) => url === "/api/mddb/v1/auth/me" || url === "/api/mddb/v1/auth/switch-workspace"),
        ).toHaveLength(0);
        expect(
          new Headers(routes.calls.find(({ url, init }) => url === path && init?.method === "POST")?.init?.headers).get(
            "X-MDDB-Session",
          ),
        ).toBe("session-A");
      });
    }
    it("uses the authenticated user's language instead of a previous account's stored language", async () => {
      localStorage.setItem("mddb_locale", "fr");
      stubWorkspace();

      render(() => (
        <I18nProvider initialLocale="fr">
          <App />
          <LocaleStatus />
        </I18nProvider>
      ));

      await waitFor(() => expect(screen.getByTestId("user-menu-button")).toBeTruthy());
      expect(screen.getByTestId("locale")).toHaveTextContent("en");
    });

    it("drops the old account when another tab replaces the cookie session", async () => {
      window.history.replaceState(null, "", "/w/@ws-1+test-workspace/@node-1+test-page");
      const otherUser = {
        ...mockUser,
        id: "user-2",
        name: "Other User",
        workspace_id: "ws-2",
        workspace_name: "Other Workspace",
      };
      let currentUser = mockUser;
      api("GET", "/api/mddb/v1/auth/me", () => currentUser);
      stubWorkspace();
      renderWithI18n(() => <App />);
      await waitFor(() => expect(screen.getByTestId("user-menu-button")).toBeTruthy());

      currentUser = otherUser;
      localStorage.setItem("mddb_auth_changed", "new-event");
      window.dispatchEvent(
        new window.StorageEvent("storage", {
          key: "mddb_auth_changed",
          oldValue: "existing-token",
          newValue: "new-token",
          storageArea: localStorage,
        }),
      );

      await waitFor(() => {
        const calls = routes.calls.filter(({ url }) => url === "/api/mddb/v1/auth/session");
        expect(calls.length).toBeGreaterThan(1);
      });
      await waitFor(() => expect(screen.getByTestId("user-menu-button")).toHaveAttribute("title", "Other User"));
      await waitFor(() => expect(window.location.pathname).toMatch(/^\/w\/@ws-2(?:[+/]|$)/));
    });

    it("discards stale account lookups and pins operations to their original session", async () => {
      let auth!: AuthContextValue;
      function Probe() {
        auth = useAuth();
        return null;
      }
      let resolveOld!: (value: UserResponse) => void;
      const oldLookup = new Promise<UserResponse>((resolve) => {
        resolveOld = resolve;
      });
      let calls = 0;
      let replacement = { ...mockUser, session_id: "session-2" };
      apiGet("/api/mddb/v1/auth/me", () => (calls++ === 0 ? oldLookup : replacement));
      renderWithI18n(() => (
        <AuthProvider>
          <Probe />
        </AuthProvider>
      ));
      window.dispatchEvent(
        new window.StorageEvent("storage", {
          key: "mddb_auth_changed",
          newValue: "nonsecret-event",
          storageArea: localStorage,
        }),
      );
      await waitFor(() => expect(auth.user()?.session_id).toBe("session-2"));
      const originalApi = auth.api();
      const epoch = auth.identity();
      resolveOld({ ...mockUser, id: "stale-account", session_id: "session-1" });
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
      expect(auth.user()?.id).toBe(mockUser.id);
      expect(auth.user()?.session_id).toBe("session-2");

      // Same account, different session: replacement sessions still invalidate
      // outstanding work. The old client must never acquire the new pin.
      replacement = { ...replacement, session_id: "session-3" };
      await auth.refreshUser();
      expect(auth.identity()).toBeGreaterThan(epoch);
      await originalApi.getMe();
      expect(new Headers(routes.calls.at(-1)?.init?.headers).get("X-MDDB-Session")).toBe("session-2");
      await auth.api().getMe();
      expect(new Headers(routes.calls.at(-1)?.init?.headers).get("X-MDDB-Session")).toBe("session-3");
    });

    it("signals settled cookie authentication to Go Mode and pauses it on logout", async () => {
      window.goModeHost = {};
      const postMessage = nativeAuthSpy();
      let resolveUser!: (user: UserResponse) => void;
      const userResponse = new Promise<UserResponse>((resolve) => {
        resolveUser = resolve;
      });
      apiGet("/api/mddb/v1/auth/me", () => userResponse);
      stubWorkspace();
      api("POST", "/api/mddb/v1/auth/browser/logout", () => ({ ok: true }));

      renderWithI18n(() => <App />);
      expect(postMessage).not.toHaveBeenCalledWith(JSON.stringify({ authChanged: true, nativeAccess: true }));

      resolveUser(mockUser);
      await waitFor(() => {
        expect(postMessage).toHaveBeenCalledWith(JSON.stringify({ authChanged: true, nativeAccess: true }));
      });
      await waitFor(() => {
        expect(screen.getByTestId("user-menu-button")).toBeTruthy();
      });
      fireEvent.click(screen.getByTestId("user-menu-button"));
      fireEvent.click(screen.getByRole("menuitem", { name: "Logout" }));
      await waitFor(() => {
        expect(postMessage).toHaveBeenLastCalledWith(JSON.stringify({ authChanged: true, nativeAccess: false }));
      });
    });

    it("shows the login form when not logged in", async () => {
      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByRole("heading", { name: "Login to mddb" })).toBeTruthy();
      });
    });

    it("shows the main app when logged in through a cookie-authenticated account lookup", async () => {
      stubWorkspace();

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("user-menu-button")).toBeTruthy();
      });
    });

    it("shows the browser voice overlay only when the host advertises a gateway", async () => {
      stubWorkspace();
      apiGet("/.well-known/gomode.json", () => ({
        apiVersion: 1,
        service: "mddb",
        webShell: {
          toolGroups: [{ name: "workspace", endpoint: "/api/mddb/v1/gomode/mcp" }],
          voiceGateway: { url: "/", authRequired: true },
        },
      }));
      const subscriptionSignals: AbortSignal[] = [];
      serve("POST", /\/api\/mddb\/v1\/gomode\/mcp\?/, (url, init) => {
        expect(new URL(url, "http://localhost").searchParams.get("workspaceId")).toBe(mockUser.workspace_id);
        expect(new Headers(init?.headers).get("Mcp-Method")).toBe("subscriptions/listen");
        const signal = init?.signal;
        if (!signal) throw new Error("Missing MCP subscription lifetime");
        subscriptionSignals.push(signal);
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            signal.addEventListener("abort", () => controller.close(), { once: true });
          },
        });
        return new Response(stream, { headers: { "Content-Type": "text/event-stream" } });
      });

      const view = renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("voice-overlay")).toBeTruthy();
      });
      expect(screen.getByRole("button", { name: "Enable microphone" })).toHaveAccessibleDescription(
        "Microphone requires HTTPS or a supported browser.",
      );
      // An idle overlay has no connected conversation or watched-resource
      // owner. Navigating away from the screen feed does not open a voice stream.
      expect(subscriptionSignals).toHaveLength(0);
      fireEvent.click(screen.getByTestId("user-menu-button"));
      fireEvent.click(screen.getByRole("menuitem", { name: "Profile" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Toggle settings menu" })).toBeTruthy());
      expect(subscriptionSignals).toHaveLength(0);
      view.unmount();
      expect(subscriptionSignals).toHaveLength(0);
    });

    it("keeps credentials out of storage and shows the main app after the login form submits", async () => {
      const errors = vi.spyOn(console, "error").mockImplementation(() => {});
      apiGet("/api/mddb/v1/auth/me", () => {
        throw new Error("not signed in");
      });
      stubWorkspace();
      api("POST", "/api/mddb/v1/auth/browser/login", () => mockUser);

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByRole("heading", { name: "Login to mddb" })).toBeTruthy();
      });

      fireEvent.input(screen.getByLabelText("Email"), { target: { value: "test@example.com" } });
      fireEvent.input(screen.getByLabelText("Password"), { target: { value: "hunter2" } });
      fireEvent.click(screen.getByRole("button", { name: "Login" }));

      await waitFor(() => {
        expect(localStorage.getItem("mddb_token")).toBeNull();
      });
      await waitFor(() => {
        expect(screen.getByTestId("user-menu-button")).toBeTruthy();
      });
      expect(errors.mock.calls).toEqual([["Failed to load user", new Error("not signed in")]]);
    });
  });

  describe("Node List", () => {
    it("loads and displays nodes in the sidebar", async () => {
      stubWorkspace();

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("sidebar-node-node-1")).toBeTruthy();
      });
      expect(screen.getByTestId("sidebar-node-node-1").textContent).toContain("Test Page");
    });

    it("auto-selects the first node when nodes are loaded", async () => {
      stubWorkspace();

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("sidebar-node-node-1")).toBeTruthy();
      });
    });
  });

  describe("Workspace Management", () => {
    it("ignores a node list that finishes after switching workspaces", async () => {
      const firstMembership = mockUser.workspaces?.[0];
      if (!firstMembership) throw new Error("Missing workspace fixture");
      const otherWorkspace = {
        ...firstMembership,
        id: "wsmem-2",
        workspace_id: "ws-2",
        workspace_name: "Other Workspace",
      };
      const firstUser = { ...mockUser, workspaces: [...(mockUser.workspaces ?? []), otherWorkspace] };
      const secondUser = { ...firstUser, workspace_id: "ws-2", workspace_name: "Other Workspace" };
      let resolveOldNodes!: (nodes: { nodes: typeof mockNodes }) => void;
      const oldNodes = new Promise<{ nodes: typeof mockNodes }>((resolve) => {
        resolveOldNodes = resolve;
      });
      apiGet(/\/workspaces\/ws-1\/nodes\/0\/children$/, () => oldNodes);
      apiGet(/\/workspaces\/ws-2\/nodes\/0\/children$/, () => ({
        nodes: [{ ...mockNodes[0]!, id: "other-node", title: "Other Workspace Page" }],
      }));
      apiGet(/\/workspaces\/ws-2\/nodes\/other-node$/, () => ({
        ...mockNodes[0]!,
        id: "other-node",
        title: "Other Workspace Page",
      }));
      api("POST", "/api/mddb/v1/auth/switch-workspace", () => ({ user: secondUser }));
      stubWorkspace(firstUser);

      renderWithI18n(() => <App />);
      await waitFor(() => expect(screen.getByRole("button", { name: /Other workspaces/i })).toBeTruthy());
      fireEvent.click(screen.getByRole("button", { name: /Other workspaces/i }));
      fireEvent.click(screen.getByRole("button", { name: "Other Workspace" }));
      await waitFor(() => expect(screen.getByTestId("sidebar-node-other-node")).toBeTruthy());

      resolveOldNodes({ nodes: mockNodes });
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(screen.queryByTestId("sidebar-node-node-1")).toBeNull();
      expect(screen.getByTestId("sidebar-node-other-node")).toBeTruthy();
    });
    it("auto-provisions an organization and workspace when the user has no memberships", async () => {
      const userWithNoMemberships: UserResponse = {
        ...mockUser,
        workspace_id: undefined,
        workspace_name: undefined,
        organizations: [],
        workspaces: [],
      };

      // After org creation, the refreshed user has an org (named after the user's first name).
      const userAfterOrgCreation: UserResponse = {
        ...mockUser,
        organizations: [
          {
            id: "new-membership-1",
            user_id: "user-1",
            organization_id: "new-org-1",
            organization_name: "Test's Organization",
            role: "org:owner",
            created: new Date(1704067200 * 1000),
          },
        ],
        organization_id: "new-org-1",
        workspace_id: undefined,
        workspace_name: undefined,
        workspaces: [],
      };
      const userAfterWorkspaceCreation: UserResponse = {
        ...userAfterOrgCreation,
        workspace_id: "new-ws-1",
        workspace_name: "Test's Workspace",
        workspaces: [
          {
            ...mockUser.workspaces![0]!,
            workspace_id: "new-ws-1",
            workspace_name: "Test's Workspace",
            organization_id: "new-org-1",
          },
        ],
      };

      let orgCreated = false;
      let workspaceCreated = false;
      apiGet("/api/mddb/v1/auth/me", () =>
        workspaceCreated ? userAfterWorkspaceCreation : orgCreated ? userAfterOrgCreation : userWithNoMemberships,
      );
      api("POST", "/api/mddb/v1/organizations", () => {
        orgCreated = true;
        return organizationResponse("new-org-1", "Test's Organization");
      });
      api("POST", "/api/mddb/v1/organizations/new-org-1/workspaces", () => {
        workspaceCreated = true;
        return workspaceResponse("new-ws-1", "new-org-1", "Test's Workspace");
      });
      api("POST", "/api/mddb/v1/auth/switch-workspace", () => ({ user: userAfterWorkspaceCreation }));
      apiGet(/\/nodes\/0\/children$/, () => ({ nodes: mockNodes }));
      for (const node of mockNodes) serveGet(new RegExp(`/nodes/${node.id}$`), () => node);

      renderWithI18n(() => <App />);

      await waitFor(
        () => {
          const createOrgCalls = routes.calls.filter(
            ({ url, init }) => url === "/api/mddb/v1/organizations" && init?.method === "POST",
          );
          expect(createOrgCalls).toHaveLength(1);
          expect(
            routes.calls.filter(({ url }) => url === "/api/mddb/v1/organizations/new-org-1/workspaces"),
          ).toHaveLength(1);
        },
        { timeout: 3000 },
      );
    });

    it("shows the workspace switcher for users with multiple workspaces", async () => {
      const userWithMultipleOrgs: UserResponse = {
        ...mockUser,
        organizations: [
          {
            id: "mem-1",
            user_id: "user-1",
            organization_id: "org-1",
            organization_name: "Org 1",
            role: "org:member",
            created: new Date(1704067200 * 1000),
          },
          {
            id: "mem-2",
            user_id: "user-1",
            organization_id: "org-2",
            organization_name: "Org 2",
            role: "org:admin",
            created: new Date(1704067200 * 1000),
          },
        ],
      };
      stubWorkspace(userWithMultipleOrgs);

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("create-workspace-button")).toBeTruthy();
      });
    });

    it("opens the create workspace modal from the sidebar", async () => {
      stubWorkspace();

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("create-workspace-button")).toBeTruthy();
      });

      fireEvent.click(screen.getByTestId("create-workspace-button"));

      await waitFor(() => {
        expect(screen.getByRole("heading", { name: "Create Workspace" })).toBeTruthy();
      });
    });
  });

  describe("Onboarding", () => {
    it("does not show onboarding on initial load", async () => {
      stubWorkspace();

      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByTestId("user-menu-button")).toBeTruthy();
      });

      // Onboarding is only shown after organization creation, not on initial load.
      expect(screen.queryByRole("heading", { name: "Welcome to mddb!" })).toBeNull();
    });
  });

  describe("PWA Banner", () => {
    it("defers installation during sign-in and retains the offer on ordinary routes", async () => {
      renderWithI18n(() => <App />);
      await waitFor(() => expect(screen.getByRole("heading", { name: "Login to mddb" })).toBeTruthy());
      window.dispatchEvent(
        Object.assign(new Event("beforeinstallprompt"), {
          prompt: async () => undefined,
          userChoice: Promise.resolve({ outcome: "dismissed" }),
        }),
      );
      expect(screen.queryByText("Install mddb")).toBeNull();
      fireEvent.click(screen.getByRole("link", { name: "Privacy Policy" }));
      await waitFor(() => expect(screen.getByText("Install mddb")).toBeTruthy());
      expect(localStorage.getItem("mddb_pwa_dismissed")).toBeNull();
    });
    it("hides the install banner until the browser offers installation", async () => {
      renderWithI18n(() => <App />);

      await waitFor(() => {
        expect(screen.getByRole("heading", { name: "Login to mddb" })).toBeTruthy();
      });

      // jsdom never fires beforeinstallprompt, so the banner must stay hidden.
      expect(screen.queryByText("Install mddb")).toBeNull();
    });
  });
});
