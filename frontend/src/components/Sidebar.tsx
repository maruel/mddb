// Sidebar navigation component containing workspace selection and page tree.
import { createSignal, For, Show, createEffect, createMemo } from "solid-js";
import SidebarNode from "./SidebarNode";
import { useI18n } from "../i18n";
import { useAuth, useAuthScope } from "../contexts";
import { useWorkspace } from "../contexts";
import type { NodeResponse, WSMembershipResponse } from "@sdk/types.gen";
import { WSRoleAdmin } from "@sdk/types.gen";
import styles from "./Sidebar.module.css";

import SettingsIcon from "@material-symbols/svg-400/outlined/settings.svg?solid";
import LeftPanelCloseIcon from "@material-symbols/svg-400/outlined/left_panel_close.svg?solid";
import ChevronRightIcon from "@material-symbols/svg-400/outlined/chevron_right.svg?solid";
import AddIcon from "@material-symbols/svg-400/outlined/add.svg?solid";
import DownloadIcon from "@material-symbols/svg-400/outlined/download.svg?solid";
import KeyboardIcon from "@material-symbols/svg-400/outlined/keyboard.svg?solid";

interface OrgWithWorkspaces {
  orgId: string;
  orgName: string;
  workspaces: WSMembershipResponse[];
}

interface SidebarProps {
  isOpen: boolean;
  loading: boolean;
  nodes: NodeResponse[];
  selectedNodeId: string | null;
  ancestorIds: string[];
  onCreatePage: () => void;
  onCreateTable: () => void;
  onCreateChildPage: (parentId: string) => void;
  onCreateChildTable: (parentId: string) => void;
  onSelectNode: (node: NodeResponse) => void;
  onCloseMobileSidebar: () => void;
  onFetchChildren?: (nodeId: string) => Promise<void>;
  onDeleteNode?: (nodeId: string) => void;
  onShowHistory?: (nodeId: string) => void;
  onOpenSettings: () => void;
  onCreateWorkspace: () => void;
  onImportFromNotion: () => void;
  onShowKeyboardShortcuts: () => void;
  onMoveNode?: (nodeId: string, newParentId: string) => Promise<boolean>;
}

