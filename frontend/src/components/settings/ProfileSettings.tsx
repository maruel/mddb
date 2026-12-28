// User profile settings panel for personal preferences, linked accounts, and revocable sessions.

import type { ErrorMessage } from "@gomodedev/gomode/web/Errors";
import { accountTheme } from "../../theme";
import { createSignal, createEffect, createMemo, onMount, Show, For } from "solid-js";
import { useNavigate, useSearchParams, useLocation, A } from "@solidjs/router";
import type { UserSettings, OrgMembershipResponse } from "@sdk/types.gen";
import { OrgRoleAdmin, OrgRoleOwner } from "@sdk/types.gen";
import { useAuth, useAuthScope } from "../../contexts";
import SaveIcon from "@material-symbols/svg-400/outlined/save.svg?solid";
import { Alert, IconButton } from "../shared";
import { useI18n, type Locale } from "../../i18n";
import { settingsUrl, invitationReturnPath } from "../../utils/urls";
import { useNavigationError } from "../../hooks/useNavigationError";
import LinkedAccountsSection from "./LinkedAccountsSection";
import SessionsSection from "./SessionsSection";
import PasswordSection from "./PasswordSection";
import NotificationSettings from "./NotificationSettings";
import ResendVerification from "../ResendVerification";
import { EMAIL_VERIFIED_PARAM } from "../VerifyEmail";
import styles from "./ProfileSettings.module.css";

