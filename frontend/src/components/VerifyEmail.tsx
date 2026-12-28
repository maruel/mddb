// Shows the outcome of an email verification link, signed in or not, with a new link as recovery.

import { createEffect, Match, Show, Switch } from "solid-js";
import { A, Navigate, useNavigate, useSearchParams } from "@solidjs/router";
import { ErrorCodeConflict, ErrorCodeExpired, ErrorCodeMissingField, ErrorCodeNotFound } from "@sdk/types.gen";
import { useAuth } from "../contexts";
import { useI18n } from "../i18n";
import { useNavigationError } from "../hooks/useNavigationError";
import Auth from "./Auth";
import { Alert } from "./shared";
import ResendVerification from "./ResendVerification";
import styles from "./VerifyEmail.module.css";

/** Route the server's verification link redirects to. */
export const VERIFY_EMAIL_PATH = "/verify-email";
/**
 * Query parameter that marks a verified address. Here it holds the ID of the account the link verified, which may
 * not be the signed-in one; on profile settings it is "true" for the signed-in account.
 */
export const EMAIL_VERIFIED_PARAM = "email_verified";
/**
 * Query parameter that marks a return from the embedded sign-in. The page then offers a new link, and the
 * navigation error parameter, if any, holds the sign-in's code, never the link's.
 */
const RESEND_PARAM = "resend";
// Where the embedded sign-in returns, with or without an OAuth error code.
const RESEND_PATH = `${VERIFY_EMAIL_PATH}?${RESEND_PARAM}=1`;

// Where a signed-in browser confirms a verified address.
const PROFILE_SETTINGS_PATH = "/settings/user";

// Codes that a new link fixes. A rate limit or a server failure recurs with a new link too.
const resendable: readonly string[] = [ErrorCodeConflict, ErrorCodeExpired, ErrorCodeMissingField, ErrorCodeNotFound];

export default function VerifyEmail() {
  const { t, errorMessage, ready: dictionaryReady } = useI18n();
  const { user, ready, login } = useAuth();

  // Show the outcome, and drop it from the URL so a reload does not repeat it.
  // The verified account's session goes straight into the app instead; profile
  // settings confirm the verified email there. Another account's session stays
  // here, since its own email is unchanged.
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams<{
    [EMAIL_VERIFIED_PARAM]?: string;
    [RESEND_PARAM]?: string;
  }>();
  const navigationError = useNavigationError();
  const resending = searchParams[RESEND_PARAM] === "1";
  // The link's code, absent on a return from the embedded sign-in.
  const failure = resending ? null : navigationError;
  // The ID of the account whose address the link verified.
  const verifiedID = resending || failure !== null ? "" : (searchParams[EMAIL_VERIFIED_PARAM] ?? "");
  const verified = verifiedID !== "";
  const otherAccount = () => {
    const u = user();
    return u !== null && u.id !== verifiedID ? u : null;
  };
  let settled = !verified;
  createEffect(() => {
    if (settled || !ready()) return;
    settled = true;
    if (user()?.id === verifiedID) navigate(`${PROFILE_SETTINGS_PATH}?${EMAIL_VERIFIED_PARAM}=true`, { replace: true });
    else setSearchParams({ [EMAIL_VERIFIED_PARAM]: undefined }, { replace: true });
  });

  const continueLink = (secondary: boolean) => (
    <A href={user() ? "/" : "/login"} class={secondary ? styles.secondary : styles.primary}>
      {user() ? t("verifyEmail.continue") : t("auth.login")}
    </A>
  );
  const loading = () => <p role="status">{t("common.loading")}</p>;
  // A signed-in account that already shows verified only needs to continue.
  const verifiedEmail = () => (user()?.email_verified ? user()?.email : null);
  // Offers a new link, after a sign-in when needed. signInError is the code of a failed sign-in.
  const recovery = (signInError: string | null) => (
    <Switch>
      <Match when={!ready()}>{loading()}</Match>
      <Match when={verifiedEmail()}>
        {(email) => (
          <>
            <p role="status">{t("verifyEmail.alreadyVerified", { email: email() })}</p>
            {continueLink(false)}
          </>
        )}
      </Match>
      <Match when={user()}>
        <div class={styles.actions}>
          <ResendVerification />
          {continueLink(true)}
        </div>
      </Match>
      <Match when={!user()}>
        <p>{t("verifyEmail.signInToResend")}</p>
        <Auth embedded hideDeviceLogin returnPath={RESEND_PATH} navigationError={signInError} onLogin={login} />
      </Match>
    </Switch>
  );

  return (
    <Switch fallback={<Navigate href="/" />}>
      <Match when={verified}>
        <Switch fallback={loading()}>
          <Match when={ready() && !user()}>
            <main class={styles.page}>
              <section class={styles.outcome}>
                <h1>{t("verifyEmail.verifiedTitle")}</h1>
                {continueLink(false)}
              </section>
            </main>
          </Match>
          <Match when={ready() && otherAccount()}>
            {(account) => (
              <main class={styles.page}>
                <section class={styles.outcome}>
                  <h1>{t("verifyEmail.verifiedTitle")}</h1>
                  <p role="status">{t("verifyEmail.otherAccount", { email: account().email })}</p>
                  {continueLink(false)}
                </section>
              </main>
            )}
          </Match>
        </Switch>
      </Match>
      <Match when={resending}>
        <main class={styles.page}>
          <section class={styles.outcome}>
            <h1>{t("verifyEmail.failedTitle")}</h1>
            {recovery(navigationError)}
          </section>
        </main>
      </Match>
      <Match when={failure}>
        {(code) => (
          <main class={styles.page}>
            <section class={styles.outcome}>
              <h1>{t("verifyEmail.failedTitle")}</h1>
              <Show when={dictionaryReady() && errorMessage(code(), { action: "verifyEmail", flow: "verifyEmail" })}>
                {(message) => <Alert details={message().details}>{message().text}</Alert>}
              </Show>
              {resendable.includes(code()) ? recovery(null) : continueLink(false)}
            </section>
          </main>
        )}
      </Match>
    </Switch>
  );
}
