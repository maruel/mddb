// Owns cookie account state, page-bound frontend preparation, and in-place session transitions.

import {
  createContext,
  useContext,
  createSignal,
  createMemo,
  createEffect,
  batch,
  onMount,
  onCleanup,
  type ParentComponent,
  type Accessor,
  Show,
} from "solid-js";
import { createApi, type Api } from "../useApi";
import type { UserResponse } from "@sdk/types.gen";
import { createFrontendPreparationClient, type FrontendPreparation } from "@gomodedev/gomode/web/FrontendVoiceTools";
import { accountLocale, useI18n } from "../i18n";
import { Alert } from "../components/shared/Alert";

export interface AuthContextValue {
  user: Accessor<UserResponse | null>;
  identity: Accessor<number>;
  frontendIdentity: Accessor<FrontendPreparation | null>;
  ready: Accessor<boolean>;
  api: Accessor<Api>;
  wsApi: Accessor<ReturnType<Api["ws"]> | null>;
  orgApi: Accessor<ReturnType<Api["org"]> | null>;
  login: (user: UserResponse) => void;
  logout: () => Promise<void>;
  setUser: (user: UserResponse | null) => void;
  /**
   * Re-reads the cookie's identity in place: mounted views keep rendering and follow a changed account or
   * session, or a sign-out, in one update.
   */
  refreshUser: () => Promise<void>;
}
export const AuthContext = createContext<AuthContextValue>();
const authEventKey = "mddb_auth_changed";

