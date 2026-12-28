// Tests shared workspace preparation, canonical readiness, request retirement, and stage-aware retry.

import { organizationResponse, workspaceResponse } from "@tests/responses";
import { defaultErrorMessages } from "@gomodedev/gomode/web/ErrorMessages";
import { afterEach, beforeEach, describe, it } from "node:test";
import { render, cleanup } from "@solidjs/testing-library";
import { createSignal, Show } from "solid-js";
import { Router, Route, useNavigate } from "@solidjs/router";
import { HostModeProvider } from "@gomodedev/gomode/web/HostMode";
import type { NodeResponse, UserResponse } from "@sdk/types.gen";
import { OrgRoleOwner, WSRoleAdmin, WSRoleViewer } from "@sdk/types.gen";
import { expect, vi, waitFor } from "@tests/expect";
import { wireResponse } from "@tests/wire";
import { FetchRoutes } from "@tests/fetchRoutes";
import { AuthProvider, useAuth } from "./AuthContext";
import { WorkspaceDataProvider, useWorkspaceData } from "./WorkspaceDataContext";
import { WorkspaceNavigationProvider } from "./WorkspaceNavigationContext";
import { WorkspaceProvider, useWorkspace } from "./WorkspaceContext";
import { EventSourceProvider, PageRevisionProvider } from "./EventSourceContext";
import { GoModeProvider, useGoMode } from "../gomode/GoMode";
import { I18nProvider, useI18n } from "../i18n";

