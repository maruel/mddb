// Verifies that an outsider joining through a workspace invitation is a guest: marked, kept below admin, kept out of organization settings.

import { test, expect, registerUser, createClient, gotoWithSession, joinWorkspace, waitForWorkspace } from "./helpers";

test("a workspace invitation makes an outsider a guest", async ({ page, browser, request }) => {
  const owner = await registerUser(request, "guest-owner");
  await gotoWithSession(page, owner.token);
  const wsId = await waitForWorkspace(page);
  const ownerApi = createClient(request, owner.token);
  const orgId = (await ownerApi.getMe()).organization_id!;
  const guest = await registerUser(request, "guest-outsider");
  const guestApi = createClient(request, guest.token);
  await joinWorkspace(ownerApi, guestApi, wsId, "ws:editor");
  const { name } = await guestApi.getMe();

  await test.step("the owner sees a guest who cannot be made administrator", async () => {
    await page.goto(`/settings/workspace/${wsId}`);
    const row = page.getByRole("row").filter({ hasText: guest.email });
    await expect(row.getByText("Guest", { exact: true })).toBeVisible();
    const role = row.getByRole("combobox", { name: `Role: ${name}` });
    await expect(role).toHaveValue("ws:editor");
    await expect(role.locator("option")).toHaveText(["Editor", "Viewer"]);
  });

  await test.step("organization members show each role", async () => {
    await page.goto(`/settings/org/${orgId}`);
    const guestRole = page.getByRole("row").filter({ hasText: guest.email }).getByRole("combobox");
    await expect(guestRole).toHaveValue("org:guest");
    await expect(
      page.getByRole("row").filter({ hasText: owner.email }).getByRole("cell", { name: "Owner", exact: true }),
    ).toBeVisible();
  });

  await test.step("the guest has no organization settings", async () => {
    const context = await browser.newContext();
    try {
      const guestPage = await context.newPage();
      await gotoWithSession(guestPage, guest.token, `/settings/org/${orgId}`);
      await expect(guestPage).toHaveURL(/\/settings\/user/);
    } finally {
      await context.close();
    }
  });
});
