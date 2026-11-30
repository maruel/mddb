// Organization settings panel for managing organization members and preferences.
import { createSignal, createEffect, createMemo, Show } from "solid-js";
import { useNavigate, useLocation } from "@solidjs/router";
import { useAuth, useAuthScope } from "../../contexts";
import SaveIcon from "@material-symbols/svg-400/outlined/save.svg?solid";
import { IconButton } from "../shared";
import { useI18n } from "../../i18n";
import type { UserResponse, OrgInvitationResponse, OrganizationRole, ResourceQuotas } from "@sdk/types.gen";
import { OrgRoleOwner, OrgRoleAdmin, OrgRoleMember, OrgRoleGuest, type OrganizationSettings } from "@sdk/types.gen";
import MembersTable from "./MembersTable";
import InviteForm from "./InviteForm";
import ResourceQuotaForm from "./ResourceQuotaForm";
import styles from "./OrgSettingsPanel.module.css";

interface OrgSettingsPanelProps {
  orgId: string;
  section?: string;
}

type Tab = "members" | "settings" | "quotas";

export default function OrgSettingsPanel(props: OrgSettingsPanelProps) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const { user, api } = useAuth();
  const captureScope = useAuthScope();

  const getInitialTab = (): Tab => {
    if (props.section === "settings") return "settings";
    if (props.section === "quotas") return "quotas";
    return "members";
  };

  const [activeTab, setActiveTab] = createSignal<Tab>(getInitialTab());
  const [members, setMembers] = createSignal<UserResponse[]>([]);
  const [invitations, setInvitations] = createSignal<OrgInvitationResponse[]>([]);

  const [orgName, setOrgName] = createSignal("");
  const [originalOrgName, setOriginalOrgName] = createSignal("");

  // Organization-specific quotas (not part of ResourceQuotas)
  const [maxWorkspacesPerOrg, setMaxWorkspacesPerOrg] = createSignal(0);
  const [maxMembersPerOrg, setMaxMembersPerOrg] = createSignal(0);
  const [maxGuestsPerOrg, setMaxGuestsPerOrg] = createSignal(0);
  const [orgSettings, setOrgSettings] = createSignal<OrganizationSettings | null>(null);
  const [maxMembersPerWorkspace, setMaxMembersPerWorkspace] = createSignal(0);
  const [maxTotalStorageBytes, setMaxTotalStorageBytes] = createSignal(0);

  // Resource quotas: -1 = inherit from server, 0 = disabled, positive = limit
  const [resourceQuotas, setResourceQuotas] = createSignal<ResourceQuotas>({
    max_pages: -1,
    max_storage_bytes: -1,
    max_records_per_table: -1,
    max_asset_size_bytes: -1,
    max_tables_per_workspace: -1,
    max_columns_per_table: -1,
  });

  // Server-imposed upper bounds for resource quotas (shown as ceiling hints)
  const [serverLimits, setServerLimits] = createSignal<ResourceQuotas | null>(null);

  const [loading, setLoading] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);
  const [success, setSuccess] = createSignal<string | null>(null);

  const orgApi = createMemo(() => api().org(props.orgId));

  const userOrgRole = createMemo(() => {
    const membership = user()?.organizations?.find((m) => m.organization_id === props.orgId);
    return membership?.role;
  });

  const isOwner = () => userOrgRole() === OrgRoleOwner;

  const isAdmin = createMemo(() => {
    const role = userOrgRole();
    return role === OrgRoleOwner || role === OrgRoleAdmin;
  });

  const handleTabChange = (tab: Tab) => {
    setActiveTab(tab);
    const newHash = tab === "members" ? "" : `#${tab}`;
    navigate(location.pathname + newHash, { replace: true });
  };

  const loadOrgData = async () => {
    const org = orgApi();
    const orgData = await org.getOrganization();
    setOrgName(orgData.name);
    setOriginalOrgName(orgData.name);
    setMaxWorkspacesPerOrg(orgData.quotas.max_workspaces_per_org);
    setMaxMembersPerOrg(orgData.quotas.max_members_per_org);
    setMaxGuestsPerOrg(orgData.quotas.max_guests_per_org ?? 0);
    setOrgSettings(orgData.settings);
    setMaxMembersPerWorkspace(orgData.quotas.max_members_per_workspace);
    setMaxTotalStorageBytes(orgData.quotas.max_total_storage_bytes);
    setResourceQuotas({
      max_pages: orgData.quotas.max_pages,
      max_storage_bytes: orgData.quotas.max_storage_bytes,
      max_records_per_table: orgData.quotas.max_records_per_table,
      max_asset_size_bytes: orgData.quotas.max_asset_size_bytes,
      max_tables_per_workspace: orgData.quotas.max_tables_per_workspace,
      max_columns_per_table: orgData.quotas.max_columns_per_table,
    });
    setServerLimits(orgData.server_resource_limits);
  };

  const loadData = async () => {
    setInvitations([]);
    const isCurrent = captureScope();
    const scopeID = props.orgId;
    const current = () => isCurrent() && props.orgId === scopeID;
    const org = orgApi();

    try {
      setLoading(true);
      setError(null);

      if (activeTab() === "members" && isAdmin()) {
        const [membersData, invsData] = await Promise.all([org.listUsers(), org.listOrgInvitations()]);
        if (!current()) return;
        setMembers(membersData.users || []);
        // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- API or persisted data can omit fields despite the generated types.
        setInvitations(invsData.invitations?.filter((i): i is OrgInvitationResponse => !!i) || []);
      }

      if (activeTab() === "settings" || activeTab() === "quotas") {
        await loadOrgData();
      }
    } catch (err) {
      if (current()) setError(`${t("errors.failedToLoad")}: ${String(err)}`);
    } finally {
      if (current()) setLoading(false);
    }
  };

  createEffect(() => {
    void loadData().catch((backgroundError: unknown) => reportError(backgroundError));
  });

  createEffect(() => {
    const section = props.section;
    if (section === "settings") setActiveTab("settings");
    else if (section === "quotas") setActiveTab("quotas");
    else if (section === "members" || !section) setActiveTab("members");
  });

  const handleInvite = async (email: string, role: OrganizationRole): Promise<boolean> => {
    const org = orgApi();
    const isCurrent = captureScope();
    const scopeID = props.orgId;
    const current = () => isCurrent() && props.orgId === scopeID;
    try {
      setLoading(true);
      setError(null);
      setSuccess(null);
      const invitation = await org.createOrgInvitation({ email, role });
      if (!current()) return false;
      setInvitations((items) => [...items, invitation]);
      return true;
    } catch (err) {
      if (current()) setError(`${t("errors.failedToInvite")}: ${String(err)}`);
      return false;
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleRevoke = async (id: string) => {
    const org = orgApi();
    const isCurrent = captureScope();
    const scopeID = props.orgId;
    const current = () => isCurrent() && props.orgId === scopeID;
    try {
      setLoading(true);
      setError(null);
      await org.deleteOrgInvitation(id);
      if (!current()) return;
      setInvitations((items) => items.filter((invitation) => invitation.id !== id));
    } catch (err) {
      if (current()) setError(`${t("errors.failedToSave")}: ${String(err)}`);
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleRemoveMember = async (userId: string) => {
    if (!confirm(t("settings.confirmRemoveMember"))) return;
    const org = orgApi();

    try {
      setLoading(true);
      await org.removeOrgMember({ user_id: userId });
      setSuccess(t("success.memberRemoved"));
      void loadData().catch((backgroundError: unknown) => reportError(backgroundError));
    } catch (err) {
      setError(`${t("errors.failedToRemoveMember")}: ${String(err)}`);
    } finally {
      setLoading(false);
    }
  };

  const handleUpdateRole = async (userId: string, role: OrganizationRole) => {
    const org = orgApi();

    try {
      setLoading(true);
      await org.updateOrgMemberRole({ user_id: userId, role });
      setSuccess(t("success.roleUpdated") || "Role updated");
      void loadData().catch((backgroundError: unknown) => reportError(backgroundError));
    } catch (err) {
      setError(`${t("errors.failedToUpdateRole")}: ${String(err)}`);
    } finally {
      setLoading(false);
    }
  };

  const buildQuotasPayload = () => ({
    max_workspaces_per_org: maxWorkspacesPerOrg(),
    max_members_per_org: maxMembersPerOrg(),
    max_guests_per_org: maxGuestsPerOrg(),
    max_members_per_workspace: maxMembersPerWorkspace(),
    max_total_storage_bytes: maxTotalStorageBytes(),
    ...resourceQuotas(),
  });

  const saveOrgSettings = async (e: Event) => {
    e.preventDefault();
    const org = orgApi();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      if (orgName() !== originalOrgName() && orgName().trim()) {
        await org.updateOrganization({ name: orgName().trim() });
        setOriginalOrgName(orgName().trim());
      }

      await org.updateOrgPreferences({ quotas: buildQuotasPayload(), settings: orgSettings() ?? undefined });
      setSuccess(t("success.orgSettingsSaved") || "Organization settings saved");
    } catch (err) {
      setError(`${t("errors.failedToSave")}: ${String(err)}`);
    } finally {
      setLoading(false);
    }
  };

  const saveOrgQuotas = async (e: Event) => {
    e.preventDefault();
    const org = orgApi();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      await org.updateOrgPreferences({ quotas: buildQuotasPayload() });
      setSuccess(t("success.orgSettingsSaved") || "Organization settings saved");
    } catch (err) {
      setError(`${t("errors.failedToSave")}: ${String(err)}`);
    } finally {
      setLoading(false);
    }
  };

  const orgRoleOptions: { value: OrganizationRole; label: string }[] = [
    { value: OrgRoleOwner, label: t("settings.roleOwner") },
    { value: OrgRoleAdmin, label: t("settings.roleAdmin") },
    { value: OrgRoleMember, label: t("settings.roleMember") },
    { value: OrgRoleGuest, label: t("settings.roleGuest") },
  ];

  const inviteRoleOptions: { value: OrganizationRole; label: string }[] = [
    { value: OrgRoleAdmin, label: t("settings.roleAdmin") },
    { value: OrgRoleMember, label: t("settings.roleMember") },
  ];

  return (
    <div class={styles.panel}>
      <div class={styles.tabs}>
        <button class={activeTab() === "members" ? styles.activeTab : ""} onClick={() => handleTabChange("members")}>
          {t("settings.members")}
        </button>
        <button class={activeTab() === "settings" ? styles.activeTab : ""} onClick={() => handleTabChange("settings")}>
          {t("settings.settings")}
        </button>
        <button class={activeTab() === "quotas" ? styles.activeTab : ""} onClick={() => handleTabChange("quotas")}>
          {t("settings.quotas")}
        </button>
      </div>

      <Show when={error()}>
        <div class={styles.error}>{error()}</div>
      </Show>
      <Show when={success()}>
        <div class={styles.success}>{success()}</div>
      </Show>

      <Show when={activeTab() === "members"}>
        <section class={styles.section}>
          <h3>{t("settings.organizationMembers")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlyMembers")}</p>}>
            <MembersTable
              members={members()}
              currentUserId={user()?.id || ""}
              roleOptions={orgRoleOptions}
              canManage={(member) => isOwner() || member.org_role !== OrgRoleOwner}
              canAssign={(role) => isOwner() || role !== OrgRoleOwner}
              roleField="org_role"
              onUpdateRole={handleUpdateRole}
              onRemove={handleRemoveMember}
              loading={loading()}
            />
            <InviteForm
              roleOptions={inviteRoleOptions}
              defaultRole={OrgRoleMember}
              pendingInvitations={invitations()}
              onInvite={handleInvite}
              onRevoke={handleRevoke}
              loading={loading()}
            />
          </Show>
        </section>
      </Show>

      <Show when={activeTab() === "settings"}>
        <section class={styles.section}>
          <h3>{t("settings.organizationPreferences")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlySettings")}</p>}>
            <form onSubmit={saveOrgSettings} class={styles.settingsForm}>
              <div class={styles.formItem}>
                <label>{t("settings.organizationName")}</label>
                <input type="text" value={orgName()} onInput={(e) => setOrgName(e.target.value)} required />
              </div>

              <h4>{t("settings.organizationQuotas")}</h4>
              <div class={styles.formGrid}>
                <div class={styles.formItem}>
                  <label>{t("settings.maxWorkspacesPerOrg")}</label>
                  <input
                    type="number"
                    value={maxWorkspacesPerOrg()}
                    onInput={(e) => setMaxWorkspacesPerOrg(parseInt(e.target.value) || 1)}
                    min="1"
                  />
                </div>
                <div class={styles.formItem}>
                  <label>{t("settings.maxMembersPerOrg")}</label>
                  <input
                    type="number"
                    value={maxMembersPerOrg()}
                    onInput={(e) => setMaxMembersPerOrg(parseInt(e.target.value) || 1)}
                    min="1"
                  />
                </div>
                <div class={styles.formItem}>
                  <label>{t("settings.maxGuestsPerOrg")}</label>
                  <input
                    type="number"
                    value={maxGuestsPerOrg()}
                    onInput={(e) => setMaxGuestsPerOrg(Math.max(0, parseInt(e.target.value) || 0))}
                    min="0"
                  />
                </div>
                <div class={styles.formItem}>
                  <label>{t("settings.maxMembersPerWorkspace")}</label>
                  <input
                    type="number"
                    value={maxMembersPerWorkspace()}
                    onInput={(e) => setMaxMembersPerWorkspace(parseInt(e.target.value) || 1)}
                    min="1"
                  />
                </div>
                <div class={styles.formItem}>
                  <label>{t("settings.maxTotalStorageBytes")}</label>
                  <input
                    type="number"
                    value={maxTotalStorageBytes()}
                    onInput={(e) => setMaxTotalStorageBytes(parseInt(e.target.value) || 1)}
                    min="1"
                  />
                </div>
              </div>

              <Show when={orgSettings()}>
                {(settings) => (
                  <label class={styles.checkboxLabel}>
                    <input
                      type="checkbox"
                      checked={settings().guest_invites_by_org_admins_only ?? false}
                      onChange={(e) =>
                        setOrgSettings({ ...settings(), guest_invites_by_org_admins_only: e.currentTarget.checked })
                      }
                    />
                    {t("settings.guestInvitesByOrgAdminsOnly")}
                  </label>
                )}
              </Show>

              <IconButton
                variant="unstyled"
                type="submit"
                class={styles.saveButton}
                disabled={loading()}
                aria-label={t("common.save")}
                title={t("common.save")}
              >
                <SaveIcon aria-hidden="true" />
              </IconButton>
            </form>
          </Show>
        </section>
      </Show>

      <Show when={activeTab() === "quotas"}>
        <section class={styles.section}>
          <h3>{t("settings.quotas")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlySettings")}</p>}>
            <form onSubmit={saveOrgQuotas} class={styles.settingsForm}>
              <ResourceQuotaForm
                value={resourceQuotas}
                onChange={setResourceQuotas}
                ceiling={serverLimits}
                ceilingLabel={t("settings.serverCeiling")}
                allowInherit={true}
              />
              <IconButton
                variant="unstyled"
                type="submit"
                class={styles.saveButton}
                disabled={loading()}
                aria-label={t("common.save")}
                title={t("common.save")}
              >
                <SaveIcon aria-hidden="true" />
              </IconButton>
            </form>
          </Show>
        </section>
      </Show>
    </div>
  );
}
