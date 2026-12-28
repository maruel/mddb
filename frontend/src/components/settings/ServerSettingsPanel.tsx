// Server settings panel for global admins: dashboard, SMTP configuration, and quotas/rate limits.
import type { ErrorMessage } from "@gomodedev/gomode/web/Errors";
import { createSignal, createEffect, Show, lazy } from "solid-js";
import { useAuth } from "../../contexts";
import SaveIcon from "@material-symbols/svg-400/outlined/save.svg?solid";
import { Alert, IconButton } from "../shared";
import { useI18n } from "../../i18n";
import type { ResourceQuotas, ServerConfigResponse } from "@sdk/types.gen";
import ResourceQuotaForm from "./ResourceQuotaForm";
import SettingsTabs from "./SettingsTabs";
import styles from "./ServerSettingsPanel.module.css";

const AdminDashboard = lazy(() => import("./AdminDashboard"));

type Tab = "dashboard" | "smtp" | "quotas";

export default function ServerSettingsPanel() {
  const { t, errorMessage } = useI18n();
  const { api } = useAuth();

  const [activeTab, setActiveTab] = createSignal<Tab>("dashboard");
  const [config, setConfig] = createSignal<ServerConfigResponse | null>(null);

  // SMTP fields
  const [smtpHost, setSmtpHost] = createSignal("");
  const [smtpPort, setSmtpPort] = createSignal(587);
  const [smtpUsername, setSmtpUsername] = createSignal("");
  const [smtpPassword, setSmtpPassword] = createSignal("");
  const [smtpFrom, setSmtpFrom] = createSignal("");

  // The 6 shared ResourceQuotas fields
  const [resourceQuotas, setResourceQuotas] = createSignal<ResourceQuotas>({
    max_pages: 0,
    max_storage_bytes: 0,
    max_records_per_table: 0,
    max_asset_size_bytes: 0,
    max_tables_per_workspace: 0,
    max_columns_per_table: 0,
  });

  // Server-specific quota fields (not part of ResourceQuotas)
  const [maxRequestBodyBytes, setMaxRequestBodyBytes] = createSignal(0);
  const [maxSessionsPerUser, setMaxSessionsPerUser] = createSignal(0);
  const [maxOrganizations, setMaxOrganizations] = createSignal(0);
  const [maxWorkspaces, setMaxWorkspaces] = createSignal(0);
  const [maxUsers, setMaxUsers] = createSignal(0);
  const [maxTotalStorageBytes, setMaxTotalStorageBytes] = createSignal(0);
  const [maxEgressBandwidthBps, setMaxEgressBandwidthBps] = createSignal(0);

  // Rate limit fields
  const [authRatePerMin, setAuthRatePerMin] = createSignal(0);
  const [writeRatePerMin, setWriteRatePerMin] = createSignal(0);
  const [readAuthRatePerMin, setReadAuthRatePerMin] = createSignal(0);
  const [readUnauthRatePerMin, setReadUnauthRatePerMin] = createSignal(0);

  const [loading, setLoading] = createSignal(false);
  const [error, setError] = createSignal<ErrorMessage | null>(null);
  const [success, setSuccess] = createSignal<string | null>(null);

  const loadConfig = async () => {
    try {
      setLoading(true);
      setError(null);
      const data = await api().getConfig();
      setConfig(data);

      setSmtpHost(data.smtp.host || "");
      setSmtpPort(data.smtp.port || 587);
      setSmtpUsername(data.smtp.username || "");
      setSmtpFrom(data.smtp.from || "");
      setSmtpPassword("");

      setResourceQuotas({
        max_pages: data.quotas.max_pages,
        max_storage_bytes: data.quotas.max_storage_bytes,
        max_records_per_table: data.quotas.max_records_per_table,
        max_asset_size_bytes: data.quotas.max_asset_size_bytes,
        max_tables_per_workspace: data.quotas.max_tables_per_workspace,
        max_columns_per_table: data.quotas.max_columns_per_table,
      });

      setMaxRequestBodyBytes(data.quotas.max_request_body_bytes);
      setMaxSessionsPerUser(data.quotas.max_sessions_per_user);
      setMaxOrganizations(data.quotas.max_organizations);
      setMaxWorkspaces(data.quotas.max_workspaces);
      setMaxUsers(data.quotas.max_users);
      setMaxTotalStorageBytes(data.quotas.max_total_storage_bytes);
      setMaxEgressBandwidthBps(data.quotas.max_egress_bandwidth_bps);

      setAuthRatePerMin(data.rate_limits.auth_rate_per_min);
      setWriteRatePerMin(data.rate_limits.write_rate_per_min);
      setReadAuthRatePerMin(data.rate_limits.read_auth_rate_per_min);
      setReadUnauthRatePerMin(data.rate_limits.read_unauth_rate_per_min);
    } catch (err) {
      setError(errorMessage(err, { action: "loadServerSettings" }));
    } finally {
      setLoading(false);
    }
  };

  createEffect(() => {
    void loadConfig().catch((backgroundError: unknown) => reportError(backgroundError));
  });

  const saveSMTP = async (e: Event) => {
    e.preventDefault();
    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      await api().updateConfig({
        smtp: {
          host: smtpHost(),
          port: smtpPort(),
          username: smtpUsername(),
          password: smtpPassword(),
          from: smtpFrom(),
        },
      });

      setSuccess(t("server.configurationSaved"));
      await loadConfig();
    } catch (err) {
      setError(errorMessage(err, { action: "saveEmailSettings" }));
    } finally {
      setLoading(false);
    }
  };

  const saveQuotas = async (e: Event) => {
    e.preventDefault();
    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      await api().updateConfig({
        quotas: {
          ...resourceQuotas(),
          max_request_body_bytes: maxRequestBodyBytes(),
          max_sessions_per_user: maxSessionsPerUser(),
          max_organizations: maxOrganizations(),
          max_workspaces: maxWorkspaces(),
          max_users: maxUsers(),
          max_total_storage_bytes: maxTotalStorageBytes(),
          max_egress_bandwidth_bps: maxEgressBandwidthBps(),
        },
        rate_limits: {
          auth_rate_per_min: authRatePerMin(),
          write_rate_per_min: writeRatePerMin(),
          read_auth_rate_per_min: readAuthRatePerMin(),
          read_unauth_rate_per_min: readUnauthRatePerMin(),
        },
      });

      setSuccess(t("server.configurationSaved"));
    } catch (err) {
      setError(errorMessage(err, { action: "saveQuotas" }));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div class={styles.panel}>
      <h2>{t("server.serverSettings")}</h2>

      <SettingsTabs
        label={t("server.serverSettings")}
        tabs={[
          { id: "dashboard", label: t("server.dashboard") },
          { id: "smtp", label: t("server.smtpConfiguration") },
          { id: "quotas", label: t("server.quotas") },
        ]}
        active={activeTab()}
        onChange={setActiveTab}
      />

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

      <Show when={activeTab() === "dashboard"}>
        <AdminDashboard />
      </Show>

      <Show when={activeTab() === "smtp"}>
        <section class={styles.section}>
          <div class={styles.statusBadge}>
            <Show when={config()?.smtp.host} fallback={<span class={styles.disabled}>{t("server.smtpDisabled")}</span>}>
              <span class={styles.enabled}>{t("server.smtpEnabled")}</span>
            </Show>
          </div>

          <form onSubmit={saveSMTP} class={styles.settingsForm}>
            <div class={styles.formItem}>
              <label>{t("server.smtpHost")}</label>
              <input
                type="text"
                value={smtpHost()}
                onInput={(e) => setSmtpHost(e.target.value)}
                placeholder="smtp.example.com"
              />
            </div>

            <div class={styles.formItem}>
              <label>{t("server.smtpPort")}</label>
              <input
                type="number"
                value={smtpPort()}
                onInput={(e) => setSmtpPort(parseInt(e.target.value) || 587)}
                min="1"
                max="65535"
              />
            </div>

            <div class={styles.formItem}>
              <label>{t("server.smtpUsername")}</label>
              <input
                type="text"
                value={smtpUsername()}
                onInput={(e) => setSmtpUsername(e.target.value)}
                placeholder="user@example.com"
              />
            </div>

            <div class={styles.formItem}>
              <label>{t("server.smtpPassword")}</label>
              <input
                type="password"
                value={smtpPassword()}
                onInput={(e) => setSmtpPassword(e.target.value)}
                placeholder="••••••••"
              />
              <p class={styles.hint}>{t("server.smtpPasswordHint")}</p>
            </div>

            <div class={styles.formItem}>
              <label>{t("server.smtpFrom")}</label>
              <input
                type="email"
                value={smtpFrom()}
                onInput={(e) => setSmtpFrom(e.target.value)}
                placeholder="noreply@example.com"
              />
            </div>

            <IconButton
              variant="unstyled"
              type="submit"
              class={styles.saveButton}
              disabled={loading()}
              aria-label={t("server.saveConfiguration")}
              title={t("server.saveConfiguration")}
            >
              <SaveIcon aria-hidden="true" />
            </IconButton>
          </form>
        </section>
      </Show>

      <Show when={activeTab() === "quotas"}>
        <section class={styles.section}>
          <form onSubmit={saveQuotas} class={styles.settingsForm}>
            <h3>{t("settings.quotas")}</h3>
            <ResourceQuotaForm value={resourceQuotas} onChange={setResourceQuotas} />

            <h3>{t("server.quotas")}</h3>
            <div class={styles.formGrid}>
              <div class={styles.formItem}>
                <label>{t("server.maxRequestBodyBytes")}</label>
                <input
                  type="number"
                  value={maxRequestBodyBytes()}
                  onInput={(e) => setMaxRequestBodyBytes(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxSessionsPerUser")}</label>
                <input
                  type="number"
                  value={maxSessionsPerUser()}
                  onInput={(e) => setMaxSessionsPerUser(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxOrganizations")}</label>
                <input
                  type="number"
                  value={maxOrganizations()}
                  onInput={(e) => setMaxOrganizations(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxWorkspaces")}</label>
                <input
                  type="number"
                  value={maxWorkspaces()}
                  onInput={(e) => setMaxWorkspaces(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxUsers")}</label>
                <input
                  type="number"
                  value={maxUsers()}
                  onInput={(e) => setMaxUsers(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxTotalStorageBytes")}</label>
                <input
                  type="number"
                  value={maxTotalStorageBytes()}
                  onInput={(e) => setMaxTotalStorageBytes(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.maxEgressBandwidthBps")}</label>
                <input
                  type="number"
                  value={maxEgressBandwidthBps()}
                  onInput={(e) => setMaxEgressBandwidthBps(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>
            </div>

            <h3>{t("server.rateLimits")}</h3>
            <p class={styles.hint}>{t("server.rateLimitsHint")}</p>
            <div class={styles.formGrid}>
              <div class={styles.formItem}>
                <label>{t("server.authRatePerMin")}</label>
                <input
                  type="number"
                  value={authRatePerMin()}
                  onInput={(e) => setAuthRatePerMin(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.writeRatePerMin")}</label>
                <input
                  type="number"
                  value={writeRatePerMin()}
                  onInput={(e) => setWriteRatePerMin(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.readAuthRatePerMin")}</label>
                <input
                  type="number"
                  value={readAuthRatePerMin()}
                  onInput={(e) => setReadAuthRatePerMin(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>

              <div class={styles.formItem}>
                <label>{t("server.readUnauthRatePerMin")}</label>
                <input
                  type="number"
                  value={readUnauthRatePerMin()}
                  onInput={(e) => setReadUnauthRatePerMin(parseInt(e.target.value) || 0)}
                  min="0"
                />
              </div>
            </div>

            <IconButton
              variant="unstyled"
              type="submit"
              class={styles.saveButton}
              disabled={loading()}
              aria-label={t("server.saveConfiguration")}
              title={t("server.saveConfiguration")}
            >
              <SaveIcon aria-hidden="true" />
            </IconButton>
          </form>
        </section>
      </Show>
    </div>
  );
}
