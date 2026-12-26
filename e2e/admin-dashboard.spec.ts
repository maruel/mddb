// Shows the server administrator pooled workspace storage and the raw data directory size.

import { test, expect, createClient, gotoWithSession } from "./helpers";
import { ADMIN_TOKEN_ENV } from "./global-setup";
import type { AdminServerDetail } from "../sdk/mddb/ts/v1/types.gen";

test("the admin dashboard shows pooled storage and the data directory size", async ({ page, request }) => {
  const token = process.env[ADMIN_TOKEN_ENV];
  if (!token) throw new Error("global setup registered no administrator");
  // Own content makes the pool non-empty however the specs are scheduled.
  const client = createClient(request, token);
  const org = await client.createOrganization({ name: "Admin storage" });
  const ws = await client.org(org.id).createWorkspace({ name: "Admin storage" });
  await client.ws(ws.id).createPage("0", { title: "Pooled", content: "Counted against storage limits" });
  // The pool learns a write at the workspace's next growth check.
  await client.ws(ws.id).createPage("0", { title: "Measured", content: "Measures the first page" });

  const loaded = page.waitForResponse((r) => r.url().endsWith("/api/mddb/v1/admin/server") && r.ok());
  await gotoWithSession(page, token, "/settings/server");
  const detail = (await (await loaded).json()) as AdminServerDetail;
  expect(detail.pooled_storage_bytes).toBeGreaterThan(0);
  // Git history and server tables are outside the pool.
  expect(detail.data_directory_bytes).toBeGreaterThan(detail.pooled_storage_bytes);

  const pooled = page.getByTestId("admin-pooled-storage");
  await expect(pooled).toContainText("Total Storage");
  await expect(pooled).toContainText("Counted against limits");
  await expect(pooled).toContainText(/\d(\.\d)? (B|KB|MB|GB)/);
  const raw = page.getByTestId("admin-data-directory");
  await expect(raw).toContainText("Data Directory");
  await expect(raw).toContainText("Includes Git history and staging");
  await expect(raw).toContainText(/\d(\.\d)? (B|KB|MB|GB)/);
});