const account: UserResponse = {
  id: "account",
  email: "account@example.com",
  name: "Account",
  session_id: "session",
  created: new Date(1000),
  modified: new Date(1000),
  workspace_id: "workspace",
  workspace_role: WSRoleViewer,
  organization_id: "org",
  organizations: [
    { id: "org-member", user_id: "account", organization_id: "org", role: "org:member", created: new Date(1000) },
  ],
  workspaces: [
    {
      id: "workspace-member",
      user_id: "account",
      workspace_id: "workspace",
      organization_id: "org",
      role: WSRoleViewer,
      settings: { notifications: true },
      created: new Date(1000),
    },
  ],
  settings: { theme: "system", language: "en" },
};
const node = (id: string): NodeResponse => ({
  id,
  title: id,
  created: new Date(1000),
  modified: new Date(1000),
  has_page: true,
  has_table: false,
});
let user = account;
let data!: ReturnType<typeof useWorkspaceData>;
let workspace!: ReturnType<typeof useWorkspace>;
let i18n!: ReturnType<typeof useI18n>;
let auth!: ReturnType<typeof useAuth>;
let product!: ReturnType<typeof useGoMode>;
let navigate!: ReturnType<typeof useNavigate>;
class InitialEventSource extends EventTarget {
  static latest: InitialEventSource;
  onopen: ((event: Event) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  close = vi.fn();
  constructor() {
    super();
    InitialEventSource.latest = this;
  }
  // open opens a stream that did not resume, as the first stream of a page.
  // Its revision matches EventSourceContext.test.tsx: the provider keeps the
  // first revision it sees for the whole test process.
  open() {
    this.onopen?.(new Event("open"));
    this.dispatchEvent(
      new MessageEvent("server", {
        data: JSON.stringify({ revision: "rev-a", heartbeat_interval: 30, change_id: "c0", resumed: false }),
      }),
    );
  }
}
let rootResponses: Array<Promise<Response> | Response>;
let rootRequests: string[];
let routes: FetchRoutes;
let rootSignals: AbortSignal[];
let welcomeResponses: Array<Promise<Response> | Response>;
let welcomeSignals: AbortSignal[];
let writes: string[];

function Probe() {
  data = useWorkspaceData();
  i18n = useI18n();
  auth = useAuth();
  navigate = useNavigate();
  return null;
}
function RouteProbe() {
  workspace = useWorkspace();
  return null;
}
function ProductProbe() {
  product = useGoMode();
  return null;
}
function mount(path: string, toolsInitiallyMounted: boolean) {
  window.history.replaceState(null, "", path);
  const [tools, setTools] = createSignal(toolsInitiallyMounted);
  render(() => (
    <I18nProvider initialLocale="en">
      <AuthProvider>
        <Router
          root={(props) => (
            <HostModeProvider>
              <WorkspaceDataProvider>
                <WorkspaceNavigationProvider>
                  <Probe />
                  <Show when={tools()}>
                    <GoModeProvider>
                      <ProductProbe />
                      {props.children}
                    </GoModeProvider>
                  </Show>
                </WorkspaceNavigationProvider>
              </WorkspaceDataProvider>
            </HostModeProvider>
          )}
        >
          <Route path="/settings/*" component={() => null} />
          <Route
            path="/w/:wsId/*"
            component={() => (
              <PageRevisionProvider>
                <EventSourceProvider>
                  <WorkspaceProvider>
                    <RouteProbe />
                  </WorkspaceProvider>
                </EventSourceProvider>
              </PageRevisionProvider>
            )}
          />
        </Router>
      </AuthProvider>
    </I18nProvider>
  ));
  return () => setTools(true);
}
const empty = () => wireResponse({ nodes: [] });
// The preparation failure that a NOT_FOUND response leaves.
const notFound = `Could not load the workspace. ${defaultErrorMessages.errorNotFound}`;
// Provisioning and the welcome page report a failed creation.
const notCreated = `Could not set up the workspace. ${defaultErrorMessages.errorNotFound}`;

describe("WorkspaceDataContext", () => {
  beforeEach(() => {
    user = account;
    rootResponses = [];
    rootRequests = [];
    rootSignals = [];
    welcomeResponses = [];
    welcomeSignals = [];
    writes = [];
    window.goModeHost = {};
    routes = new FetchRoutes(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/auth/session")) return wireResponse({ user });
      if (url.endsWith("/auth/me")) return wireResponse(user);
      if (url.endsWith("/nodes/0/children")) {
        rootRequests.push(url);
        if (init?.signal) rootSignals.push(init.signal);
        const response = rootResponses.shift();
        if (!response) return routes.unexpected(url, init);
        return response;
      }
      // A user without a workspace provisions by creating an organization; one with a workspace writes its welcome
      // page.
      if (
        init?.method === "POST" &&
        (url === "/api/mddb/v1/organizations" || url === "/api/mddb/v1/workspaces/workspace/nodes/0/page/create")
      ) {
        writes.push(url);
        if (init.signal) welcomeSignals.push(init.signal);
        const response = welcomeResponses.shift();
        if (!response) return routes.unexpected(url, init);
        return response;
      }
      return routes.unexpected(url, init);
    });
    vi.spyOn(globalThis, "fetch").mockImplementation(routes.fetch);
  });
  afterEach(() => {
    cleanup();
    delete window.goModeHost;
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    routes.verify();
  });

  it("completes a cold-settings empty snapshot without route-owned provisioning and caches empty success", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(empty());
    mount("/settings/user", true);
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    for (let i = 0; i < 3; i++) await data.prepareWorkspace();
    expect(rootRequests).toHaveLength(1);
    expect(writes).toEqual([]);
  });

  it("defers a forced initial read until the replacement owner's dictionary is ready", async () => {
    rootResponses.push(empty());
    mount("/settings/user", true);
    await waitFor(() => expect(data.ready()).toBe(true));
    i18n.setLocale("fr");
    expect(i18n.ready()).toBe(false);
    auth.setUser({ ...account, workspace_id: "replacement" });
    rootResponses.push(empty());
    const forced = data.refreshRoots();
    expect(rootRequests).toHaveLength(1);
    await forced;
    await waitFor(() => expect(data.ready()).toBe(true));
    expect(rootRequests).toHaveLength(2);
  });

