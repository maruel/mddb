// Workspace settings panel for managing workspace members, settings, and git sync.

import type { ErrorMessage } from "@gomodedev/gomode/web/Errors";
import { createSignal, createEffect, createMemo, on, Show, For } from "solid-js";
import { useNavigate, useLocation } from "@solidjs/router";
import { useAuth, useAuthScope } from "../../contexts";
import AddIcon from "@material-symbols/svg-400/outlined/add.svg?solid";
import PushIcon from "@material-symbols/svg-400/outlined/upload.svg?solid";
import PullIcon from "@material-symbols/svg-400/outlined/download.svg?solid";
import CloseIcon from "@material-symbols/svg-400/outlined/close.svg?solid";
import SaveIcon from "@material-symbols/svg-400/outlined/save.svg?solid";
import { Alert, IconButton } from "../shared";
import { useI18n } from "../../i18n";
import { CodeError } from "../../i18n/errors";
import {
  WSRoleAdmin,
  WSRoleEditor,
  WSRoleViewer,
  type UserResponse,
  type WSInvitationResponse,
  type WorkspaceRole,
  type GitRemoteResponse,
  type GitHubAppRepoResponse,
  type GitHubAppInstallationResponse,
  type ResourceQuotas,
  type SyncFailure,
  type WorkspaceResponse,
} from "@sdk/types.gen";
import MembersTable from "./MembersTable";
import { SyncFailureAlert } from "./SyncFailureAlert";
import InviteForm from "./InviteForm";
import ResourceQuotaForm from "./ResourceQuotaForm";
import SettingsTabs from "./SettingsTabs";
import styles from "./WorkspaceSettingsPanel.module.css";

interface WorkspaceSettingsPanelProps {
  wsId: string;
  section?: string;
  onNavigateToOrgSettings: (orgId: string, orgName: string) => void;
}

type Tab = "members" | "settings" | "quotas" | "sync";

// -1 inherits each resource's limit from the organization and server.
const INHERIT_QUOTAS: ResourceQuotas = {
  max_pages: -1,
  max_storage_bytes: -1,
  max_records_per_table: -1,
  max_asset_size_bytes: -1,
  max_tables_per_workspace: -1,
  max_columns_per_table: -1,
};

// Returns the cause of a failed sync that the sync status recorded, for errorMessage; its code and details
// explain it.
function syncFailureError(failure: SyncFailure): CodeError {
  return new CodeError(failure.code, failure.details ?? null);
}