export const AuthProvider: ParentComponent = (props) => {
  const nativeFrontend = createFrontendPreparationClient();
  const { setLocale, t } = useI18n();
  const [user, setUser] = createSignal<UserResponse | null>(null);
  const [ready, setReady] = createSignal(false);
  const [identity, setIdentity] = createSignal(0);
  const [logoutFailed, setLogoutFailed] = createSignal(false);
  let generation = 0;
  let disposed = false;
  const [frontendIdentity, setFrontendIdentity] = createSignal<FrontendPreparation | null>(null);
  let nativeIdentity: FrontendPreparation | null = null;
  const publishNativeAuth = (message: Record<string, unknown>) => {
    if (disposed) return;
    nativeIdentity?.dispose();
    nativeIdentity = nativeFrontend.publishAuth(message);
    setFrontendIdentity(message.authChanged === true && message.nativeAccess === true ? nativeIdentity : null);
  };
  onCleanup(() => {
    disposed = true;
    nativeIdentity?.dispose();
  });
  createEffect(() => {
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- API or persisted data can omit fields despite the generated types.
    setLocale(accountLocale(user()?.settings?.language));
  });
  // Every identity transition starts here: it tells the native shell and invalidates work scoped to the old identity.
  const begin = () => {
    generation++;
    publishNativeAuth({ authChanging: true });
    setIdentity(generation);
    return generation;
  };
  // Starts a transition whose identity stays unknown until settle: the first load and logout. Account-bound views
  // unmount meanwhile; every later re-read uses adopt.
  const changing = () =>
    batch(() => {
      const id = begin();
      setUser(null);
      setReady(false);
      return id;
    });
  const settle = (id: number, value: UserResponse | null) => {
    if (disposed || id !== generation) return;
    batch(() => {
      publishNativeAuth({ authChanged: true, nativeAccess: value !== null });
      setUser(value);
      setReady(true);
    });
  };
  // Switches to a known identity in one update, so mounted views follow it without unmounting.
  const adopt = (value: UserResponse | null) => {
    batch(() => {
      settle(begin(), value);
    });
  };
  const signalChange = () => localStorage.setItem(authEventKey, crypto.randomUUID());
  const sessionID = createMemo(() => user()?.session_id);
  const api = createMemo(() => {
    const id = identity();
    const sid = sessionID();
    return createApi(() => {
      if (id === generation) void refreshUser();
    }, sid);
  });
  const wsApi = createMemo(() => {
    const id = user()?.workspace_id;
    return id ? api().ws(id) : null;
  });
  const orgApi = createMemo(() => {
    const id = user()?.organization_id;
    return id ? api().org(id) : null;
  });
  const login = (value: UserResponse) => {
    if (disposed) return;
    setLogoutFailed(false);
    adopt(value);
    signalChange();
  };
  const logout = async () => {
    if (disposed) return;
    setLogoutFailed(false);
    const sid = user()?.session_id;
    const id = changing();
    try {
      await createApi(undefined, sid).browserLogout();
    } catch (err) {
      console.error("Failed to revoke browser session", err);
      // Discover the current cookie without revoking a possible replacement. A
      // rejected or unreachable probe leaves no account to adopt, so settle signed
      // out locally and keep login and retry usable; the surviving provider owns the
      // visible uncertain-revoke error.
      let recovered: UserResponse | null;
      try {
        recovered = await createApi().getMe();
      } catch (recoveryError) {
        console.error("Failed to recover browser session", recoveryError);
        recovered = null;
      }
      if (id === generation) {
        settle(id, recovered);
        setLogoutFailed(true);
      }
      throw err;
    }
    if (id === generation) {
      settle(id, null);
      signalChange();
    }
  };
  const refreshUser = async () => {
    if (disposed) return;
    const id = generation;
    try {
      // The session probe answers a signed-out cookie without a 401.
      const value = (await createApi().getSession()).user;
      if (id !== generation) return;
      if (value === null) {
        if (user() !== null) adopt(null);
      } else if (user()?.id !== value.id || user()?.session_id !== value.session_id) adopt(value);
      else setUser(value);
    } catch (err) {
      if (id === generation) console.error("Failed to refresh user", err);
    }
  };
  const load = async () => {
    if (disposed) return;
    const id = changing();
    try {
      // The session probe answers signed-out visits without a 401.
      settle(id, (await createApi().getSession()).user);
    } catch (err) {
      console.error("Failed to load user", err);
      settle(id, null);
    }
  };
  onMount(() => {
    localStorage.removeItem("mddb_token");
    const params = new URLSearchParams(window.location.search);
    if ((window.location.pathname === "/" || window.location.pathname === "/login") && params.has("token")) {
      params.delete("token");
      const q = params.toString();
      window.history.replaceState(
        {},
        document.title,
        window.location.pathname + (q ? `?${q}` : "") + window.location.hash,
      );
    }
    const storage = (event: StorageEvent) => {
      if (event.storageArea === localStorage && (event.key === authEventKey || event.key === null)) void refreshUser();
    };
    const focus = () => {
      void refreshUser();
    };
    window.addEventListener("storage", storage);
    window.addEventListener("focus", focus);
    onCleanup(() => {
      generation++;
      window.removeEventListener("storage", storage);
      window.removeEventListener("focus", focus);
    });
    void load();
  });
  const contextValue: AuthContextValue = {
    frontendIdentity,
    user,
    identity,
    ready,
    api,
    wsApi,
    orgApi,
    login,
    logout,
    setUser,
    refreshUser,
  };
  return (
    <AuthContext.Provider value={contextValue}>
      <Show when={logoutFailed()}>
        <Alert>{t("auth.logoutFailed")}</Alert>
      </Show>
      {props.children}
    </AuthContext.Provider>
  );
};
export function useAuth(): AuthContextValue {
  const value = useContext(AuthContext);
  if (!value) throw new Error("useAuth must be used within an AuthProvider");
  return value;
}

/** Capture an operation's account/workspace lifetime before awaiting or scheduling work. */
export function useAuthScope(): () => () => boolean {
  const { identity, user } = useAuth();
  let disposed = false;
  onCleanup(() => {
    disposed = true;
  });
  return () => {
    const epoch = identity();
    const workspace = user()?.workspace_id;
    return () => !disposed && identity() === epoch && user()?.workspace_id === workspace;
  };
}
