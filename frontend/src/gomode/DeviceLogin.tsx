// Hosts shared device login with Go Mode's catalog for the account's language and in-place cookie-backed browser sessions.

import { createEffect, createResource, createSignal, Show } from "solid-js";
import { Navigate, useLocation } from "@solidjs/router";
import {
  DeviceLoginDisplay,
  DeviceLoginApproval,
  defaultDeviceLoginMessages,
  type DeviceLoginMessages,
} from "@gomodedev/gomode/web/DeviceLogin";
import type { UserResponse } from "@sdk/types.gen";
import Auth from "../components/Auth";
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
  const { login, user, ready, logout, reloadIdentity, refreshIdentity } = useAuth();
  const { t } = useI18n();
  const messages = useMessages();
  const location = useLocation();
  const approver = () => {
    const u = user();
    return u?.session_id ? { key: `${u.id}\u0000${u.session_id}`, label: `${u.name || u.email} (${u.email})` } : null;
  };
  return (
    <Show when={ready()}>
      <Show
        when={user()?.session_id}
        fallback={<Auth onLogin={login} hideDeviceLogin returnPath={location.pathname + location.search} />}
      >
        <main class={styles.shell}>
          <h1>{t("deviceLogin.approvalTitle")}</h1>
          <DeviceLoginApproval
            approver={approver()}
            refreshApprover={refreshIdentity}
            onChangeAccount={() => {
              void logout().catch((err: unknown) => console.error("Failed to change approving account", err));
            }}
            headers={() => ({ "X-MDDB-Session": user()?.session_id ?? "" })}
            onAuthenticationRequired={reloadIdentity}
            messages={messages}
          />
        </main>
      </Show>
    </Show>
  );
}