  it("registers tools before delayed empty data and accepts data before the tool owner mounts", async () => {
    const snapshot = Promise.withResolvers<Response>();
    rootResponses.push(snapshot.promise);
    mount("/settings/user", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    expect(product.preparation()?.ready()).toBe(false);
    snapshot.resolve(empty());
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    cleanup();
    rootResponses.push(empty());
    const mountTools = mount("/settings/user", false);
    await waitFor(() => expect(data.ready()).toBe(true));
    mountTools();
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
  });

  it("completes an empty viewer workspace with one authoritative read", async () => {
    rootResponses.push(empty());
    mount("/w/@workspace", true);
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    expect(rootRequests).toHaveLength(1);
    expect(writes).toEqual([]);
  });

  it("prepares empty roots through welcome initialization and the canonical read", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(empty(), empty());
    welcomeResponses.push(wireResponse({ id: "welcome" }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    expect([...data.nodes]).toEqual([]);
    expect(rootRequests).toHaveLength(2);
    expect(writes).toHaveLength(1);
  });

  it("keeps stream invalidations behind welcome initialization and its final canonical read", async () => {
    vi.stubGlobal("EventSource", InitialEventSource);
    user = { ...account, workspace_role: WSRoleAdmin };
    const welcome = Promise.withResolvers<Response>();
    const final = Promise.withResolvers<Response>();
    const fresh = Promise.withResolvers<Response>();
    rootResponses.push(empty(), final.promise, fresh.promise);
    welcomeResponses.push(welcome.promise);
    mount("/w/@workspace", true);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(product.preparation()?.ready()).toBe(false);
    expect(data.ready()).toBe(false);
    InitialEventSource.latest.open();
    expect(rootRequests).toHaveLength(1);
    expect(data.ready()).toBe(false);
    expect(product.preparation()?.ready()).toBe(false);
    welcome.resolve(wireResponse({ id: "welcome" }));
    await waitFor(() => expect(rootRequests).toHaveLength(2));
    InitialEventSource.latest.open();
    final.resolve(empty());
    await waitFor(() => expect(rootRequests).toHaveLength(3));
    expect(product.preparation()?.ready()).toBe(false);
    fresh.resolve(wireResponse({ nodes: [node("welcome")] }));
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
  });

  it("aborts an old workspace read before its held response is released", async () => {
    const old = Promise.withResolvers<Response>();
    rootResponses.push(old.promise);
    mount("/settings/user", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    rootResponses.push(empty());
    auth.setUser({ ...account, workspace_id: "replacement" });
    try {
      await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
      await waitFor(() => expect(rootSignals[0]!.aborted).toBe(true));
    } finally {
      old.resolve(wireResponse({ nodes: [node("retired")] }));
    }
    await waitFor(() => expect(data.nodes).toEqual([]));
  });

  it("keeps cached roots usable after a refresh fails without restarting the failed read", async () => {
    rootResponses.push(wireResponse({ nodes: [node("current")] }));
    mount("/settings/user", true);
    await waitFor(() => expect(data.ready()).toBe(true));
    rootResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Refresh unavailable" } }, { status: 404 }));
    await expect(data.refreshRoots()).rejects.toThrow("Refresh unavailable");
    expect(data.ready()).toBe(true);
    await expect(data.prepareWorkspace()).resolves.toEqual([node("current")]);
    await expect(data.refreshRoots()).rejects.toThrow("Refresh unavailable");
    expect(data.preparationError()?.text).toBe(notFound);
    expect(rootRequests).toHaveLength(2);
    rootResponses.push(empty());
    await data.retryPreparation();
    expect(data.preparationError()).toBeNull();
    expect(data.nodes).toEqual([]);
    expect(rootRequests).toHaveLength(3);
  });

  it("requires explicit retry after failure and queues invalidated canonical reads under the same owner", async () => {
    rootResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Roots unavailable" } }, { status: 404 }));
    mount("/settings/user", true);
    await waitFor(() => expect(data.preparationError()?.text).toBe(notFound));
    await expect(data.prepareWorkspace()).rejects.toThrow("Roots unavailable");
    await expect(data.refreshRoots()).rejects.toThrow("Roots unavailable");
    expect(rootRequests).toHaveLength(1);
    rootResponses.push(empty());
    await data.retryPreparation();
    await data.prepareWorkspace();
    expect(rootRequests).toHaveLength(2);
    const response = Promise.withResolvers<Response>();
    const fresh = Promise.withResolvers<Response>();
    rootResponses.push(response.promise, fresh.promise);
    const refresh = data.refreshRoots();
    const preparation = data.prepareWorkspace();
    const joinedRefresh = data.refreshRoots();
    expect(rootRequests).toHaveLength(3);
    expect(data.ready()).toBe(true);
    response.resolve(wireResponse({ nodes: [node("obsolete")] }));
    await waitFor(() => expect(rootRequests).toHaveLength(4));
    expect(rootSignals[2]!.aborted).toBe(false);
    expect(data.nodes.some((entry) => entry.id === "obsolete")).toBe(false);
    fresh.resolve(wireResponse({ nodes: [node("current")] }));
    await Promise.all([refresh, preparation, joinedRefresh]);
    expect(data.nodes[0]?.id).toBe("current");
    expect(rootRequests).toHaveLength(4);
  });

  for (const initial of ["workspace", "settings"] as const) {
    it(`keeps failed ${initial} roots across route changes and retries with current route admission`, async () => {
      user = { ...account, workspace_role: WSRoleAdmin };
      rootResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Roots unavailable" } }, { status: 404 }));
      mount(initial === "workspace" ? "/w/@workspace" : "/settings/user", true);
      await waitFor(() => expect(data.preparationError()?.text).toBe(notFound));
      const failure = data.preparationError();
      rootResponses.push(empty());
      if (initial === "settings") {
        welcomeResponses.push(wireResponse({ id: "welcome" }));
        rootResponses.push(wireResponse({ nodes: [node("welcome")] }));
      }
      const destination = initial === "workspace" ? "/settings/user" : "/w/@workspace";
      navigate(destination);
      await waitFor(() => expect(window.location.pathname).toBe(destination));
      expect(rootRequests).toHaveLength(1);
      expect(writes).toHaveLength(0);
      expect(data.preparationError()).toBe(failure);
      expect(rootSignals[0]!.aborted).toBe(false);
      await data.retryPreparation();
      expect(rootSignals[0]!.aborted).toBe(true);
      expect(data.preparationError()).toBeNull();
      expect(data.ready()).toBe(true);
      if (initial === "workspace") {
        expect(writes).toHaveLength(0);
        expect(rootRequests).toHaveLength(2);
        welcomeResponses.push(wireResponse({ id: "welcome" }));
        rootResponses.push(wireResponse({ nodes: [node("welcome")] }));
        navigate("/w/@workspace");
        await waitFor(() => expect(data.nodes[0]?.id).toBe("welcome"));
      }
      expect(writes).toHaveLength(1);
      expect(rootRequests).toHaveLength(3);
    });
  }

  it("retains a failed refresh and its cached snapshot through both route policies", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(wireResponse({ nodes: [node("current")] }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.ready()).toBe(true));
    rootResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Refresh unavailable" } }, { status: 404 }));
    await expect(data.refreshRoots()).rejects.toThrow("Refresh unavailable");
    const failure = data.preparationError();
    rootResponses.push(empty());
    for (const destination of ["/settings/user", "/w/@workspace"]) {
      navigate(destination);
      await waitFor(() => expect(window.location.pathname).toBe(destination));
      expect(data.preparationError()).toBe(failure);
      expect(data.nodes[0]?.id).toBe("current");
      expect(data.ready()).toBe(true);
      expect(rootRequests).toHaveLength(2);
    }
    await data.retryPreparation();
    expect(data.preparationError()).toBeNull();
    expect(data.nodes).toEqual([]);
    navigate("/settings/user");
    navigate("/w/@workspace");
    expect(rootRequests).toHaveLength(3);
    expect(writes).toHaveLength(0);
  });

  for (const stage of ["welcome", "final-read"] as const) {
    it(`retains the failed ${stage} stage on settings entry and retries without a welcome write`, async () => {
      user = { ...account, workspace_role: WSRoleAdmin };
      rootResponses.push(empty());
      const failure = wireResponse(
        { error: { code: "NOT_FOUND", message: "Preparation unavailable" } },
        { status: 404 },
      );
      welcomeResponses.push(stage === "welcome" ? failure : wireResponse({ id: "welcome" }));
      if (stage === "final-read") rootResponses.push(failure);
      mount("/w/@workspace", true);
      await waitFor(() => expect(data.preparationError()?.text).toBe(stage === "welcome" ? notCreated : notFound));
      const error = data.preparationError();
      const reads = rootRequests.length;
      rootResponses.push(empty());
      navigate("/settings/user");
      await waitFor(() => expect(window.location.pathname).toBe("/settings/user"));
      expect(data.preparationError()).toBe(error);
      expect(rootRequests).toHaveLength(reads);
      await data.retryPreparation();
      expect(writes).toHaveLength(1);
      expect(rootRequests).toHaveLength(reads + 1);
      expect(data.preparationError()).toBeNull();
      expect(data.ready()).toBe(true);
    });
  }

  it("keeps provisioning failure until explicit retry and respects read-only settings on retry", async () => {
    user = { ...account, workspace_id: undefined, workspace_role: undefined, organizations: [], workspaces: [] };
    welcomeResponses.push(
      wireResponse({ error: { code: "NOT_FOUND", message: "Provision unavailable" } }, { status: 404 }),
    );
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.preparationError()?.text).toBe(notCreated));
    const failure = data.preparationError();
    navigate("/settings/user");
    await waitFor(() => expect(window.location.pathname).toBe("/settings/user"));
    expect(data.preparationError()).toBe(failure);
    expect(writes).toHaveLength(1);
    await data.retryPreparation();
    expect(data.preparationError()).toBeNull();
    expect(data.needsWorkspace()).toBe(true);
    expect(writes).toHaveLength(1);
  });

