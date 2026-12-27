// Hosts shared device login with Go Mode's catalog for the account's language and in-place cookie-backed browser sessions.

import { createEffect, createResource, createSignal, Show } from "solid-js";
import { Navigate, useLocation, useSearchParams } from "@solidjs/router";
import {
  DeviceLoginDisplay,
  DeviceLoginApproval,
  defaultDeviceLoginMessages,
  type DeviceLoginMessages,
} from "@gomodedev/gomode/web/DeviceLogin";
import type { UserResponse } from "@sdk/types.gen";
import Auth from "../components/Auth";
import { useNavigationError } from "../hooks/useNavigationError";
import { useAuth } from "../contexts";
import { useI18n } from "../i18n";
import type { Locale } from "../i18n/types";
import styles from "./DeviceLogin.module.css";

// Loads Go Mode's catalog with the page, so other pages do not carry it.
const catalogs: Record<Locale, () => Promise<DeviceLoginMessages>> = {
  en: () => Promise.resolve(defaultDeviceLoginMessages),
  fr: () => import("@gomodedev/gomode/web/DeviceLoginMessages/fr").then((m) => m.deviceLoginMessages),
  de: () => import("@gomodedev/gomode/web/DeviceLoginMessages/de").then((m) => m.deviceLoginMessages),
  es: () => import("@gomodedev/gomode/web/DeviceLoginMessages/es").then((m) => m.deviceLoginMessages),
};

function useMessages(): () => DeviceLoginMessages {
  const { locale } = useI18n();
  const [catalog] = createResource(locale, (l) => catalogs[l]());
  return () => catalog.latest ?? defaultDeviceLoginMessages;
}

export function DeviceLoginRoute() {
  const { login, user, ready, refreshUser } = useAuth();
  const { t } = useI18n();
  const messages = useMessages();
  const [initialized, setInitialized] = createSignal(false);
  createEffect(() => {
    if (ready()) setInitialized(true);
  });
  return (
    <Show when={initialized()}>
      <Show when={!user()} fallback={<Navigate href="/" />}>
        <main class={styles.shell}>
          <h1>{t("deviceLogin.start")}</h1>
          <DeviceLoginDisplay
            messages={messages}
            options={{
              onCheckSession: () => {
                void refreshUser();
              },
              onSession: (response) => {
                if (
                  typeof response !== "object" ||
                  response === null ||
                  !("id" in response) ||
                  typeof response.id !== "string"
                )
                  throw new Error("invalid_session");
                login(response as UserResponse);
              },
            }}
          />
        </main>
      </Show>
    </Show>
  );
}

export function DeviceApprovalRoute() {
  const { login, user, ready, logout, refreshUser } = useAuth();
  const { t } = useI18n();
  const messages = useMessages();
  const location = useLocation();
  const [, setSearch] = useSearchParams();
  const navigationError = useNavigationError();
  // The session the page renders; every approval request names it so the server refuses another one. The
  // approval stays mounted while it changes, so a refusal stays visible and a QR code is not filled in again.
  const approving = () => {
    const u = user();
    return u?.session_id ? { account: u.name || u.email, session: u.session_id } : null;
  };
  return (
    <Show when={ready()}>
      <Show
        when={approving()}
        fallback={
          <Auth
            navigationError={navigationError}
            onLogin={login}
            hideDeviceLogin
            returnPath={location.pathname + location.search}
          />
        }
      >
        {(a) => (
          <main class={styles.shell}>
            <h1>{t("deviceLogin.approvalTitle")}</h1>
            <DeviceLoginApproval
              account={a().account}
              onChangeAccount={(code) => {
                // The address is the one owner of sign-in's return path: it carries the entered code through
                // sign-in, and the approval mounts with it again for the next account.
                setSearch({ user_code: code }, { replace: true });
                void logout().catch((err: unknown) => console.error("Failed to change approving account", err));
              }}
              headers={() => ({ "X-MDDB-Session": a().session })}
              onAuthenticationRequired={() => {
                void refreshUser();
              }}
              messages={messages}
            />
          </main>
        )}
      </Show>
    </Show>
  );
}
