// Shows the outcome of an email verification link, signed in or not, with a new link as recovery.

import { createEffect, Match, Switch } from "solid-js";
import { A, Navigate, useNavigate, useSearchParams } from "@solidjs/router";
import {
  ErrorCodeConflict,
  ErrorCodeExpired,
  ErrorCodeMissingField,
  ErrorCodeNotFound,
  ErrorCodeRateLimited,
} from "@sdk/types.gen";
import { useAuth } from "../contexts";
import { useI18n } from "../i18n";
import Auth from "./Auth";
import ResendVerification from "./ResendVerification";
import styles from "./VerifyEmail.module.css";

/** Route the server's verification link redirects to. */
export const VERIFY_EMAIL_PATH = "/verify-email";
/** Query parameter that marks a verified address, here and on profile settings. */
export const EMAIL_VERIFIED_PARAM = "email_verified";
/** Query parameter that carries the ErrorCode of a failed verification link, as oauth_error does for OAuth. */
export const VERIFY_ERROR_PARAM = "verify_error";

// Where a signed-in browser confirms a verified address.
const PROFILE_SETTINGS_PATH = "/settings/user";

// Codes with their own explanation under verifyEmail.errors; others use its default.
const explained: readonly string[] = [
  ErrorCodeConflict,
  ErrorCodeExpired,
  ErrorCodeMissingField,
  ErrorCodeNotFound,
  ErrorCodeRateLimited,
];

// Codes that a new link fixes. A rate limit or a server failure recurs with a new link too.
const resendable: readonly string[] = [ErrorCodeConflict, ErrorCodeExpired, ErrorCodeMissingField, ErrorCodeNotFound];

export default function VerifyEmail() {
  const { t } = useI18n();
  const { user, ready, login } = useAuth();

  // Show the outcome, and drop it from the URL so a reload does not repeat it. A
  // session goes straight into the app instead; profile settings confirm the
  // verified email there.
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams<{
    [EMAIL_VERIFIED_PARAM]?: string;
    [VERIFY_ERROR_PARAM]?: string;
  }>();
  const param = searchParams[VERIFY_ERROR_PARAM];
  const failure = typeof param === "string" ? param : null;
  const verified = failure === null && searchParams[EMAIL_VERIFIED_PARAM] === "true";
  let settled = failure === null && !verified;
  createEffect(() => {
    if (settled || !ready()) return;
    settled = true;
    if (verified && user()) {
      navigate(`${PROFILE_SETTINGS_PATH}?${EMAIL_VERIFIED_PARAM}=true`, { replace: true });
    } else {
      setSearchParams({ [EMAIL_VERIFIED_PARAM]: undefined, [VERIFY_ERROR_PARAM]: undefined }, { replace: true });
    }
  });

  const continueLink = (secondary: boolean) => (
    <A href={user() ? "/" : "/login"} class={secondary ? styles.secondary : styles.primary}>
      {user() ? t("verifyEmail.continue") : t("auth.login")}
    </A>
  );
  const loading = () => <p role="status">{t("common.loading")}</p>;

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
        </Switch>
      </Match>
      <Match when={failure}>
        {(code) => {
          const canResend = resendable.includes(code());
          // A signed-in account that already shows verified only needs to continue.
          const verifiedEmail = () => (user()?.email_verified ? user()?.email : null);
          return (
            <main class={styles.page}>
              <section class={styles.outcome}>
                <h1>{t("verifyEmail.failedTitle")}</h1>
                <p role="alert">{t(`verifyEmail.errors.${explained.includes(code()) ? code() : "default"}`)}</p>
                <Switch fallback={continueLink(false)}>
                  <Match when={!ready()}>{loading()}</Match>
                  <Match when={verifiedEmail()}>
                    {(email) => (
                      <>
                        <p role="status">{t("verifyEmail.alreadyVerified", { email: email() })}</p>
                        {continueLink(false)}
                      </>
                    )}
                  </Match>
                  <Match when={canResend && user()}>
                    <div class={styles.actions}>
                      <ResendVerification />
                      {continueLink(true)}
                    </div>
                  </Match>
                  <Match when={canResend}>
                    <p>{t("verifyEmail.signInToResend")}</p>
                    <Auth
                      embedded
                      hideDeviceLogin
                      returnPath={`${VERIFY_EMAIL_PATH}?${VERIFY_ERROR_PARAM}=${encodeURIComponent(code())}`}
                      onLogin={login}
                    />
                  </Match>
                </Switch>
              </section>
            </main>
          );
        }}
      </Match>
    </Switch>
  );
}