export default function ProfileSettings() {
  const { t, setLocale, errorMessage, ready } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const invitationReturn = createMemo(() => invitationReturnPath(new URLSearchParams(location.search).get("next")));
  const { user, api, refreshUser } = useAuth();
  const captureScope = useAuthScope();

  const [theme, setTheme] = createSignal("system");
  const [language, setLanguage] = createSignal("en");

  const [loading, setLoading] = createSignal(false);
  // The OAuth link callback returns here with the code of a failed link, shown until the next outcome. It is
  // worded once the dictionary has loaded.
  const linkError = useNavigationError();
  const [linkErrorShown, setLinkErrorShown] = createSignal(linkError !== null);
  const [reported, setReported] = createSignal<ErrorMessage | null>(null);
  const setError = (message: ErrorMessage | null) => {
    setLinkErrorShown(false);
    setReported(message);
  };
  const error = () =>
    reported() ??
    (linkErrorShown() && linkError !== null && ready()
      ? errorMessage(linkError, { action: "link", flow: "oauth" })
      : null);
  const [success, setSuccess] = createSignal<string | null>(null);

  // The OAuth link callback and a signed-in verification link return here with
  // their success. Show it, and drop it from the URL so a reload does not repeat it.
  const [searchParams, setSearchParams] = useSearchParams<{
    oauth_linked?: string;
    [EMAIL_VERIFIED_PARAM]?: string;
  }>();
  onMount(() => {
    const linked = searchParams.oauth_linked;
    const verified = searchParams[EMAIL_VERIFIED_PARAM];
    if (linked === "true") setSuccess(t("settings.accountLinked"));
    if (verified === "true") setSuccess(t("verifyEmail.verifiedTitle"));
    if (linked !== undefined || verified !== undefined) {
      setSearchParams({ oauth_linked: undefined, [EMAIL_VERIFIED_PARAM]: undefined }, { replace: true });
    }
  });

  // Get avatar URL from OAuth identities
  const getAvatarUrl = () => {
    const identities = user()?.oauth_identities;
    if (!identities) return null;
    for (const identity of identities) {
      if (identity.avatar_url) {
        return identity.avatar_url;
      }
    }
    return null;
  };

  // Get initials from user name
  const getInitials = () => {
    const u = user();
    const name = u?.name || u?.email || "";
    const parts = name.split(/[\s@]+/);
    if (parts.length >= 2 && parts[0] && parts[1]) {
      return ((parts[0][0] || "") + (parts[1][0] || "")).toUpperCase();
    }
    return name.slice(0, 2).toUpperCase();
  };

  createEffect(() => {
    const u = user();
    setTheme(accountTheme(u));
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- API or persisted data can omit fields despite the generated types.
    setLanguage(u?.settings?.language || "en");
  });

  const savePersonalSettings = async (e: Event) => {
    const isCurrent = captureScope();
    e.preventDefault();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      const userSettings: UserSettings = {
        theme: theme(),
        language: language(),
      };

      await api().updateUserSettings({ settings: userSettings });
      if (!isCurrent()) return;

      // Update locale immediately so UI refreshes
      const lang = language() as Locale;
      setLocale(lang);
      await refreshUser();
      if (!isCurrent()) return;

      setSuccess(t("success.personalSettingsSaved") || "Personal settings saved successfully");
    } catch (err) {
      setError(errorMessage(err, { action: "saveSettings" }));
    } finally {
      setLoading(false);
    }
  };

  const navigateToOrgSettings = (org: OrgMembershipResponse) => {
    navigate(settingsUrl("org", org.organization_id, org.organization_name));
  };

  return (
    <div class={styles.profile}>
      <Show when={error()}>
        {(message) => (
          <Alert class={styles.alert} details={message().details}>
            {message().text}
          </Alert>
        )}
      </Show>
      <Show when={success()}>
        <div class={styles.success}>{success()}</div>
      </Show>

      <Show when={invitationReturn()}>{(next) => <A href={next()}>{t("invitations.returnToInvitation")}</A>}</Show>

      <Show when={user()}>
        {(u) => (
          <>
            <section class={styles.userInfoSection}>
              <div class={styles.avatarLarge}>
                <Show when={getAvatarUrl()} fallback={<span class={styles.initialsLarge}>{getInitials()}</span>}>
                  {(url) => (
                    <img
                      src={url()}
                      alt={u().name || "User"}
                      class={styles.avatarImageLarge}
                      referrerPolicy="no-referrer"
                    />
                  )}
                </Show>
              </div>
              <div class={styles.userDetails}>
                <h3 class={styles.userName}>{u().name}</h3>
                <p class={styles.userEmail}>{u().email}</p>
                <Show when={u().workspace_role}>
                  <span class={styles.userRole}>{u().workspace_role}</span>
                </Show>
              </div>
              <Show when={!u().email_verified}>
                <div class={styles.verification}>
                  <p class={styles.unverified}>{t("verifyEmail.notVerified")}</p>
                  <ResendVerification />
                </div>
              </Show>
            </section>

            <section class={styles.section}>
              <h3>{t("profile.myOrganizations")}</h3>
              <Show
                when={u().organizations?.length}
                fallback={<p class={styles.emptyState}>{t("profile.noOrganizations")}</p>}
              >
                <div class={styles.orgList}>
                  <For each={u().organizations}>
                    {(org) => {
                      const isAdmin = () => org.role === OrgRoleAdmin || org.role === OrgRoleOwner;
                      const orgDisplayName = org.organization_name || org.organization_id;
                      return (
                        <div class={styles.orgItem}>
                          <div class={styles.orgInfo}>
                            <Show when={isAdmin()} fallback={<span class={styles.orgName}>{orgDisplayName}</span>}>
                              <a
                                href={settingsUrl("org", org.organization_id, org.organization_name)}
                                class={styles.orgNameLink}
                                onClick={(e) => {
                                  e.preventDefault();
                                  navigateToOrgSettings(org);
                                }}
                              >
                                {orgDisplayName}
                              </a>
                            </Show>
                            <span class={styles.orgRole}>{org.role}</span>
                          </div>
                        </div>
                      );
                    }}
                  </For>
                </div>
              </Show>
            </section>

            <section class={styles.section}>
              <h3>{t("settings.personalSettings")}</h3>
              <form onSubmit={savePersonalSettings} class={styles.settingsForm}>
                <div class={styles.formItem}>
                  <label for="profile-theme">{t("settings.theme")}</label>
                  <select id="profile-theme" value={theme()} onChange={(e) => setTheme(e.target.value)}>
                    <option value="light">{t("settings.themeLight")}</option>
                    <option value="dark">{t("settings.themeDark")}</option>
                    <option value="system">{t("settings.themeSystem")}</option>
                  </select>
                </div>
                <div class={styles.formItem}>
                  <label>{t("settings.language")}</label>
                  <select value={language()} onChange={(e) => setLanguage(e.target.value)}>
                    <option value="en">{t("settings.languageEn")}</option>
                    <option value="fr">{t("settings.languageFr")}</option>
                    <option value="de">{t("settings.languageDe")}</option>
                    <option value="es">{t("settings.languageEs")}</option>
                  </select>
                </div>
                <IconButton
                  variant="unstyled"
                  type="submit"
                  class={styles.saveButton}
                  disabled={loading()}
                  aria-label={t("settings.saveChanges")}
                  title={t("settings.saveChanges")}
                >
                  <SaveIcon aria-hidden="true" />
                </IconButton>
              </form>
            </section>

            <LinkedAccountsSection
              returnPath={invitationReturn()}
              oauthIdentities={u().oauth_identities}
              hasPassword={u().has_password ?? false}
              onSuccess={setSuccess}
              onError={setError}
            />

            <PasswordSection hasPassword={u().has_password ?? false} onSuccess={setSuccess} onError={setError} />

            <NotificationSettings />
            <SessionsSection />
          </>
        )}
      </Show>
    </div>
  );
}