export default function Sidebar(props: SidebarProps) {
  const { t, errorMessage } = useI18n();
  const { user, wsApi, refreshUser } = useAuth();
  const captureScope = useAuthScope();
  const { switchWorkspace, setLoadError } = useWorkspace();
  const [showOtherWorkspaces, setShowOtherWorkspaces] = createSignal(false);
  const [isEditingName, setIsEditingName] = createSignal(false);
  const [editNameValue, setEditNameValue] = createSignal("");
  const [isSaving, setIsSaving] = createSignal(false);
  const [focusedNodeId, setFocusedNodeId] = createSignal<string | null>(null);
  const [movingNodeId, setMovingNodeId] = createSignal<string | null>(null);

  let treeRef!: HTMLUListElement;
  const isRendered = (nodeId: string) =>
    Array.from(treeRef.querySelectorAll<HTMLButtonElement>('[role="treeitem"]')).some(
      (item) => item.dataset.nodeId === nodeId,
    );

  // focusedNodeId is the tree's one Tab stop and must name a rendered item. An
  // item that unmounts while holding it, such as a page another client deleted,
  // hands it to the selected item, else to the first item. The check waits a
  // microtask so an item that re-renders under the same ID keeps it.
  const releaseTabStop = (nodeId: string) => {
    // eslint-disable-next-line solid/reactivity -- reads the current values once per unmount; nothing to track.
    queueMicrotask(() => {
      if (focusedNodeId() !== nodeId || isRendered(nodeId)) return;
      const selectedId = props.selectedNodeId;
      setFocusedNodeId(selectedId && isRendered(selectedId) ? selectedId : null);
    });
  };

  createEffect(() => {
    const selectedId = props.selectedNodeId;
    if (selectedId) {
      setFocusedNodeId(selectedId);
    } else if (!focusedNodeId() && props.nodes[0]) {
      setFocusedNodeId(props.nodes[0].id);
    }
  });

  const focusMovedNode = async (nodeId: string, newParentId: string) => {
    for (let frame = 0; frame < 3; frame += 1) {
      await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
      const movedItem = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="treeitem"]')).find(
        (item) => item.dataset.nodeId === nodeId,
      );
      if (!movedItem) continue;

      const movedNodeList = movedItem.closest("li")?.parentElement;
      const atDestination =
        newParentId === "0"
          ? movedNodeList?.getAttribute("role") === "tree"
          : document
              .querySelector<HTMLButtonElement>(`[data-node-id="${newParentId}"]`)
              ?.closest("li")
              ?.contains(movedItem);
      if (!atDestination) continue;

      setFocusedNodeId(nodeId);
      movedItem.focus();
      return;
    }
  };

  const moveNode = async (nodeId: string, newParentId: string) => {
    setMovingNodeId(null);
    if (await props.onMoveNode?.(nodeId, newParentId)) await focusMovedNode(nodeId, newParentId);
  };

  const currentWsId = () => user()?.workspace_id || "";
  const currentWsName = () => {
    const u = user();
    if (!u) return t("app.workspace");
    const current = u.workspaces?.find((ws) => ws.workspace_id === u.workspace_id);
    return current?.workspace_name || t("app.workspace");
  };
  const isAdmin = () => user()?.workspace_role === WSRoleAdmin;

  const startEditingName = () => {
    if (!isAdmin()) return;
    setEditNameValue(currentWsName());
    setIsEditingName(true);
  };

  const cancelEditingName = () => {
    setIsEditingName(false);
    setEditNameValue("");
  };

  const saveWorkspaceName = async () => {
    const isCurrent = captureScope();
    const ws = wsApi();
    const newName = editNameValue().trim();
    if (!ws || !newName || newName === currentWsName()) {
      cancelEditingName();
      return;
    }

    try {
      setIsSaving(true);
      await ws.updateWorkspace({ name: newName });
      if (!isCurrent()) return;
      await refreshUser();
      if (!isCurrent()) return;
      setIsEditingName(false);
    } catch (err) {
      // TODO: a failed rename only logs to the console; the field stays open
      // with no message. Report it through setLoadError, as switching
      // workspaces does below, with a translated errors.* key.
      console.error("Failed to update workspace name:", err);
      // Keep edit mode open on error so user can retry or cancel
    } finally {
      setIsSaving(false);
    }
  };

  const handleNameKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Enter") {
      e.preventDefault();
      void saveWorkspaceName().catch((backgroundError: unknown) => reportError(backgroundError));
    } else if (e.key === "Escape") {
      e.preventDefault();
      cancelEditingName();
    }
  };

  // Group workspaces by organization
  const groupedWorkspaces = createMemo((): OrgWithWorkspaces[] => {
    const u = user();
    if (!u) return [];

    const orgMap = new Map<string, OrgWithWorkspaces>();
    const organizations = u.organizations || [];
    const workspaces = u.workspaces || [];

    for (const org of organizations) {
      orgMap.set(org.organization_id, {
        orgId: org.organization_id,
        orgName: org.organization_name || org.organization_id,
        workspaces: [],
      });
    }

    for (const ws of workspaces) {
      const org = orgMap.get(ws.organization_id);
      if (org) {
        org.workspaces.push(ws);
      }
    }

    return Array.from(orgMap.values()).filter((o) => o.workspaces.length > 0);
  });

  // Other workspaces (excluding current)
  const otherWorkspaces = createMemo(() => {
    const wsId = currentWsId();
    return groupedWorkspaces().flatMap((org) => org.workspaces.filter((ws) => ws.workspace_id !== wsId));
  });

  const hasMultipleOrgs = createMemo(() => groupedWorkspaces().length > 1);

  const handleSwitchWorkspace = (wsId: string) => {
    if (wsId !== currentWsId()) {
      void switchWorkspace(wsId).catch((error: unknown) =>
        setLoadError(errorMessage(error, { action: "switchWorkspace" })),
      );
    }
  };

  // Root drop zone for moving nodes to top level
  const [isRootDropTarget, setIsRootDropTarget] = createSignal(false);

  const handleRootDragOver = (e: DragEvent) => {
    // Only accept when dragging directly over the <ul>, not bubbled from children
    if (e.target !== e.currentTarget) return;
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
    setIsRootDropTarget(true);
  };

  const handleRootDragLeave = (e: DragEvent) => {
    if (e.target !== e.currentTarget) return;
    setIsRootDropTarget(false);
  };

  const handleRootDrop = (e: DragEvent) => {
    if (e.target !== e.currentTarget) return;
    e.preventDefault();
    setIsRootDropTarget(false);
    const nodeId = e.dataTransfer?.getData("text/plain");
    if (nodeId && props.onMoveNode) {
      void props.onMoveNode(nodeId, "0");
    }
  };

  return (
    <aside class={`${styles.sidebar} ${props.isOpen ? styles.open : ""}`}>
      {/* Current workspace header */}
      <div class={styles.workspaceHeader}>
        <Show
          when={isEditingName()}
          fallback={
            <span
              class={`${styles.workspaceName} ${isAdmin() ? styles.editable : ""}`}
              onClick={startEditingName}
              title={isAdmin() ? t("settings.clickToEditName") || "Click to edit name" : undefined}
            >
              {currentWsName()}
            </span>
          }
        >
          <input
            ref={(el) => setTimeout(() => el.focus(), 0)}
            type="text"
            class={styles.workspaceNameInput}
            value={editNameValue()}
            onInput={(e) => setEditNameValue(e.target.value)}
            onKeyDown={handleNameKeyDown}
            onBlur={saveWorkspaceName}
            disabled={isSaving()}
          />
        </Show>
        <button
          class={styles.settingsButton}
          onClick={() => props.onOpenSettings()}
          title={t("app.settings") || "Settings"}
          data-testid="workspace-settings-button"
        >
          <SettingsIcon />
        </button>
        <button
          class={styles.collapseButton}
          onClick={() => props.onCloseMobileSidebar()}
          title={t("app.collapseSidebar") || "Collapse sidebar"}
        >
          <LeftPanelCloseIcon />
        </button>
      </div>

      <Show when={props.loading && props.nodes.length === 0}>
        <p class={styles.loading}>{t("common.loading")}</p>
      </Show>

      {/* Current workspace pages */}
      <ul
        ref={treeRef}
        role="tree"
        aria-label={t("app.workspaceTree")}
        aria-busy={props.loading}
        class={styles.pageList}
        data-testid="workspace-tree"
        classList={{ [`${styles.rootDropTarget}`]: isRootDropTarget() }}
        onDragOver={handleRootDragOver}
        onDragLeave={handleRootDragLeave}
        onDrop={handleRootDrop}
      >
        <For each={props.nodes}>
          {(node, index) => (
            <SidebarNode
              node={node}
              selectedId={props.selectedNodeId}
              ancestorIds={props.ancestorIds}
              focusedNodeId={focusedNodeId()}
              movingNodeId={movingNodeId()}
              onSelect={props.onSelectNode}
              onFocusNode={setFocusedNodeId}
              onTreeItemRemoved={releaseTabStop}
              onStartMove={setMovingNodeId}
              onCreateChildPage={props.onCreateChildPage}
              onCreateChildTable={props.onCreateChildTable}
              onFetchChildren={props.onFetchChildren}
              onDeleteNode={props.onDeleteNode}
              onShowHistory={props.onShowHistory}
              onMoveNode={moveNode}
              depth={0}
              isFirstTreeItem={index() === 0}
            />
          )}
        </For>
      </ul>

      {/* Other workspaces section */}
      <div class={styles.otherWorkspaces}>
        <Show when={otherWorkspaces().length > 0}>
          <button class={styles.otherWorkspacesToggle} onClick={() => setShowOtherWorkspaces(!showOtherWorkspaces())}>
            <span class={`${styles.toggleChevron} ${showOtherWorkspaces() ? styles.expanded : ""}`}>
              <ChevronRightIcon />
            </span>
            {t("app.otherWorkspaces") || "Other workspaces"}
          </button>

          <Show when={showOtherWorkspaces()}>
            <div class={styles.otherWorkspacesList}>
              <For each={groupedWorkspaces()}>
                {(org) => (
                  <>
                    <Show when={hasMultipleOrgs()}>
                      <div class={styles.orgLabel}>{org.orgName}</div>
                    </Show>
                    <For each={org.workspaces.filter((ws) => ws.workspace_id !== currentWsId())}>
                      {(ws) => (
                        <button
                          class={styles.otherWorkspaceItem}
                          onClick={() => handleSwitchWorkspace(ws.workspace_id)}
                        >
                          {ws.workspace_name || ws.workspace_id}
                        </button>
                      )}
                    </For>
                  </>
                )}
              </For>
            </div>
          </Show>
        </Show>

        {/* Actions */}
        <div class={styles.sidebarActions}>
          <button
            class={styles.actionButton}
            onClick={() => props.onShowKeyboardShortcuts()}
            data-testid="keyboard-shortcuts-button"
          >
            <span class={styles.actionIcon} aria-hidden="true">
              <KeyboardIcon />
            </span>
            {t("app.keyboardShortcuts")}
          </button>
          <button
            class={styles.actionButton}
            onClick={() => props.onCreateWorkspace()}
            data-testid="create-workspace-button"
          >
            <span class={styles.actionIcon}>
              <AddIcon />
            </span>
            {t("createWorkspace.title") || "Create workspace"}
          </button>
          <button
            class={styles.actionButton}
            onClick={() => props.onImportFromNotion()}
            data-testid="import-notion-button"
          >
            <span class={styles.actionIcon}>
              <DownloadIcon />
            </span>
            {t("notionImport.title") || "Import from Notion"}
          </button>
        </div>
      </div>
    </aside>
  );
}
