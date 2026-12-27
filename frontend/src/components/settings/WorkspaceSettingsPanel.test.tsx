// Tests that invitations and quotas belong to the selected workspace, workspace-admin-only management, and sync failures.

import { afterEach, describe, it } from "node:test";
import { createSignal } from "solid-js";
import { Router, Route } from "@solidjs/router";
import { cleanup, fireEvent, render, screen, waitFor } from "@solidjs/testing-library";
import { expect, vi } from "@tests/expect";
import { wireResponse } from "@tests/wire";
import type { ResourceQuotas, UserResponse, WorkspaceResponse, WorkspaceRole } from "@sdk/types.gen";
import { AuthContext, type AuthContextValue } from "../../contexts/AuthContext";
import { createApi } from "../../useApi";
import { I18nProvider } from "../../i18n";
import WorkspaceSettingsPanel from "./WorkspaceSettingsPanel";

const fetchOriginal = globalThis.fetch;
afterEach(() => {
  cleanup();
  globalThis.fetch = fetchOriginal;
  vi.restoreAllMocks();
});

function mount(roleB: WorkspaceRole, section?: string) {
  const user: UserResponse = {
    id: "user",
    email: "user@example.test",
    name: "Member",
    created: new Date(1000),
    modified: new Date(1000),
    settings: { theme: "light", language: "en" },
    session_id: "session",
    organization_id: "org",
    org_role: "org:member",
    workspace_id: "workspace-a",
    workspace_role: "ws:admin",
    organizations: [
      { id: "org-membership", user_id: "user", organization_id: "org", role: "org:member", created: new Date(1000) },
    ],
    workspaces: ["workspace-a", "workspace-b"].map((id) => ({
      id: `${id}-membership`,
      user_id: "user",
      workspace_id: id,
      organization_id: "org",
      role: id === "workspace-b" ? roleB : "ws:admin",
      settings: { notifications: true },
      created: new Date(1000),
    })),
  };
  const [selected, setSelected] = createSignal("workspace-b");
  const api = createApi(undefined, "session");
  const auth: AuthContextValue = {
    user: () => user,
    identity: () => 1,
    ready: () => true,
    frontendIdentity: () => null,
    api: () => api,
    wsApi: () => api.ws("workspace-a"),
    orgApi: () => api.org("org"),
    login: () => undefined,
    setUser: () => undefined,
    logout: async () => undefined,
    refreshUser: async () => undefined,
  };
  window.history.replaceState({}, "", "/settings/workspace/workspace-b");
  render(() => (
    <Router>
      <Route
        path="*"
        component={() => (
          <I18nProvider>
            <AuthContext.Provider value={auth}>
              <output data-testid="selected-workspace">{selected()}</output>
              <WorkspaceSettingsPanel wsId={selected()} section={section} onNavigateToOrgSettings={() => undefined} />
            </AuthContext.Provider>
          </I18nProvider>
        )}
      />
    </Router>
  ));
  return setSelected;
}

function invitation(workspace: string) {
  return {
    id: `invitation-${workspace}`,
    email: "",
    workspace_id: workspace,
    role: "ws:viewer",
    invited_by: "user",
    created: new Date(1000),
    expires_at: new Date(1900000000 * 1000),
    invite_url: `https://example.test/accept-invitation/ws?token=${workspace}`,
  };
}

// Returns quotas whose every value is n, so each workspace's numbers are distinct.
function quotas(n: number): ResourceQuotas {
  return {
    max_pages: n,
    max_storage_bytes: n,
    max_records_per_table: n,
    max_asset_size_bytes: n,
    max_tables_per_workspace: n,
    max_columns_per_table: n,
  };
}

// Returns a workspace response whose own quotas are own and whose parent ceilings are parent.
function workspaceResponse(id: string, own: number, parent: number): WorkspaceResponse {
  return {
    id,
    organization_id: "org",
    name: `Name of ${id}`,
    quotas: quotas(own),
    settings: { public_access: false, git_auto_push: false },
    member_count: 1,
    created: new Date(1000),
    parent_resource_limits: quotas(parent),
  };
}

