// Shows account sessions, expiry, and individual sign-out actions.

import { createEffect, createResource, createSignal, For, on, Show } from "solid-js";
import { useAuth, useAuthScope } from "../../contexts";
import { Alert, Button } from "../shared";
import styles from "./SessionsSection.module.css";
import { useI18n } from "../../i18n";

export default function SessionsSection() {
  const auth = useAuth();
  const { t, errorMessage } = useI18n();
  const captureScope = useAuthScope();
  const [sessions, { refetch }] = createResource(
    () => auth.user()?.session_id,
    async (sessionID) => ({ sessionID, response: await auth.api().listSessions() }),
  );
  const [error, setError] = createSignal<unknown>(null);
  const [busy, setBusy] = createSignal("");
  createEffect(
    on(
      () => auth.user()?.session_id,
      () => {
        setError(null);
        setBusy("");
      },
    ),
  );
  async function revoke(id: string, current: boolean) {
    if (sessions()?.sessionID !== auth.user()?.session_id) return;
    const isCurrent = captureScope();
    if (current && auth.user()?.session_id !== id) return;
    const api = auth.api();
    setBusy(id);
    setError(null);
    try {
      if (current) {
        await auth.logout();
      } else {
        await api.revokeSession({ session_id: id });
        if (isCurrent()) await refetch();
      }
    } catch (err) {
      if (isCurrent()) setError(err);
    } finally {
      if (isCurrent()) setBusy("");
    }
  }
  return (
    <section class={styles.section}>
      <h3>{t("deviceLogin.sessions")}</h3>
      <Show when={sessions.loading}>
        <p role="status">{t("common.loading")}</p>
      </Show>
      <Show
        when={
          error() !== null
            ? errorMessage(error(), { action: "signOutSession" })
            : sessions.error !== undefined
              ? errorMessage(sessions.error, { action: "loadSessions" })
              : null
        }
      >
        {(message) => <Alert details={message().details}>{message().text}</Alert>}
      </Show>
      <ul class={styles.list}>
        <For each={sessions()?.sessionID === auth.user()?.session_id ? sessions()?.response.sessions : []}>
          {(session) => (
            <li class={styles.row} data-testid={`session-${session.id}`}>
              <div class={styles.info}>
                <span class={styles.device}>
                  <strong class={styles.name} title={session.device_info}>
                    {session.device_info}
                  </strong>
                  <Show when={session.is_current}>
                    <span class={styles.current}>{t("deviceLogin.thisDevice")}</span>
                  </Show>
                </span>
                <span class={styles.expiry}>
                  {t("deviceLogin.expires", { time: session.expires_at.toLocaleString() })}
                </span>
              </div>
              <Button
                size="touch"
                type="button"
                disabled={busy() !== ""}
                onClick={() => void revoke(session.id, session.is_current)}
              >
                {t("deviceLogin.signOutSession")}
              </Button>
            </li>
          )}
        </For>
      </ul>
    </section>
  );
}
