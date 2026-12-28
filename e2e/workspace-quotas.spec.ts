// Exercises actionable quota refusals without resends, recovery, and deleting imported tables over quota.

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

test("workspace quota rejection shows at once, preserves saved data and allows shrinking recovery", async ({
  page,
  request,
}) => {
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
  const saves = countRequests(page, "POST", `/nodes/${source.id}/page`);
  const rejected = page.waitForResponse((r) => r.url().endsWith(`/nodes/${source.id}/page`) && r.status() === 429);
  await title.fill("A much larger title that exceeds the workspace storage allowance and must remain a draft");
  expect(await (await rejected).json()).toMatchObject({
    error: { code: "QUOTA_EXCEEDED" },
    details: { resource: "storage bytes", limit: 0 },
  });
  // The failure shows once its single request returns; a transport retry would
  // have sent three more over seven seconds first.
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).toBeVisible();
  await expect(page.getByTestId("workspace-feedback")).toContainText(
    "Could not save the page automatically. This workspace reached its storage limit: 0 B.",
  );
  expect(saves()).toBe(1);
  expect((await ws.getNode(source.id)).title).toBe("Original title with room to shrink");
  const saved = page.waitForResponse((r) => r.url().endsWith(`/nodes/${source.id}/page`) && r.status() === 200);
  await title.fill("Short");
  await saved;
  await expect.poll(async () => (await ws.getNode(source.id)).title).toBe("Short");
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).not.toBeVisible();
  await ws.deletePage(source.id);
});

test("an organization storage pool rejects a write that fits its workspace", async ({ page, request }) => {
  const { token } = await registerUser(request, "org-storage-pool");
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  const client = createClient(request, token);
  const ws = client.ws(wsID);
  const source = await ws.createPage("0", { title: "Pooled title with room to shrink", content: "Original body" });
  const config = await ws.getWorkspace();
  // The workspace inherits the server's per-workspace ceiling; only the pool is low.
  expect(config.quotas.max_storage_bytes).toBe(-1);
  const org = client.org(config.organization_id);
  const { quotas } = await org.getOrganization();
  await org.updateOrgPreferences({ quotas: { ...quotas, max_total_storage_bytes: 1 } });
  await page.goto(`/w/@${wsID}/@${source.id}`);
  const title = page.getByRole("textbox", { name: "Title", exact: true });
  await expect(title).toHaveValue("Pooled title with room to shrink");
  const saves = countRequests(page, "POST", `/nodes/${source.id}/page`);
  await title.fill("A much larger title that exceeds the organization storage pool and must remain a draft");
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).toBeVisible();
  await expect(page.getByTestId("workspace-feedback")).toContainText(
    "Could not save the page automatically. This organization reached its storage limit: 1 B.",
  );
  expect(saves()).toBe(1);
  expect((await ws.getNode(source.id)).title).toBe("Pooled title with room to shrink");
  const saved = page.waitForResponse((r) => r.url().endsWith(`/nodes/${source.id}/page`) && r.status() === 200);
  await title.fill("Short");
  await saved;
  await expect.poll(async () => (await ws.getNode(source.id)).title).toBe("Short");
  await expect(page.getByRole("status").filter({ hasText: "Auto-save failed" })).not.toBeVisible();
  await org.updateOrgPreferences({ quotas });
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
    dialog
      .getByRole("alert")
      .getByText("Could not create the workspace. This organization reached its workspace limit: 1.", {
        exact: true,
      }),
  ).toBeVisible();
  expect(creations()).toBe(1);
  expect((await org.getOrganization()).workspace_count).toBe(1);
  await org.updateOrgPreferences({ quotas: { ...quotas, max_workspaces_per_org: 2 } });
  await create.click();
  await expect(dialog).not.toBeVisible({ timeout: 10000 });
  await expect(page).not.toHaveURL(new RegExp(`/w/@${wsID}`), { timeout: 10000 });
  expect((await org.getOrganization()).workspace_count).toBe(2);
});

test("a write is never resent after a server error", async ({ page, request }) => {
  const { token } = await registerUser(request, "write-not-resent");
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  const ws = createClient(request, token).ws(wsID);
  const source = await ws.createPage("0", { title: "Server error source", content: "Body" });
  await page.goto(`/w/@${wsID}/@${source.id}`);
  const title = page.getByRole("textbox", { name: "Title", exact: true });
  await expect(title).toHaveValue("Server error source");
  const writes = countRequests(page, "POST", `/nodes/${source.id}/page`);
  // The proxy failed after forwarding: the write may or may not have landed.
  await page.route(`**/nodes/${source.id}/page`, async (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    await route.fulfill({ status: 503, json: { error: { code: "INTERNAL_ERROR", message: "upstream unavailable" } } });
  });
  await title.fill("Written during an outage");
  // An uncertain write asks the user to review rather than repeating it.
  await expect(page.getByTestId("workspace-feedback")).toContainText("The save could not be confirmed.");
  expect(writes()).toBe(1);
});

test("an imported JSONL-only table opens and deletes over quota", async ({ page, request }) => {
  const { access, readFile, rm, writeFile } = await import("node:fs/promises");
  const { token } = await registerUser(request, "jsonl-only-table");
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  const ws = createClient(request, token).ws(wsID);
  const table = await ws.createTable("0", { title: "Stored title", properties: [{ name: "Name", type: "text" }] });
  await ws.createRecord(table.id, { data: { Name: "Imported row" } });
  // The Notion importer stores a database without views as data.jsonl alone and
  // records its title only in its manifest. Reuse the API-produced rows; only
  // the manifest line is written here.
  const dir = `data-e2e/${wsID}/${table.id}`;
  await rm(`${dir}/metadata.json`);
  expect(await readFile(`${dir}/data.jsonl`, "utf8")).toContain("Imported row");
  const entry = { id: table.id, title: "Imported tasks", type: "table", created: 0, modified: 0 };
  await writeFile(`data-e2e/${wsID}/nodes.jsonl`, `${JSON.stringify(entry)}\n`);
  await page.reload();
  await waitForWorkspace(page);
  const node = page.getByTestId(`sidebar-node-${table.id}`);
  await expect(node).toContainText("Imported tasks");
  await node.click();
  await expect(page).toHaveURL(new RegExp(table.id), { timeout: 10000 });
  await expect(page.locator("table")).toBeVisible();
  const read = await ws.getNode(table.id);
  expect([read.has_table, read.has_page, read.title]).toEqual([true, false, "Imported tasks"]);
  const records = await ws.listRecords(table.id, { ViewID: "", Filters: "", Sorts: "", Offset: 0, Limit: 10 });
  expect((records.records ?? []).map((r) => r.data?.Name)).toEqual(["Imported row"]);
  const config = await ws.getWorkspace();
  await ws.updateWorkspace({ quotas: { ...config.quotas, max_storage_bytes: 0 } });
  page.once("dialog", (dialog) => dialog.accept());
  const item = node.locator("> div").first();
  await item.hover();
  await item.getByTestId("delete-node-button").click();
  await expect(node).not.toBeVisible();
  await expect(access(dir)).rejects.toThrow();
  await expect(ws.getNode(table.id)).rejects.toThrow();
});