describe("WorkspaceSettingsPanel", () => {
  it("can create the first invitation when none is pending", async () => {
    globalThis.fetch = async (input, init) => {
      const url = String(input);
      if (url.endsWith("/members")) return wireResponse({ members: [] });
      if (init?.method === "POST") return wireResponse(invitation("workspace-b"));
      return wireResponse({ invitations: [] });
    };
    mount("ws:admin");
    const create = await screen.findByRole("button", { name: "Create invite link" });
    await waitFor(() => expect(create).toBeEnabled());
    fireEvent.click(create);
    await screen.findByRole("textbox", { name: "Invite link" });
  });

  it("loads, copies and revokes selected-workspace links without organization-admin access", async () => {
    const calls: string[] = [];
    const writeText = vi.fn<(value: string) => Promise<void>>().mockResolvedValue(undefined);
    const oldClipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    try {
      globalThis.fetch = async (input, init) => {
        const url = String(input);
        calls.push(`${init?.method || "GET"} ${url}`);
        if (url.endsWith("/members"))
          return wireResponse({
            members: [{ id: "user", name: "Member", email: "user@example.test", role: "ws:admin" }],
          });
        if (url.endsWith("/users"))
          return wireResponse({ error: { code: "FORBIDDEN", message: "Forbidden" } }, { status: 403 });
        if (url.endsWith("/delete")) return wireResponse({ ok: true });
        if (url.endsWith("/invitations"))
          return wireResponse({
            invitations: [invitation(url.includes("workspace-b") ? "workspace-b" : "workspace-a")],
          });
        throw new Error(`Unexpected request ${url}`);
      };
      mount("ws:admin");
      const link = await screen.findByRole("textbox", { name: "Invite link" });
      expect(link).toHaveValue("https://example.test/accept-invitation/ws?token=workspace-b");
      fireEvent.click(screen.getByRole("button", { name: "Copy invite link" }));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith("https://example.test/accept-invitation/ws?token=workspace-b"),
      );
      fireEvent.click(screen.getByRole("button", { name: "Revoke invite link" }));
      await waitFor(() => expect(screen.queryByRole("textbox", { name: "Invite link" })).toBeNull());
      expect(calls).toContain("POST /api/mddb/v1/workspaces/workspace-b/invitations/invitation-workspace-b/delete");
      expect(calls.some((call) => call.includes("/organizations/") || call.includes("/workspace-a/"))).toBe(false);
    } finally {
      if (oldClipboard) Object.defineProperty(navigator, "clipboard", oldClipboard);
      else Reflect.deleteProperty(navigator, "clipboard");
    }
  });

  it("creates for the selected workspace and ignores a response after the selection changes", async () => {
    const created = Promise.withResolvers<Response>();
    const calls: string[] = [];
    globalThis.fetch = async (input, init) => {
      const url = String(input);
      calls.push(`${init?.method || "GET"} ${url}`);
      if (url.endsWith("/members") || url.endsWith("/users")) return wireResponse({ members: [], users: [] });
      if (init?.method === "POST") return created.promise;
      return wireResponse({ invitations: [] });
    };
    const select = mount("ws:admin");
    const create = await screen.findByRole("button", { name: "Create invite link" });
    await waitFor(() => expect(create).toBeEnabled());
    fireEvent.click(create);
    await waitFor(() => expect(calls).toContain("POST /api/mddb/v1/workspaces/workspace-b/invitations"));
    select("workspace-a");
    await waitFor(() => expect(screen.getByTestId("selected-workspace")).toHaveTextContent("workspace-a"));
    created.resolve(wireResponse(invitation("workspace-b")));
    await waitFor(() => expect(create).toBeEnabled());
    expect(screen.queryByDisplayValue("https://example.test/accept-invitation/ws?token=workspace-b")).toBeNull();
  });

  it("does not inherit active-workspace administrator rights for a selected viewer workspace", async () => {
    globalThis.fetch = async () => wireResponse({ invitations: [], users: [] });
    mount("ws:viewer");
    await screen.findByText("Only admins can view member list.");
    expect(screen.queryByRole("button", { name: "Create invite link" })).toBeNull();
  });

  describe("a failed sync", () => {
    // Serves the sync tab with a recorded sync whose cause is failure, or an idle one for null, and answers a
    // pull with pull.
    const serveSync = (failure: Record<string, unknown> | null, pull?: () => Response) => {
      globalThis.fetch = async (input) => {
        const url = String(input);
        if (url.endsWith("/github-app/available")) return wireResponse({ available: false });
        if (url.endsWith("/settings/git/pull") && pull) return pull();
        if (url.endsWith("/settings/git/status")) {
          if (!failure) return wireResponse({ sync_status: "idle" });
          return wireResponse({
            sync_status: failure.code === "CONFLICT" ? "conflict" : "error",
            last_sync_failure: failure,
          });
        }
        if (url.endsWith("/settings/git")) {
          return wireResponse({
            workspace_id: "workspace-b",
            url: "https://example.test/notes.git",
            type: "custom",
            auth_type: "token",
            created: 1000,
          });
        }
        return wireResponse(workspaceResponse("workspace-b", 1, 1));
      };
      mount("ws:admin", "sync");
    };

    it("explains a quota refusal in the user's language without diagnostics", async () => {
      serveSync({ operation: "pull", code: "QUOTA_EXCEEDED", details: { resource: "storage bytes", limit: 1024 } });
      const alert = await screen.findByRole("alert");
      expect(alert).toHaveTextContent("Could not pull. This workspace reached its storage limit: 1.0 KB.");
      expect(alert.querySelector("details")).toBeNull();
    });

    // Checks that alert explains a conflicting pull and links its page by title before its other file.
    const expectConflict = (alert: HTMLElement) => {
      expect(alert.querySelector("p")).toHaveTextContent(
        "Could not pull. Your changes and the remote's changes touch the same pages. Resolve the conflict in the remote repository, then pull again.",
      );
      const link = screen.getByRole("link", { name: "Roadmap" });
      expect(link.getAttribute("href")).toContain("page-1");
      expect([...alert.querySelectorAll("li")].map((item) => item.textContent)).toEqual(["Roadmap", "README.md"]);
    };

    it("lists the pages of a recorded conflict and keeps Git's output under technical details", async () => {
      serveSync({
        operation: "pull",
        code: "CONFLICT",
        details: { pages: [{ id: "page-1", title: "Roadmap" }], files: ["README.md"] },
        output: "merge conflicts detected: exit status 1: CONFLICT (content)",
      });
      const alert = await screen.findByRole("alert");
      expectConflict(alert);
      expect(alert.querySelector("details pre")).toHaveTextContent("merge conflicts detected");
    });

    it("explains a manual pull that conflicts as the recorded conflict reads", async () => {
      serveSync(null, () =>
        wireResponse(
          {
            error: { code: "CONFLICT", message: "merge conflict" },
            details: { pages: [{ id: "page-1", title: "Roadmap" }], files: ["README.md"] },
          },
          { status: 409 },
        ),
      );
      const pull = await screen.findByRole("button", { name: "Pull from remote" });
      await waitFor(() => expect(pull).toBeEnabled());
      fireEvent.click(pull);
      expectConflict(await screen.findByRole("alert"));
    });

    it("keeps the remote's output under technical details", async () => {
      serveSync({ operation: "push", code: "REMOTE_FAILED", output: "fatal: repository not found" });
      const alert = await screen.findByRole("alert");
      expect(alert).toHaveTextContent("Could not push. The Git remote refused the sync or could not be reached.");
      expect(alert.querySelector("details pre")).toHaveTextContent("fatal: repository not found");
    });
  });

  describe("quotas after the selection changes", () => {
    // Serves workspace-b's GET only when released, and workspace-a's with reply.
    const serve = (reply: () => Response) => {
      const pending = Promise.withResolvers<Response>();
      const writes: { url: string; body: unknown }[] = [];
      globalThis.fetch = async (input, init) => {
        const url = String(input);
        if (init?.method === "POST") {
          writes.push({ url, body: JSON.parse(String(init.body)) });
          return wireResponse(workspaceResponse("workspace-a", 2222, 4444));
        }
        if (url.endsWith("/workspaces/workspace-b")) return pending.promise;
        if (url.endsWith("/workspaces/workspace-a")) return reply();
        throw new Error(`Unexpected request ${url}`);
      };
      return { release: () => pending.resolve(wireResponse(workspaceResponse("workspace-b", 1111, 3333))), writes };
    };
    // Reports whether any of workspace-b's values is on screen.
    const showsB = () =>
      screen.queryAllByDisplayValue("1111").length > 0 ||
      screen.queryAllByText(/3,?333/).length > 0 ||
      screen.queryByDisplayValue("Name of workspace-b") !== null;

    it("shows and saves only the selected workspace's values when the previous read lands late", async () => {
      const { release, writes } = serve(() => wireResponse(workspaceResponse("workspace-a", 2222, 4444)));
      const select = mount("ws:admin", "quotas");
      select("workspace-a");
      await waitFor(() => expect(screen.getAllByDisplayValue("2222")).toHaveLength(6));
      release();
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(showsB()).toBe(false);
      expect(screen.getAllByDisplayValue("2222")).toHaveLength(6);

      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0]).toEqual({ url: "/api/mddb/v1/workspaces/workspace-a", body: { quotas: quotas(2222) } });
      expect(showsB()).toBe(false);
    });

    it("offers no save when the selected workspace cannot be read", async () => {
      const { release, writes } = serve(() =>
        wireResponse({ error: { code: "FORBIDDEN", message: "Forbidden" } }, { status: 403 }),
      );
      const select = mount("ws:admin", "quotas");
      select("workspace-a");
      await screen.findByText("Could not load. You do not have permission to do this.");
      release();
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(showsB()).toBe(false);
      expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
      expect(writes).toHaveLength(0);
    });
  });
});
