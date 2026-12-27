// Main application component with router setup.

import {
  Show,
  Switch,
  Match,
  Suspense,
  createMemo,
  createRenderEffect,
  onCleanup,
  type ParentComponent,
} from "solid-js";
import { Router, Route, Navigate, A, useParams } from "@solidjs/router";
import styles from "./App.module.css";
import { AuthProvider, useAuth, NotificationProvider, PageRevisionProvider } from "./contexts";
import { RecordDraftProvider } from "./contexts/RecordDraftContext";
import AppErrorBoundary from "./components/ErrorBoundary";
import { HostModeProvider } from "@gomodedev/gomode/web/HostMode";
import { WorkspaceDataProvider } from "./contexts/WorkspaceDataContext";
import { WorkspaceNavigationProvider } from "./contexts/WorkspaceNavigationContext";
import { GoModeProvider } from "./gomode/GoMode";
import PWAInstallBanner from "./components/PWAInstallBanner";
import Auth from "./components/Auth";
import { useNavigationError } from "./hooks/useNavigationError";
import AcceptInvitation from "./components/AcceptInvitation";
import VerifyEmail, { VERIFY_EMAIL_PATH } from "./components/VerifyEmail";
import { DeviceLoginRoute, DeviceApprovalRoute } from "./gomode/DeviceLogin";
import Privacy from "./components/Privacy";
import Terms from "./components/Terms";
import Onboarding from "./sections/Onboarding";
import { stripSlug, workspaceUrl } from "./utils/urls";
import { accountTheme } from "./theme";

// Route components are imported directly rather than through lazy(). The router renders a
// route it is navigating to before it commits the location and again afterwards, so a route
// component is instantiated more than once per navigation. From solid-js 1.9.14 lazy() drops
// its cached accessor on disposal and the resource behind it releases its Suspense
// registration, so the instance rendered after that disposal waits on a load it can never
// observe. Importing these directly removes the only state either render could tear down.

// Import settings section and route components (not lazy - needed for nested routes)
import SettingsSection, {
  ProfileSettingsRoute,
  WorkspaceSettingsRoute,
  OrgSettingsRoute,
  ServerSettingsGuard,
  SettingsRedirect,
} from "./sections/SettingsSection";

// Import workspace section and route components (not lazy - needed for nested routes)
import WorkspaceSection, { WorkspaceLayout, WorkspaceRoot, NodeView } from "./sections/WorkspaceSection";

// Loading fallback for routes that suspend
function RouteLoading() {
  return <div class={styles.routeMessage}>Loading...</div>;
}

// 404 page for unmatched routes - shows explicit error instead of silent redirect
function NotFound() {
  const path = window.location.pathname;
  console.error("404: Route not found:", path);
  return (
    <div class={styles.routeMessage}>
      <h1>Page Not Found</h1>
      <p>
        The path <code>{path}</code> doesn't exist.
      </p>
      <A href="/login">Go to login</A>
    </div>
  );
}

// Route guard that redirects unauthenticated users to /login
const RequireAuth: ParentComponent = (props) => {
  const { user, identity, ready, api } = useAuth();
  // Remounts the account's views on each identity change, which the auth context makes in place, so no view
  // state outlives its account or session.
  const account = createMemo(() => (user() ? identity() : null));

  // Wait for auth check to complete before making decisions
  return (
    <Show when={ready()} fallback={<RouteLoading />}>
      <Show when={account()} keyed fallback={<Navigate href="/login" />}>
        <NotificationProvider api={api}>{props.children}</NotificationProvider>
      </Show>
    </Show>
  );
};

// Auth route that redirects authenticated users away from login
function AuthRoute() {
  const { user, login, ready } = useAuth();
  const navigationError = useNavigationError();

  // Wait for auth check to complete before making decisions
  return (
    <Switch fallback={<RouteLoading />}>
      <Match when={ready() && user()?.workspace_id}>
        <Navigate href={`/w/@${user()?.workspace_id}`} />
      </Match>
      <Match when={ready() && user() && !user()?.workspace_id}>
        <Navigate href="/onboarding" />
      </Match>
      <Match when={ready() && !user()}>
        <Suspense fallback={<RouteLoading />}>
          <Auth navigationError={navigationError} onLogin={login} />
        </Suspense>
      </Match>
    </Switch>
  );
}

// Root redirect - send to login or workspace based on auth state
function RootRedirect() {
  const { user, ready } = useAuth();

  // Wait for auth check to complete before making decisions
  // Use Switch/Match for more explicit control over which Navigate renders
  return (
    <Switch fallback={<RouteLoading />}>
      <Match when={ready() && user()?.workspace_id}>
        <Navigate href={`/w/@${user()?.workspace_id}`} />
      </Match>
      <Match when={ready() && user() && !user()?.workspace_id}>
        {/* User is authenticated but has no workspace - send to onboarding */}
        <Navigate href="/onboarding" />
      </Match>
      <Match when={ready() && !user()}>
        <Navigate href="/login" />
      </Match>
    </Switch>
  );
}

