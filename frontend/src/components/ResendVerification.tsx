// Sends the signed-in account a new email verification link and reports the outcome.

import { createSignal, Show } from "solid-js";
import { APIError } from "../useApi";
import { useAuth, useAuthScope } from "../contexts";
import { useI18n } from "../i18n";
import { Button } from "./shared";
import styles from "./ResendVerification.module.css";

export default function ResendVerification() {
  const { t, translateError } = useI18n();
  const { user, api } = useAuth();
  const captureScope = useAuthScope();
  const [sending, setSending] = createSignal(false);
  const [sentTo, setSentTo] = createSignal<string | null>(null);
  const [error, setError] = createSignal<string | null>(null);

  const send = async () => {
    const isCurrent = captureScope();
    const email = user()?.email ?? "";
    setSending(true);
    setError(null);
    try {
      await api().sendVerificationEmail();
      if (isCurrent()) setSentTo(email);
    } catch (err) {
      if (isCurrent()) setError(err instanceof APIError ? translateError(err.code) : t("errors.unknown"));
    } finally {
      if (isCurrent()) setSending(false);
    }
  };

  return (
    <div class={styles.resend}>
      <Show
        when={sentTo()}
        fallback={
          <Button variant="primary" class={styles.button} onClick={() => void send()} disabled={sending()}>
            {sending() ? t("auth.pleaseWait") : t("verifyEmail.resend")}
          </Button>
        }
      >
        {(email) => <p role="status">{t("verifyEmail.sent", { email: email() })}</p>}
      </Show>
      <Show when={error()}>
        <p role="alert" class={styles.error}>
          {error()}
        </p>
      </Show>
    </div>
  );
}