  it("retries a failed welcome write before publishing its final roots", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(empty());
    welcomeResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Welcome failed" } }, { status: 404 }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.preparationError()).not.toBeNull());
    expect(rootRequests).toHaveLength(1);
    expect(product.preparation()?.ready()).toBe(false);
    welcomeResponses.push(wireResponse({ id: "welcome" }));
    rootResponses.push(wireResponse({ nodes: [node("welcome")] }));
    await data.retryPreparation();
    expect(writes).toHaveLength(2);
    expect(rootRequests).toHaveLength(2);
    expect(data.preparationError()).toBeNull();
    expect(product.preparation()?.ready()).toBe(true);
  });

  it("settles a failed welcome retry by reading when current permission no longer allows creation", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(empty());
    welcomeResponses.push(wireResponse({ error: { code: "FORBIDDEN", message: "Creation denied" } }, { status: 403 }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.preparationError()).not.toBeNull());
    auth.setUser({ ...user, workspace_role: WSRoleViewer });
    rootResponses.push(empty());
    await data.retryPreparation();
    expect(writes).toHaveLength(1);
    expect(data.preparationError()).toBeNull();
    expect(data.ready()).toBe(true);
  });

  for (const stage of ["provision", "roots", "welcome", "final-read"] as const) {
    it(`keeps the ${stage} preparation failure independent of route error replacement and clearing`, async () => {
      user = { ...account, workspace_role: WSRoleAdmin };
      const failure = wireResponse({ error: { code: "NOT_FOUND", message: `${stage} unavailable` } }, { status: 404 });
      if (stage === "provision") {
        user = { ...account, workspace_id: undefined, workspace_role: undefined, organizations: [], workspaces: [] };
        welcomeResponses.push(failure);
      } else if (stage === "roots") rootResponses.push(failure);
      else {
        rootResponses.push(empty());
        welcomeResponses.push(stage === "welcome" ? failure : wireResponse({ id: "welcome" }));
        if (stage === "final-read") rootResponses.push(failure);
      }
      mount("/w/@workspace", true);
      await waitFor(() =>
        expect(data.preparationError()?.text).toBe(
          stage === "provision" || stage === "welcome" ? notCreated : notFound,
        ),
      );
      const message = data.preparationError();
      const unrelated = { text: "Unrelated node failure", details: null };
      workspace.setLoadError(unrelated);
      expect(workspace.loadError()).toBe(unrelated);
      expect(data.preparationError()).toBe(message);
      workspace.setLoadError(null);
      expect(workspace.loadError()).toBeNull();
      expect(data.preparationError()).toBe(message);
      expect(data.ready()).toBe(false);
    });
  }

  it("recovers initial failure without resetting usable readiness for ordinary refreshes", async () => {
    rootResponses.push(wireResponse({ error: { code: "NOT_FOUND", message: "Missing" } }, { status: 404 }));
    mount("/settings/user", true);
    await waitFor(() => expect(data.preparationError()).not.toBeNull());
    expect(product.preparation()?.ready()).toBe(false);
    rootResponses.push(empty());
    await data.retryPreparation();
    expect(product.preparation()?.ready()).toBe(true);
    const next = Promise.withResolvers<Response>();
    rootResponses.push(next.promise);
    const refresh = data.refreshRoots();
    expect(product.preparation()?.ready()).toBe(true);
    next.resolve(empty());
    await refresh;
  });

  it("invalidates replacement workspaces and ignores old snapshots, without stranding a settings transition", async () => {
    const old = Promise.withResolvers<Response>();
    rootResponses.push(old.promise);
    mount("/settings/user", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    const first = product.preparation()!;
    const retiredRead = data.refreshRoots();
    const retiredResult = retiredRead.catch((error: unknown) => error);
    rootResponses.push(empty());
    auth.setUser({ ...account, workspace_id: "replacement" });
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    expect(first.ready()).toBe(false);
    old.resolve(wireResponse({ nodes: [node("retired")] }));
    expect(await retiredResult).toMatchObject({ name: "AbortError" });
    expect(data.nodes).toEqual([]);
    expect(rootRequests).toHaveLength(2);
    navigate("/w/@replacement");
    expect(product.preparation()?.ready()).toBe(true);
  });

  it("leaving an initializing workspace releases its barrier without route-only writes on settings", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    const snapshot = Promise.withResolvers<Response>();
    rootResponses.push(snapshot.promise);
    mount("/w/@workspace", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    rootResponses.push(empty());
    navigate("/settings/user");
    try {
      await waitFor(() => expect(rootSignals[0]!.aborted).toBe(true));
      await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    } finally {
      snapshot.resolve(empty());
    }
    expect(rootRequests).toHaveLength(2);
    expect(writes).toEqual([]);
  });

  it("keeps settings read-only without a workspace and settles members needing access", async () => {
    user = { ...account, workspace_id: undefined, workspace_role: undefined, workspaces: [] };
    mount("/settings/user", true);
    await waitFor(() => expect(data.needsWorkspace()).toBe(true));
    expect(writes).toEqual([]);
    expect(rootRequests).toEqual([]);
    navigate("/onboarding");
    await waitFor(() => expect(data.needsWorkspace()).toBe(true));
    expect(writes).toEqual([]);
  });

  it("enriches cold settings on workspace entry without revoking usable readiness or recreating deleted welcome", async () => {
    user = { ...account, workspace_role: WSRoleAdmin };
    rootResponses.push(empty());
    mount("/settings/user", true);
    await waitFor(() => expect(product.preparation()?.ready()).toBe(true));
    const welcome = Promise.withResolvers<Response>();
    welcomeResponses.push(welcome.promise);
    rootResponses.push(wireResponse({ nodes: [node("welcome")] }));
    navigate("/w/@workspace");
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(product.preparation()?.ready()).toBe(true);
    welcome.resolve(wireResponse({ id: "welcome" }));
    await waitFor(() => expect(data.nodes).toHaveLength(1));
    rootResponses.push(empty());
    await data.refreshRoots();
    navigate("/settings/user");
    navigate("/w/@workspace");
    expect(writes).toHaveLength(1);
    expect(rootRequests).toHaveLength(3);
    expect(product.preparation()?.ready()).toBe(true);
  });

  it("hands first-workspace provisioning to its successor without retiring the canonical preparation", async () => {
    user = { ...account, workspace_id: undefined, workspace_role: undefined, organizations: [], workspaces: [] };
    const original = vi.mocked(globalThis.fetch).getMockImplementation()!;
    const provisioningSignals: AbortSignal[] = [];
    vi.mocked(globalThis.fetch).mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.method === "POST" && !url.endsWith("/page/create")) {
        if (init.signal) provisioningSignals.push(init.signal);
        if (url.endsWith("/organizations")) {
          user = { ...user, organizations: [{ ...account.organizations![0]!, role: OrgRoleOwner }] };
          return wireResponse(organizationResponse("org", "Organization"));
        }
        if (url.endsWith("/workspaces")) return wireResponse(workspaceResponse("workspace", "org", "Workspace"));
        if (url.endsWith("/switch-workspace")) {
          user = { ...account, workspace_role: WSRoleAdmin };
          return wireResponse({ user });
        }
        return routes.unexpected(url, init);
      }
      return original(input, init);
    });
    const welcome = Promise.withResolvers<Response>();
    const canonical = Promise.withResolvers<Response>();
    rootResponses.push(empty(), canonical.promise);
    welcomeResponses.push(welcome.promise);
    mount("/onboarding", true);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(provisioningSignals).toHaveLength(3);
    // Observe retirement directly while both successor responses remain held.
    await waitFor(() => expect(provisioningSignals.every((signal) => signal.aborted)).toBe(true));
    expect(welcomeSignals[0]!.aborted).toBe(false);
    expect(data.ready()).toBe(false);
    welcome.resolve(wireResponse({ id: "welcome" }));
    await waitFor(() => expect(rootRequests).toHaveLength(2));
    expect(data.ready()).toBe(false);
    canonical.resolve(wireResponse({ nodes: [node("welcome")] }));
    await waitFor(() => expect(data.ready()).toBe(true));
    expect(data.nodes[0]?.id).toBe("welcome");
    expect(welcomeSignals[0]!.aborted).toBe(false);
  });

  for (const recoveredNodes of [[], [node("welcome")]]) {
    it(`recovers a failed post-welcome final read with a successful ${recoveredNodes.length === 0 ? "empty" : "populated"} retry`, async () => {
      user = { ...account, workspace_role: WSRoleAdmin };
      rootResponses.push(
        empty(),
        wireResponse({ error: { code: "NOT_FOUND", message: "Final read failed" } }, { status: 404 }),
      );
      welcomeResponses.push(wireResponse({ id: "welcome" }));
      mount("/w/@workspace", true);
      await waitFor(() => {
        expect(data.preparationError()).not.toBeNull();
        expect(data.loadingNodes()).toBe(false);
      });
      expect(rootRequests).toHaveLength(2);
      expect(writes).toHaveLength(1);
      expect(product.preparation()?.ready()).toBe(false);
      rootResponses.push(wireResponse({ nodes: recoveredNodes }));
      await data.retryPreparation();
      expect(data.nodes).toEqual(recoveredNodes);
      expect(data.preparationError()).toBeNull();
      expect(product.preparation()?.ready()).toBe(true);
      expect(rootRequests).toHaveLength(3);
      expect(writes).toHaveLength(1);
    });
  }

  it("refreshes a pre-subscription root snapshot when the first stream opens", async () => {
    vi.stubGlobal("EventSource", InitialEventSource);
    const initial = Promise.withResolvers<Response>();
    rootResponses.push(initial.promise, wireResponse({ nodes: [node("fresh")] }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    InitialEventSource.latest.open();
    initial.resolve(wireResponse({ nodes: [node("obsolete")] }));
    await waitFor(() => expect(data.nodes.map((value) => value.id)).toEqual(["fresh"]));
    expect(rootRequests).toHaveLength(2);
    expect(product.preparation()?.ready()).toBe(true);
  });

  it("coalesces forced refreshes behind an obsolete root read and ignores its failure", async () => {
    const initial = Promise.withResolvers<Response>();
    rootResponses.push(initial.promise, wireResponse({ nodes: [node("fresh")] }));
    mount("/settings/user", true);
    await waitFor(() => expect(rootRequests).toHaveLength(1));
    const first = data.refreshRoots();
    const second = data.refreshRoots();
    initial.resolve(wireResponse({ error: { code: "NOT_FOUND", message: "Old read failed" } }, { status: 404 }));
    await Promise.all([first, second]);
    expect(data.nodes.map((value) => value.id)).toEqual(["fresh"]);
    expect(data.preparationError()).toBeNull();
    expect(rootRequests).toHaveLength(2);
  });

  it("repeats an initial selected-page read that predates first stream synchronization", async () => {
    vi.stubGlobal("EventSource", InitialEventSource);
    const initial = Promise.withResolvers<Response>();
    let pageReads = 0;
    const fetch = vi.mocked(globalThis.fetch).getMockImplementation()!;
    vi.mocked(globalThis.fetch).mockImplementation((input, init) => {
      if (String(input).endsWith("/nodes/page")) {
        pageReads++;
        return pageReads === 1
          ? initial.promise
          : Promise.resolve(wireResponse({ ...node("page"), title: "Fresh page" }));
      }
      return fetch(input, init);
    });
    rootResponses.push(wireResponse({ nodes: [node("page")] }), wireResponse({ nodes: [node("page")] }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.ready()).toBe(true));
    const loading = workspace.loadNode("page", { refresh: false });
    await waitFor(() => expect(pageReads).toBe(1));
    InitialEventSource.latest.open();
    initial.resolve(wireResponse({ ...node("page"), title: "Obsolete page" }));
    await loading;
    expect(workspace.selectedNodeData()?.title).toBe("Fresh page");
    expect(pageReads).toBe(2);
  });

  it("rejects an obsolete child-list snapshot after the synchronized root snapshot commits", async () => {
    vi.stubGlobal("EventSource", InitialEventSource);
    const initial = Promise.withResolvers<Response>();
    let childReads = 0;
    const fetch = vi.mocked(globalThis.fetch).getMockImplementation()!;
    vi.mocked(globalThis.fetch).mockImplementation((input, init) => {
      if (String(input).endsWith("/nodes/parent/children")) {
        childReads++;
        return childReads === 1 ? initial.promise : Promise.resolve(wireResponse({ nodes: [node("fresh child")] }));
      }
      return fetch(input, init);
    });
    rootResponses.push(wireResponse({ nodes: [node("parent")] }), wireResponse({ nodes: [node("parent")] }));
    mount("/w/@workspace", true);
    await waitFor(() => expect(data.ready()).toBe(true));
    const loading = workspace.fetchNodeChildren("parent");
    await waitFor(() => expect(childReads).toBe(1));
    InitialEventSource.latest.open();
    await waitFor(() => {
      expect(rootRequests).toHaveLength(2);
      expect(data.loadingNodes()).toBe(false);
    });
    initial.resolve(wireResponse({ nodes: [node("obsolete child")] }));
    await loading;
    expect(data.nodes[0]?.children?.map((value) => value.id)).toEqual(["fresh child"]);
    expect(childReads).toBe(2);
  });
});