// Settings section wrapper with auth guard
const SettingsSectionWithAuth: ParentComponent = (props) => {
  return (
    <RequireAuth>
      <Suspense fallback={<RouteLoading />}>
        <SettingsSection>{props.children}</SettingsSection>
      </Suspense>
    </RequireAuth>
  );
};

// Workspace section wrapper with auth guard
const WorkspaceSectionWithAuth: ParentComponent = (props) => {
  const { user } = useAuth();
  const params = useParams<{ wsId: string }>();
  const redirect = () => {
    const current = user();
    return current?.workspace_id ? workspaceUrl(current.workspace_id, current.workspace_name) : "/onboarding";
  };
  return (
    <RequireAuth>
      <Show
        when={!user()?.workspace_id || stripSlug(params.wsId || "") === user()?.workspace_id}
        fallback={<Navigate href={redirect()} />}
      >
        <Suspense fallback={<RouteLoading />}>
          <WorkspaceSection>{props.children}</WorkspaceSection>
        </Suspense>
      </Show>
    </RequireAuth>
  );
};

// App routes wrapped in router
function AppRoutes() {
  const { user } = useAuth();
  const root = document.documentElement;
  const systemTheme = window.matchMedia("(prefers-color-scheme: dark)");
  const themeColor = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
  const applyTheme = (theme: "light" | "dark") => {
    // The document retains its last scheme if a fatal route error replaces this subtree.
    root.dataset.theme = theme;
    if (themeColor) {
      themeColor.content = getComputedStyle(root).getPropertyValue("--c-surface-toolbar").trim();
      themeColor.removeAttribute("media");
    }
  };
  createRenderEffect(() => {
    const preference = accountTheme(user());
    if (preference !== "system") {
      applyTheme(preference);
      return;
    }
    const applySystem = () => applyTheme(systemTheme.matches ? "dark" : "light");
    applySystem();
    systemTheme.addEventListener("change", applySystem);
    onCleanup(() => systemTheme.removeEventListener("change", applySystem));
  });

  return (
    <Router
      explicitLinks
      root={(props) => (
        <HostModeProvider>
          <WorkspaceDataProvider>
            <WorkspaceNavigationProvider>
              <GoModeProvider>{props.children}</GoModeProvider>
            </WorkspaceNavigationProvider>
          </WorkspaceDataProvider>
          <PWAInstallBanner />
        </HostModeProvider>
      )}
    >
      {/* Public routes */}
      <Route path="/login" component={AuthRoute} />
      <Route path="/accept-invitation/:kind" component={AcceptInvitation} />
      <Route path={VERIFY_EMAIL_PATH} component={VerifyEmail} />
      <Route path="/device-login" component={DeviceLoginRoute} />
      <Route path="/device" component={DeviceApprovalRoute} />
      <Route
        path="/onboarding"
        component={() => (
          <RequireAuth>
            <Suspense fallback={<RouteLoading />}>
              <Onboarding />
            </Suspense>
          </RequireAuth>
        )}
      />
      <Route
        path="/privacy"
        component={() => (
          <Suspense fallback={<RouteLoading />}>
            <Privacy />
          </Suspense>
        )}
      />
      <Route
        path="/terms"
        component={() => (
          <Suspense fallback={<RouteLoading />}>
            <Terms />
          </Suspense>
        )}
      />

      {/* Protected settings routes with nested routing */}
      <Route path="/settings" component={SettingsSectionWithAuth}>
        <Route path="/" component={SettingsRedirect} />
        <Route path="/user" component={ProfileSettingsRoute} />
        <Route path="/server" component={ServerSettingsGuard} />
        <Route path="/workspace/:wsId" component={WorkspaceSettingsRoute} />
        <Route path="/org/:orgId" component={OrgSettingsRoute} />
      </Route>

      {/* Protected workspace routes with nested routing */}
      <Route path="/w/:wsId" component={WorkspaceSectionWithAuth}>
        <Route path="/" component={WorkspaceLayout}>
          <Route path="/" component={WorkspaceRoot} />
          <Route path="/:nodeId" component={NodeView} />
        </Route>
      </Route>

      {/* Root redirect */}
      <Route path="/" component={RootRedirect} />

      {/* Catch-all 404 - shows explicit error instead of silent redirect */}
      <Route path="*" component={NotFound} />
    </Router>
  );
}

// Root component that provides global context
export default function App() {
  return (
    <PageRevisionProvider>
      <AppErrorBoundary>
        <AuthProvider>
          <RecordDraftProvider>
            <AppRoutes />
          </RecordDraftProvider>
        </AuthProvider>
      </AppErrorBoundary>
    </PageRevisionProvider>
  );
}
