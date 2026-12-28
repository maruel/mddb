// Tests the admin dashboard's pooled and raw storage.

import { afterEach, it } from "node:test";
import { cleanup, render, screen, waitFor, within } from "@solidjs/testing-library";
import { expect, vi } from "@tests/expect";
import type { AdminServerDetail } from "@sdk/types.gen";
import { AuthContext, type AuthContextValue } from "../../contexts/AuthContext";
import { I18nProvider } from "../../i18n";
import { createApi } from "../../useApi";
import AdminDashboard from "./AdminDashboard";

afterEach(cleanup);

const detail: AdminServerDetail = {
  user_count: 1,
  org_count: 1,
  workspace_count: 2,
  total_storage: 3 * 1024,
  active_sessions: 1,
  organizations: [
    {
      id: "org",
      name: "Acme",
      member_count: 1,
      guest_count: 0,
      workspace_count: 2,
      created: new Date(1000),
      workspaces: [],
    },
  ],
  request_metrics: {
    server_start_time: new Date(1000),
    uptime: 60,
    auth_count: 0,
    write_count: 0,
    read_auth_count: 0,
    read_unauth_count: 0,
  },
  pooled_storage_bytes: 2048,
  data_directory_bytes: 5 * 1024 * 1024,
};

function renderDashboard(resp: AdminServerDetail) {
  // Spy on a plain copy: the validated client resolves each call on a fresh client, which a spy would not reach.
  const api = { ...createApi(undefined, "A") };
  vi.spyOn(api, "getServerDetail").mockResolvedValue(resp);
  const auth: AuthContextValue = {
    frontendIdentity: () => null,
    user: () => null,
    identity: () => 1,
    ready: () => true,
    api: () => api,
    wsApi: () => null,
    orgApi: () => null,
    login: () => {},
    setUser: () => {},
    logout: async () => {},
    refreshUser: async () => {},
  };
  render(() => (
    <I18nProvider>
      <AuthContext.Provider value={auth}>
        <AdminDashboard />
      </AuthContext.Provider>
    </I18nProvider>
  ));
}

it("shows pooled usage beside the raw data directory size", async () => {
  renderDashboard(detail);
  // The dictionary loads asynchronously.
  const pooled = await waitFor(() => {
    const card = screen.getByTestId("admin-pooled-storage");
    expect(within(card).getByText("Counted against limits")).toBeVisible();
    return card;
  });
  expect(within(pooled).getByText("2.0 KB")).toBeVisible();
  const raw = screen.getByTestId("admin-data-directory");
  expect(within(raw).getByText("5.0 MB")).toBeVisible();
  expect(within(raw).getByText("Includes Git history and staging")).toBeVisible();
});

it("counts an organization's guests beside its members", async () => {
  renderDashboard({
    ...detail,
    organizations: (detail.organizations ?? []).map((org) => ({ ...org, member_count: 3, guest_count: 2 })),
  });
  expect(await screen.findByText("3 + 2 guests")).toBeVisible();
});
