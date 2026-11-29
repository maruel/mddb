// Exercises low workspace storage rejection, retained drafts, shrinking recovery, and the organization workspace limit.

import type { Page } from "@playwright/test";
import { test, expect, registerUser, createClient, gotoWithSession, waitForWorkspace } from "./helpers";

// Counts the requests a page sends with method to URLs ending in suffix.
function countRequests(page: Page, method: string, suffix: string): () => number {
  let count = 0;
  page.on("request", (r) => {
    if (r.method() === method && new URL(r.url()).pathname.endsWith(suffix)) count++;
  });
  return () => count;
}

test("workspace quota rejection preserves saved data and allows shrinking recovery", async ({ page, request }) => {
  const { token } = await registerUser(request, "workspace-quota-recovery");
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  const ws = createClient(request, token).ws(wsID);
  const source = await ws.createPage("0", { title: "Original title with room to shrink", content: "Original body" });
  const config = await ws.getWorkspace();
  await ws.updateWorkspace({ quotas: { ...config.quotas, max_storage_bytes: 0 } });
  await page.goto(`/w/@${wsID}/@${source.id}`);
  const title = page.getByRole("textbox", { name: "Title", exact: true });
  await expect(title).toHaveValue("Original title with room to shrink");
  // Read the server response before the browser SDK cancels retryable bodies.
  await page.route(`**/nodes/${source.id}/page`, async (route) => {
    const response = await route.fetch();
    if (response.status() === 429) {
      expect(await response.json()).toMatchObject({ error: { code: "QUOTA_EXCEEDED" } });
    }
    await route.fulfill({ response });
  });
  const rejected = page.waitForResponse((r) => r.url().endsWith(`/nodes/${source.id}/page`) && r.status() === 429);
  await title.fill("A much larger title that exceeds the workspace storage allowance and must remain a draft");
  await rejected;
  // The existing browser transport retries 429 at 1s/2s/4s before surfacing it.
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).toBeVisible({ timeout: 12000 });
  expect((await ws.getNode(source.id)).title).toBe("Original title with room to shrink");
  const saved = page.waitForResponse((r) => r.url().endsWith(`/nodes/${source.id}/page`) && r.status() === 200);
  await title.fill("Short");
  await saved;
  await expect.poll(async () => (await ws.getNode(source.id)).title).toBe("Short");
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).not.toBeVisible();
  await ws.deletePage(source.id);
});

test("an organization at its workspace limit refuses another until the limit rises", async ({ page, request }) => {
  const { token } = await registerUser(request, "org-workspace-limit");
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  const client = createClient(request, token);
  const org = client.org((await client.ws(wsID).getWorkspace()).organization_id);
  const { quotas, workspace_count } = await org.getOrganization();
  expect(workspace_count).toBe(1);
  await org.updateOrgPreferences({ quotas: { ...quotas, max_workspaces_per_org: 1 } });
  await page.getByTestId("create-workspace-button").click();
  const dialog = page.getByRole("dialog", { name: "Create Workspace", exact: true });
  await dialog.getByLabel("Workspace Name").fill("Over the limit");
  const create = dialog.getByRole("button", { name: "Create", exact: true });
  const creations = countRequests(page, "POST", "/workspaces");
  await create.click();
  await expect(
    dialog.getByText("Error: Quota exceeded: maximum 1 workspaces per org allowed", { exact: true }),
  ).toBeVisible();
  expect(creations()).toBe(1);
  expect((await org.getOrganization()).workspace_count).toBe(1);
  await org.updateOrgPreferences({ quotas: { ...quotas, max_workspaces_per_org: 2 } });
  await create.click();
  await expect(dialog).not.toBeVisible({ timeout: 10000 });
  await expect(page).not.toHaveURL(new RegExp(`/w/@${wsID}`), { timeout: 10000 });
  expect((await org.getOrganization()).workspace_count).toBe(2);
});