export default function WorkspaceSettingsPanel(props: WorkspaceSettingsPanelProps) {
  const { t, errorMessage } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const { user, api } = useAuth();
  const wsApi = createMemo(() => api().ws(props.wsId));
  const captureScope = useAuthScope();
  // Returns whether the account and workspace in view are still those of the call.
  const captureView = () => {
    const isCurrent = captureScope();
    const scopeID = props.wsId;
    return () => isCurrent() && props.wsId === scopeID;
  };

  const getInitialTab = (): Tab => {
    if (props.section === "settings") return "settings";
    if (props.section === "quotas") return "quotas";
    if (props.section === "sync") return "sync";
    return "members";
  };

  const [activeTab, setActiveTab] = createSignal<Tab>(getInitialTab());
  const [members, setMembers] = createSignal<Pick<UserResponse, "id" | "name" | "email" | "workspace_role">[]>([]);
  const [invitations, setInvitations] = createSignal<WSInvitationResponse[]>([]);

  // Git Remote state
  const [gitRemote, setGitRemote] = createSignal<GitRemoteResponse | null>(null);
  const [newRemoteURL, setNewRemoteURL] = createSignal("");
  const [newRemoteToken, setNewRemoteToken] = createSignal("");

  // GitHub App state
  const [gitHubAppAvailable, setGitHubAppAvailable] = createSignal(false);
  const [ghInstallations, setGhInstallations] = createSignal<GitHubAppInstallationResponse[]>([]);
  const [ghAppRepos, setGhAppRepos] = createSignal<GitHubAppRepoResponse[]>([]);
  const [ghSelectedInstallation, setGhSelectedInstallation] = createSignal("");
  const [ghSelectedRepo, setGhSelectedRepo] = createSignal("");
  const [ghBranch, setGhBranch] = createSignal("main");
  const [ghLoadingRepos, setGhLoadingRepos] = createSignal(false);
  const [syncSetupMode, setSyncSetupMode] = createSignal<"github" | "manual">("github");

  // Sync status state
  const [syncStatus, setSyncStatus] = createSignal("");
  const [syncFailure, setSyncFailure] = createSignal<SyncFailure | null>(null);

  // Workspace Settings states
  const [wsName, setWsName] = createSignal("");
  const [originalWsName, setOriginalWsName] = createSignal("");
  const [gitAutoPush, setGitAutoPush] = createSignal(false);

  // Resource quotas: -1 = inherit from parent, 0 = disabled, positive = limit
  const [resourceQuotas, setResourceQuotas] = createSignal<ResourceQuotas>(INHERIT_QUOTAS);

  // Server+org upper bounds for workspace quotas (shown as ceiling hints)
  const [parentLimits, setParentLimits] = createSignal<ResourceQuotas | null>(null);
  // The workspace as last read or saved in this view; the forms save only once it is set.
  const [workspace, setWorkspace] = createSignal<WorkspaceResponse | null>(null);

  const [loading, setLoading] = createSignal(false);
  const [error, setError] = createSignal<ErrorMessage | null>(null);
  const [success, setSuccess] = createSignal<string | null>(null);
  // A push or pull that the user started and that failed; it replaces the recorded sync failure until the next one.
  const [syncActionFailure, setSyncActionFailure] = createSignal<{ action: "push" | "pull"; error: unknown } | null>(
    null,
  );

  const isAdmin = () => {
    const account = user();
    const membership = account?.workspaces?.find((item) => item.workspace_id === props.wsId);
    const organization = account?.organizations?.find((item) => item.organization_id === membership?.organization_id);
    return membership?.role === WSRoleAdmin || organization?.role === "org:owner" || organization?.role === "org:admin";
  };

  const handleTabChange = (tab: Tab) => {
    setActiveTab(tab);
    const newHash = tab === "members" ? "" : `#${tab}`;
    navigate(location.pathname + newHash, { replace: true });
  };

  // Clears every value read for the previous account or workspace, so none shows or saves under the next.
  const resetView = () => {
    setMembers([]);
    setInvitations([]);
    setGitRemote(null);
    setSyncStatus("");
    setSyncFailure(null);
    setSyncActionFailure(null);
    setWsName("");
    setOriginalWsName("");
    setGitAutoPush(false);
    setResourceQuotas(INHERIT_QUOTAS);
    setParentLimits(null);
    setWorkspace(null);
    setSuccess(null);
  };

  const loadData = async () => {
    setInvitations([]);
    const current = captureView();
    const client = api();

    try {
      setLoading(true);
      setError(null);

      const ws = wsApi();
      if (activeTab() === "members" && isAdmin()) {
        const [membersResult, invitationResult] = await Promise.allSettled([
          ws.listWorkspaceMembers(),
          ws.listWSInvitations(),
        ]);
        if (!current()) return;
        if (membersResult.status === "fulfilled") {
          setMembers(
            membersResult.value.members.map((member) => ({
              id: member.id,
              name: member.name,
              email: member.email,
              workspace_role: member.role,
              guest: member.guest,
            })),
          );
        } else {
          setError(errorMessage(membersResult.reason, { action: "loadMembers" }));
        }
        if (invitationResult.status === "fulfilled") {
          setInvitations(invitationResult.value.invitations);
        } else {
          setError(errorMessage(invitationResult.reason, { action: "loadInvitations" }));
        }
      }

      if (activeTab() === "settings" || activeTab() === "quotas") {
        const wsData = await ws.getWorkspace();
        if (!current()) return;
        setWsName(wsData.name);
        setOriginalWsName(wsData.name);
        setGitAutoPush(wsData.settings.git_auto_push);
        setResourceQuotas({
          max_pages: wsData.quotas.max_pages,
          max_storage_bytes: wsData.quotas.max_storage_bytes,
          max_records_per_table: wsData.quotas.max_records_per_table,
          max_asset_size_bytes: wsData.quotas.max_asset_size_bytes,
          max_tables_per_workspace: wsData.quotas.max_tables_per_workspace,
          max_columns_per_table: wsData.quotas.max_columns_per_table,
        });
        setParentLimits(wsData.parent_resource_limits);
        setWorkspace(wsData);
      }

      if (activeTab() === "sync" && isAdmin()) {
        try {
          const availResp = await client.isGitHubAppAvailable();
          if (!current()) return;
          setGitHubAppAvailable(availResp.available);
          if (availResp.available) {
            try {
              const instResp = await client.listGitHubAppInstallations();
              if (!current()) return;
              setGhInstallations(instResp.installations);
            } catch {
              if (!current()) return;
              setGhInstallations([]);
            }
          } else {
            setSyncSetupMode("manual");
          }
        } catch {
          if (!current()) return;
          setGitHubAppAvailable(false);
          setSyncSetupMode("manual");
        }

        try {
          const remoteData = await ws.getGitRemote();
          if (!current()) return;
          setGitRemote(remoteData);
        } catch {
          if (!current()) return;
          setGitRemote(null);
        }

        try {
          const statusData = await ws.getSyncStatus();
          if (!current()) return;
          setSyncStatus(statusData.sync_status || "");
          setSyncFailure(statusData.last_sync_failure ?? null);
        } catch {
          // Ignore
        }
      }
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "loadWorkspaceSettings" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  createEffect(on(wsApi, resetView, { defer: true }));

  createEffect(() => {
    void loadData().catch((backgroundError: unknown) => reportError(backgroundError));
  });

  createEffect(() => {
    const section = props.section;
    if (section === "settings") setActiveTab("settings");
    else if (section === "quotas") setActiveTab("quotas");
    else if (section === "sync") setActiveTab("sync");
    else if (section === "members" || !section) setActiveTab("members");
  });

  const handleInvite = async (email: string, role: WorkspaceRole): Promise<boolean> => {
    const ws = wsApi();
    const current = captureView();
    try {
      setLoading(true);
      setError(null);
      setSuccess(null);
      const invitation = await ws.createWSInvitation({ email, role });
      if (!current()) return false;
      setInvitations((items) => [...items, invitation]);
      return true;
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "invite" }));
      return false;
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleRevoke = async (id: string) => {
    const ws = wsApi();
    const current = captureView();
    try {
      setLoading(true);
      setError(null);
      await ws.deleteWSInvitation(id);
      if (!current()) return;
      setInvitations((items) => items.filter((invitation) => invitation.id !== id));
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "revokeInvitation" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleUpdateRole = async (userId: string, role: WorkspaceRole) => {
    const ws = wsApi();
    const current = captureView();

    try {
      setLoading(true);
      await ws.updateWSMemberRole({ user_id: userId, role });
      if (!current()) return;
      setSuccess(t("success.roleUpdated") || "Role updated");
      void loadData().catch((backgroundError: unknown) => reportError(backgroundError));
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "updateRole" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const saveWorkspaceSettings = async (e: Event) => {
    e.preventDefault();
    // The form holds this view's workspace only once it is read.
    if (!workspace()) return;
    const ws = wsApi();
    const current = captureView();
    const name = wsName().trim();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      if (name !== originalWsName() && name) {
        const saved = await ws.updateWorkspace({ name });
        if (!current()) return;
        setOriginalWsName(saved.name);
        setWorkspace(saved);
      }

      setSuccess(t("success.workspaceSettingsSaved") || "Workspace settings saved successfully");
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "saveWorkspaceSettings" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const saveWorkspaceQuotas = async (e: Event) => {
    e.preventDefault();
    // Before the read, the form holds defaults that would reset this workspace's limits.
    if (!workspace()) return;
    const ws = wsApi();
    const current = captureView();
    const quotas = resourceQuotas();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);

      const saved = await ws.updateWorkspace({ quotas });
      if (!current()) return;
      setWorkspace(saved);
      setSuccess(t("success.workspaceSettingsSaved") || "Workspace settings saved successfully");
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "saveQuotas" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleAddOrUpdateRemote = async (e: Event) => {
    e.preventDefault();
    const ws = wsApi();
    const current = captureView();

    try {
      setLoading(true);
      setError(null);
      const remoteData = await ws.updateGitRemote({
        url: newRemoteURL(),
        token: newRemoteToken(),
        type: "custom",
        auth_type: newRemoteToken() ? "token" : "none",
      });
      if (!current()) return;
      setGitRemote(remoteData);
      setSuccess(t("success.remoteAdded") || "Git remote configured");
      setNewRemoteURL("");
      setNewRemoteToken("");
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "addRemote" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handlePush = async () => {
    const ws = wsApi();
    const current = captureView();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);
      setSyncActionFailure(null);
      await ws.pushGit();
      if (!current()) return;
      setSuccess(t("success.pushSuccessful") || "Push successful");
      await loadData();
    } catch (err) {
      if (current()) setSyncActionFailure({ action: "push", error: err });
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handlePull = async () => {
    const ws = wsApi();
    const current = captureView();

    try {
      setLoading(true);
      setError(null);
      setSuccess(null);
      setSyncActionFailure(null);
      await ws.pullGit();
      if (!current()) return;
      setSuccess(t("success.pullSuccessful") || "Pull successful");
      await loadData();
    } catch (err) {
      if (current()) setSyncActionFailure({ action: "pull", error: err });
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleDeleteRemote = async () => {
    if (!confirm(t("settings.confirmRemoveRemote") || "Are you sure you want to remove this remote?")) return;

    const ws = wsApi();
    const current = captureView();

    try {
      setLoading(true);
      setError(null);
      await ws.deleteGitRemote();
      if (!current()) return;
      setGitRemote(null);
      setSuccess(t("success.remoteRemoved") || "Remote removed");
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "removeRemote" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleLoadGhRepos = async (installationId?: string) => {
    const idStr = installationId ?? ghSelectedInstallation();
    const instId = parseInt(idStr, 10);
    if (!instId) return;

    try {
      setGhLoadingRepos(true);
      setGhAppRepos([]);
      setGhSelectedRepo("");
      setError(null);
      const resp = await api().listGitHubAppRepos({ installation_id: instId });

      setGhAppRepos(resp.repos);
    } catch (err) {
      setError(errorMessage(err, { action: "loadRepositories" }));
    } finally {
      setGhLoadingRepos(false);
    }
  };

  const handleSetupGitHubApp = async (e: Event) => {
    e.preventDefault();
    const ws = wsApi();
    const current = captureView();

    const selected = ghAppRepos().find((r) => r.full_name === ghSelectedRepo());
    if (!selected) return;

    try {
      setLoading(true);
      setError(null);
      const remoteData = await ws.setupGitHubAppRemote({
        installation_id: parseInt(ghSelectedInstallation(), 10),
        repo_owner: selected.owner,
        repo_name: selected.name,
        branch: ghBranch() || "main",
      });
      if (!current()) return;
      setGitRemote(remoteData);
      setSuccess(t("success.gitHubAppConfigured") || "GitHub App remote configured");
      setGhAppRepos([]);
      setGhSelectedInstallation("");
      setGhSelectedRepo("");
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "addRemote" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const handleToggleAutoPush = async () => {
    const ws = wsApi();
    const current = captureView();

    const newVal = !gitAutoPush();
    try {
      setLoading(true);
      setError(null);
      const wsData = await ws.getWorkspace();
      if (!current()) return;
      const saved = await ws.updateWorkspace({
        settings: { ...wsData.settings, git_auto_push: newVal },
      });
      if (!current()) return;
      setGitAutoPush(saved.settings.git_auto_push);
    } catch (err) {
      if (current()) setError(errorMessage(err, { action: "saveSyncSettings" }));
    } finally {
      if (current()) setLoading(false);
    }
  };

  const syncStatusLabel = () => {
    const s = syncStatus();
    switch (s) {
      case "syncing":
        return t("settings.syncStatusSyncing");
      case "error":
        return t("settings.syncStatusError");
      case "conflict":
        return t("settings.syncStatusConflict");
      default:
        return t("settings.syncStatusIdle");
    }
  };

  const wsRoleOptions: { value: WorkspaceRole; label: string }[] = [
    { value: WSRoleAdmin, label: t("settings.roleAdmin") },
    { value: WSRoleEditor, label: t("settings.roleEditor") },
    { value: WSRoleViewer, label: t("settings.roleViewer") },
  ];

  return (
    <div class={styles.panel}>
      <SettingsTabs
        label={t("settings.workspaceSettings")}
        tabs={[
          { id: "members", label: t("settings.members") },
          { id: "settings", label: t("settings.workspace") },
          { id: "quotas", label: t("settings.quotas") },
          ...(isAdmin() ? [{ id: "sync" as const, label: t("settings.gitSync") }] : []),
        ]}
        active={activeTab()}
        onChange={handleTabChange}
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

      <Show when={activeTab() === "members"}>
        <section class={styles.section}>
          <h3>{t("settings.members")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlyMembers")}</p>}>
            <MembersTable
              members={members()}
              currentUserId={user()?.id || ""}
              roleOptions={wsRoleOptions}
              canManage={() => true}
              canAssign={(role, member) => !(member.guest && role === WSRoleAdmin)}
              roleField="workspace_role"
              onUpdateRole={handleUpdateRole}
              loading={loading()}
            />
            <InviteForm
              roleOptions={wsRoleOptions}
              defaultRole={WSRoleViewer}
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
          <h3>{t("settings.workspaceSettings")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlyWorkspace")}</p>}>
            <form onSubmit={saveWorkspaceSettings} class={styles.settingsForm}>
              <div class={styles.formItem}>
                <label>{t("settings.workspaceName")}</label>
                <input type="text" value={wsName()} onInput={(e) => setWsName(e.target.value)} required />
              </div>

              <IconButton
                variant="unstyled"
                type="submit"
                class={styles.saveButton}
                disabled={loading() || !workspace()}
                aria-label={t("settings.saveWorkspaceSettings")}
                title={t("settings.saveWorkspaceSettings")}
              >
                <SaveIcon aria-hidden="true" />
              </IconButton>
            </form>

            <div class={styles.orgLink}>
              <p>{t("settings.orgSettingsHint")}</p>
              <button
                onClick={() => {
                  const u = user();
                  const orgId = u?.organization_id;
                  const orgMembership = u?.organizations?.find((m) => m.organization_id === orgId);
                  const orgName = orgMembership?.organization_name || "";
                  if (orgId) {
                    props.onNavigateToOrgSettings(orgId, orgName);
                  }
                }}
                class={styles.linkButton}
              >
                {t("settings.openOrgSettings")} →
              </button>
            </div>
          </Show>
        </section>
      </Show>

      <Show when={activeTab() === "quotas"}>
        <section class={styles.section}>
          <h3>{t("settings.quotas")}</h3>
          <Show when={isAdmin()} fallback={<p>{t("settings.adminOnlyWorkspace")}</p>}>
            <Show when={workspace()}>
              <form onSubmit={saveWorkspaceQuotas} class={styles.settingsForm}>
                <ResourceQuotaForm
                  value={resourceQuotas}
                  onChange={setResourceQuotas}
                  ceiling={parentLimits}
                  ceilingLabel={t("settings.parentCeiling")}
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
          </Show>
        </section>
      </Show>

      <Show when={activeTab() === "sync"}>
        <section class={styles.section}>
          <h3>{t("settings.gitSynchronization")}</h3>
          <p class={styles.hint}>{t("settings.gitSyncHint")}</p>

          <Show
            when={syncActionFailure()}
            fallback={
              <Show when={(syncStatus() === "error" || syncStatus() === "conflict") && syncFailure()}>
                {(failure) => (
                  <SyncFailureAlert
                    class={styles.alert}
                    action={failure().operation === "push" ? "push" : "pull"}
                    error={syncFailureError(failure())}
                    output={failure().output}
                    wsId={props.wsId}
                    wsName={workspace()?.name}
                  />
                )}
              </Show>
            }
          >
            {(failure) => (
              <SyncFailureAlert
                class={styles.alert}
                action={failure().action}
                error={failure().error}
                wsId={props.wsId}
                wsName={workspace()?.name}
              />
            )}
          </Show>

          <Show when={gitRemote()}>
            {(remote) => (
              <>
                <div class={styles.remoteContainer}>
                  <table class={styles.remoteTable} role="table">
                    <thead role="rowgroup">
                      <tr role="row">
                        <th scope="col" role="columnheader">
                          {t("settings.urlColumn")}
                        </th>
                        <Show when={remote().branch}>
                          <th scope="col" role="columnheader">
                            {t("settings.branchColumn")}
                          </th>
                        </Show>
                        <th scope="col" role="columnheader">
                          {t("settings.statusColumn")}
                        </th>
                        <th scope="col" role="columnheader">
                          {t("settings.lastSyncColumn")}
                        </th>
                        <th scope="col" role="columnheader">
                          {t("common.actions")}
                        </th>
                      </tr>
                    </thead>
                    <tbody role="rowgroup">
                      <tr role="row">
                        <td class={styles.remoteURL} role="cell">
                          <span class={styles.label} aria-hidden="true">
                            {t("settings.urlColumn")}
                          </span>
                          {remote().url}
                        </td>
                        <Show when={remote().branch}>
                          <td role="cell">
                            <span class={styles.label} aria-hidden="true">
                              {t("settings.branchColumn")}
                            </span>
                            {remote().branch}
                          </td>
                        </Show>
                        <td role="cell">
                          <span class={styles.label} aria-hidden="true">
                            {t("settings.statusColumn")}
                          </span>
                          <span class={styles.syncBadge} data-status={syncStatus() || "idle"}>
                            {syncStatusLabel()}
                          </span>
                        </td>
                        <td role="cell">
                          <span class={styles.label} aria-hidden="true">
                            {t("settings.lastSyncColumn")}
                          </span>
                          {remote().last_sync?.toLocaleString() ?? t("settings.never")}
                        </td>
                        <td class={styles.remoteActions} role="cell">
                          <div class={styles.actionButtons}>
                            <IconButton
                              variant="unstyled"
                              onClick={handlePush}
                              disabled={loading()}
                              class={styles.smallButton}
                              aria-label={t("settings.pushToRemote")}
                              title={t("settings.pushToRemote")}
                            >
                              <PushIcon aria-hidden="true" />
                            </IconButton>
                            <IconButton
                              variant="unstyled"
                              onClick={handlePull}
                              disabled={loading()}
                              class={styles.smallButton}
                              aria-label={t("settings.pullFromRemote")}
                              title={t("settings.pullFromRemote")}
                            >
                              <PullIcon aria-hidden="true" />
                            </IconButton>
                            <IconButton
                              variant="unstyled"
                              onClick={handleDeleteRemote}
                              disabled={loading()}
                              class={styles.deleteButtonSmall}
                              aria-label={t("common.remove")}
                              title={t("common.remove")}
                            >
                              <CloseIcon aria-hidden="true" />
                            </IconButton>
                          </div>
                        </td>
                      </tr>
                    </tbody>
                  </table>
                </div>

                {/* Auto-push toggle */}
                <div class={styles.autoPushRow}>
                  <label class={styles.checkboxLabel}>
                    <input type="checkbox" checked={gitAutoPush()} onChange={handleToggleAutoPush} />
                    {t("settings.autoPush")}
                  </label>
                  <p class={styles.hint}>{t("settings.autoPushHint")}</p>
                </div>
              </>
            )}
          </Show>

          <Show when={!gitRemote()}>
            <div class={styles.setupTabs}>
              <button
                class={
                  !gitHubAppAvailable()
                    ? styles.disabledSetupTab
                    : syncSetupMode() === "github"
                      ? styles.activeSetupTab
                      : styles.setupTab
                }
                onClick={() => gitHubAppAvailable() && setSyncSetupMode("github")}
                disabled={!gitHubAppAvailable()}
              >
                {t("settings.gitHubAppSetup")}
              </button>
              <button
                class={syncSetupMode() === "manual" ? styles.activeSetupTab : styles.setupTab}
                onClick={() => setSyncSetupMode("manual")}
              >
                {t("settings.manualSetup")}
              </button>
            </div>

            <Show when={syncSetupMode() === "github" && !gitHubAppAvailable()}>
              <div class={styles.notConfiguredMessage}>{t("settings.gitHubAppNotConfigured")}</div>
            </Show>

            <Show when={syncSetupMode() === "github" && gitHubAppAvailable()}>
              <div class={styles.addRemoteSection}>
                <h4>{t("settings.gitHubAppSetup")}</h4>
                <form onSubmit={handleSetupGitHubApp} class={styles.settingsForm}>
                  <div class={styles.formItem}>
                    <label>{t("settings.selectInstallation")}</label>
                    <select
                      value={ghSelectedInstallation()}
                      onChange={(e) => {
                        setGhSelectedInstallation(e.target.value);
                        if (e.target.value)
                          void handleLoadGhRepos(e.target.value).catch((backgroundError: unknown) =>
                            reportError(backgroundError),
                          );
                      }}
                      required
                    >
                      <option value="">--</option>
                      <For each={ghInstallations()}>
                        {(inst) => (
                          <option value={String(inst.id)}>
                            {inst.account} ({inst.id})
                          </option>
                        )}
                      </For>
                    </select>
                  </div>

                  <Show when={ghLoadingRepos()}>
                    <p class={styles.hint}>{t("common.loading")}</p>
                  </Show>

                  <Show when={ghAppRepos().length > 0}>
                    <div class={styles.formItem}>
                      <label>{t("settings.selectRepository")}</label>
                      <select value={ghSelectedRepo()} onChange={(e) => setGhSelectedRepo(e.target.value)} required>
                        <option value="">--</option>
                        <For each={ghAppRepos()}>
                          {(repo) => (
                            <option value={repo.full_name}>
                              {repo.full_name}
                              {repo.private ? " (private)" : ""}
                            </option>
                          )}
                        </For>
                      </select>
                    </div>

                    <div class={styles.formItem}>
                      <label>{t("settings.branchColumn")}</label>
                      <input
                        type="text"
                        value={ghBranch()}
                        onInput={(e) => setGhBranch(e.target.value)}
                        placeholder="main"
                      />
                    </div>

                    <button type="submit" class={styles.saveButton} disabled={loading() || !ghSelectedRepo()}>
                      {t("settings.connectGitHub")}
                    </button>
                  </Show>
                </form>
              </div>
            </Show>

            <Show when={syncSetupMode() === "manual"}>
              <div class={styles.addRemoteSection}>
                <h4>{t("settings.addNewRemote")}</h4>
                <form onSubmit={handleAddOrUpdateRemote} class={styles.settingsForm}>
                  <div class={styles.formItem}>
                    <label>{t("settings.repositoryUrl")}</label>
                    <input
                      type="url"
                      value={newRemoteURL()}
                      onInput={(e) => setNewRemoteURL(e.target.value)}
                      placeholder={t("settings.repositoryUrlPlaceholder") || "https://github.com/user/repo.git"}
                      required
                    />
                  </div>
                  <div class={styles.formItem}>
                    <label>{t("settings.personalAccessToken")}</label>
                    <input
                      type="password"
                      value={newRemoteToken()}
                      onInput={(e) => setNewRemoteToken(e.target.value)}
                      placeholder={t("settings.tokenPlaceholder") || "ghp_..."}
                    />
                    <p class={styles.hint}>{t("settings.tokenHint")}</p>
                  </div>
                  <IconButton
                    variant="unstyled"
                    type="submit"
                    class={styles.saveButton}
                    disabled={loading()}
                    aria-label={t("settings.addRemote")}
                    title={t("settings.addRemote")}
                  >
                    <AddIcon aria-hidden="true" />
                  </IconButton>
                </form>
              </div>
            </Show>
          </Show>
        </section>
      </Show>
    </div>
  );
}
