// Exercises profile, appearance, and workspace settings through the browser.
import type { Page } from "@playwright/test";
import { waitForWorkspace, test, expect, registerUser, createClient, gotoWithSession, joinWorkspace } from "./helpers";

// Helper to open user menu and click an option
async function openUserMenuAndClick(page: Page, optionText: string) {
  // Click on user menu avatar button (shows initials like "PT")
  const avatarButton = page.locator('[class*="avatarButton"]').first();
  await avatarButton.click();

  // Click on option in dropdown (menuitem role for accessibility)
  const option = page.getByRole("menuitem", { name: optionText, exact: true });
  await expect(option).toBeVisible({ timeout: 3000 });
  await option.click();
}

test("member invitation forms send the API role values", async ({ page, request }) => {
  const owner = await registerUser(request, "invite-owner");
  const invitee = await registerUser(request, "invite-member");
  await gotoWithSession(page, owner.token);
  await waitForWorkspace(page);

  await page.setViewportSize({ width: 390, height: 900 });

  const client = createClient(request, owner.token);
  const me = await client.getMe();
  const orgID = me.organization_id!;
  const wsID = me.workspace_id!;

  await page.goto(`/settings/org/${orgID}`);
  const orgForm = page.locator('form[class*="inviteForm"]');
  await orgForm.locator('input[type="email"]').fill(invitee.email);
  await orgForm.locator("select").selectOption("org:admin");
  const invite = orgForm.getByRole("button", { name: "Create invite link", exact: true });
  await expect(invite.locator('svg[aria-hidden="true"]')).toBeVisible();
  for (const width of [390, 195]) {
    await page.setViewportSize({ width, height: 900 });
    const formBox = await orgForm.boundingBox();
    if (formBox === null) throw new Error("Invite form is not visible");
    for (const control of await orgForm.locator("input, select, button").all()) {
      const box = await control.boundingBox();
      if (box === null) throw new Error("Invite control is not visible");
      expect(box.x).toBeGreaterThanOrEqual(formBox.x);
      expect(box.x + box.width).toBeLessThanOrEqual(formBox.x + formBox.width);
    }
  }
  await page.setViewportSize({ width: 390, height: 900 });
  await invite.click();
  await expect
    .poll(
      async () =>
        (await client.org(orgID).listOrgInvitations()).invitations?.find((i) => i.email === invitee.email)?.role,
    )
    .toBe("org:admin");

  await page.goto(`/settings/workspace/${wsID}`);
  const wsForm = page.locator('form[class*="inviteForm"]');
  await wsForm.locator('input[type="email"]').fill(invitee.email);
  await wsForm.locator("select").selectOption("ws:editor");
  await wsForm.locator('button[type="submit"]').click();
  await expect
    .poll(
      async () => (await client.ws(wsID).listWSInvitations()).invitations?.find((i) => i.email === invitee.email)?.role,
    )
    .toBe("ws:editor");
});

test.describe("User Profile Settings", () => {
  test(
    "navigate to profile and verify user info displayed",
    { tag: "@screenshot" },
    async ({ page, request, takeScreenshot }) => {
      const { email, token } = await registerUser(request, "profile-view");
      await gotoWithSession(page, token);
      await waitForWorkspace(page);

      await openUserMenuAndClick(page, "Profile");

      // Should navigate to profile page
      await expect(page).toHaveURL("/settings/user", { timeout: 5000 });

      // User info should be displayed
      await expect(page.getByText(email)).toBeVisible({ timeout: 5000 });
      await expect(page.getByText("profile-view Test User", { exact: true })).toBeVisible();

      await takeScreenshot("profile-page");
    },
  );

  test("change language setting and verify UI updates", async ({ page, request }) => {
    const { token } = await registerUser(request, "language-change");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    await openUserMenuAndClick(page, "Profile");
    await expect(page).toHaveURL("/settings/user", { timeout: 5000 });

    // Find language selector
    const languageSelect = page.locator("select").filter({ has: page.locator('option[value="en"]') });
    await expect(languageSelect).toBeVisible({ timeout: 5000 });

    // Change to French
    await languageSelect.selectOption("fr");

    // Save changes (use specific text to avoid matching password form button)
    const saveButton = page.getByRole("button", { name: "Save Changes" });
    await saveButton.click();

    // Should show success message (in French or English)
    await expect(page.locator('[class*="success"]')).toBeVisible({ timeout: 5000 });
  });

  test("theme follows the browser until an explicit preference is saved with the keyboard", async ({
    page,
    request,
  }, testInfo) => {
    const { email, token } = await registerUser(request, "theme-change");
    await page.emulateMedia({ colorScheme: "light" });
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    await openUserMenuAndClick(page, "Profile");
    await expect(page).toHaveURL("/settings/user", { timeout: 5000 });

    const themeSelect = page.getByRole("combobox", { name: "Theme" });
    const canvas = page.locator("body");
    const root = page.locator("html");
    const chromeColor = page.locator('meta[name="theme-color"]').first();
    await expect(themeSelect).toHaveValue("system");
    const lightChrome = await chromeColor.getAttribute("content");
    const lightBackground = await canvas.evaluate((body) => getComputedStyle(body).backgroundColor);
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(canvas).not.toHaveCSS("background-color", lightBackground);
    expect(await chromeColor.getAttribute("content")).not.toBe(lightChrome);
    const darkChrome = await chromeColor.getAttribute("content");
    const darkBackground = await canvas.evaluate((body) => getComputedStyle(body).backgroundColor);
    await page.emulateMedia({ colorScheme: "light" });
    await expect(canvas).toHaveCSS("background-color", lightBackground);

    await themeSelect.selectOption("dark");
    await expect(canvas).toHaveCSS("background-color", lightBackground);

    const saveButton = page.getByRole("button", { name: "Save Changes", exact: true });
    await expect(saveButton).toHaveAttribute("title", "Save Changes");
    await expect(saveButton).toHaveText("");
    await expect(saveButton.locator('svg[aria-hidden="true"]')).toBeVisible();
    for (const width of [1280, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      await saveButton.scrollIntoViewIfNeeded();
      const box = await saveButton.boundingBox();
      if (box === null) throw new Error("Save action is not visible");
      expect(box.width).toBeGreaterThanOrEqual(40);
      expect(box.height).toBeGreaterThanOrEqual(40);
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      await saveButton.focus();
      await expect(saveButton).toBeFocused();
      await page.screenshot({ path: testInfo.outputPath(`settings-save-${width}.png`) });
    }
    await saveButton.press("Space");
    await expect(root).toHaveCSS("color-scheme", "dark");
    expect(await chromeColor.getAttribute("content")).toBe(darkChrome);
    await expect(canvas).toHaveCSS("background-color", darkBackground);
    const accountEmail = page.getByText(email, { exact: true });
    expect(await accountEmail.evaluate((el) => el.scrollWidth)).toBeLessThanOrEqual(
      await accountEmail.evaluate((el) => el.clientWidth),
    );
    await page.screenshot({ path: testInfo.outputPath("settings-dark-320.png") });

    await page.reload();
    await expect(themeSelect).toHaveValue("dark");
    await expect(canvas).toHaveCSS("background-color", darkBackground);

    await page.emulateMedia({ colorScheme: "dark" });
    await themeSelect.selectOption("light");
    await saveButton.click();
    await expect(root).toHaveCSS("color-scheme", "light");
    await expect(canvas).toHaveCSS("background-color", lightBackground);

    await themeSelect.selectOption("system");
    await saveButton.click();
    await expect(canvas).toHaveCSS("background-color", darkBackground);
    await page.emulateMedia({ colorScheme: "light" });
    await expect(canvas).toHaveCSS("background-color", lightBackground);
  });

  test("back button returns to previous page", async ({ page, request }) => {
    const { token } = await registerUser(request, "profile-back");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    await openUserMenuAndClick(page, "Profile");
    await expect(page).toHaveURL("/settings/user", { timeout: 5000 });

    // Click back button
    const backButton = page.locator("button", { hasText: /Back|←/ });
    await backButton.click();

    // Should return to workspace view
    await waitForWorkspace(page);
    await expect(page).not.toHaveURL("/settings/user");
  });
});

test.describe("Workspace Settings", () => {
  test("navigate to workspace settings via sidebar", async ({ page, request }) => {
    const { token } = await registerUser(request, "ws-settings");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    // Hover over workspace header to reveal settings button, then click
    const workspaceHeader = page.locator('aside [class*="workspaceHeader"]');
    await workspaceHeader.hover();
    const settingsButton = page.locator('[data-testid="workspace-settings-button"]');
    await expect(settingsButton).toBeVisible({ timeout: 3000 });
    await settingsButton.click();

    // Should be on settings page (URL contains workspace ID)
    await expect(page).toHaveURL(/\/settings\/workspace\//, { timeout: 5000 });

    // Settings tabs should be visible (use exact: true to avoid matching workspace button in header)
    await expect(page.getByRole("button", { name: "Members", exact: true })).toBeVisible({ timeout: 5000 });
    await expect(page.getByRole("button", { name: "Workspace", exact: true })).toBeVisible();
  });

  test("workspace settings tabs navigation", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
    const { token } = await registerUser(request, "ws-tabs");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    // Navigate to settings via sidebar settings button
    const workspaceHeader = page.locator('aside [class*="workspaceHeader"]');
    await workspaceHeader.hover();
    const settingsButton = page.locator('[data-testid="workspace-settings-button"]');
    await expect(settingsButton).toBeVisible({ timeout: 3000 });
    await settingsButton.click();
    await expect(page).toHaveURL(/\/settings\/workspace\//, { timeout: 5000 });

    // Click Members tab (use exact match to avoid conflicts)
    const membersTab = page.getByRole("button", { name: "Members", exact: true });
    await membersTab.click();
    await expect(membersTab).toHaveAttribute("aria-current", "true", { timeout: 3000 });
    await takeScreenshot("settings-members");

    // Click Workspace tab (use exact match)
    const workspaceTab = page.getByRole("button", { name: "Workspace", exact: true });
    await workspaceTab.click();
    await expect(workspaceTab).toHaveAttribute("aria-current", "true", { timeout: 3000 });
    await takeScreenshot("settings-workspace");

    // The registered user administers the workspace, which Git Sync requires.
    const gitTab = page.getByRole("button", { name: "Git Sync", exact: true });
    await gitTab.click();
    await expect(gitTab).toHaveAttribute("aria-current", "true", { timeout: 3000 });
    await takeScreenshot("settings-git-sync");
  });

  test("members list shows current user", async ({ page, request }) => {
    const { email, token } = await registerUser(request, "members-list");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    // Navigate to settings via sidebar settings button
    const workspaceHeader = page.locator('aside [class*="workspaceHeader"]');
    await workspaceHeader.hover();
    const settingsButton = page.locator('[data-testid="workspace-settings-button"]');
    await expect(settingsButton).toBeVisible({ timeout: 3000 });
    await settingsButton.click();
    await expect(page).toHaveURL(/\/settings\/workspace\//, { timeout: 5000 });

    // Members tab should be active by default - click to be sure
    const membersTab = page.getByRole("button", { name: "Members", exact: true });
    await membersTab.click();

    // Current user should be in the list
    await expect(page.getByText(email)).toBeVisible({ timeout: 5000 });
    await expect(page.getByText("members-list Test User", { exact: true })).toBeVisible();
  });

  test("member roles break only between words beside long emails", async ({ page, request }) => {
    const admin = await registerUser(request, "member-role-wrap");
    const adminClient = createClient(request, admin.token);
    // French has the longest admin role; a long email leaves its column the least room.
    await adminClient.updateUserSettings({ settings: { theme: "light", language: "fr" } });
    await gotoWithSession(page, admin.token);
    await waitForWorkspace(page);
    const wsId = (await adminClient.getMe()).workspace_id!;
    const editor = await registerUser(request, "Averylongmembernamewithoutspacesforresponsivememberlayout");
    await joinWorkspace(adminClient, createClient(request, editor.token), wsId, "ws:editor");
    await page.goto(`/settings/workspace/${wsId}`);
    await expect(page.getByText(editor.email)).toBeVisible();
    const adminRole = page
      .getByRole("row")
      .filter({ hasText: admin.email })
      .getByRole("cell")
      .filter({ hasText: "Administrateur" });
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 800 });
      // A word broken across lines renders as one client rect per line.
      const lines = await adminRole.evaluate((cell) => {
        const text = [...cell.childNodes].find((node) => node.textContent?.includes("Administrateur"))!;
        const range = document.createRange();
        range.selectNodeContents(text);
        return new Set([...range.getClientRects()].map((rect) => Math.round(rect.top))).size;
      });
      expect(lines, `role lines at ${width}px`).toBe(1);
    }
  });

  test("rename workspace", async ({ page, request }) => {
    const { token } = await registerUser(request, "rename-ws");
    const client = createClient(request, token);
    await gotoWithSession(page, token);
    await waitForWorkspace(page);
    const wsID = (await client.getMe()).workspace_id!;

    // Navigate to settings via sidebar settings button
    const workspaceHeader = page.locator('aside [class*="workspaceHeader"]');
    await workspaceHeader.hover();
    const settingsButton = page.locator('[data-testid="workspace-settings-button"]');
    await expect(settingsButton).toBeVisible({ timeout: 3000 });
    await settingsButton.click();
    await expect(page).toHaveURL(/\/settings\/workspace\//, { timeout: 5000 });

    // Click Workspace tab (use exact match to avoid matching workspace button in header)
    const workspaceTab = page.getByRole("button", { name: "Workspace", exact: true });
    await workspaceTab.click();

    // Find workspace name input (labeled "Workspace Name")
    const wsNameInput = page.locator("label", { hasText: "Workspace Name" }).locator("..").locator("input");
    const originalName = (await client.ws(wsID).getWorkspace()).name;
    await expect(wsNameInput).toHaveValue(originalName, { timeout: 5000 });

    // Change the name
    await wsNameInput.fill("Renamed Workspace");
    await expect(wsNameInput).toHaveValue("Renamed Workspace");

    // Save
    const saveButton = page.locator('button[type="submit"]');
    await saveButton.click();

    // Should show success
    await expect(page.locator('[class*="success"]')).toBeVisible({ timeout: 5000 });
    await expect.poll(async () => (await client.ws(wsID).getWorkspace()).name).toBe("Renamed Workspace");
  });
});

test.describe("Authentication", () => {
  test("logout clears session and redirects to login", async ({ page, request }) => {
    const { token } = await registerUser(request, "logout-test");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    await openUserMenuAndClick(page, "Logout");

    // Logout is async - wait for the sidebar to disappear first
    await expect(page.locator("aside")).not.toBeVisible({ timeout: 10000 });

    // Should see login form (auth page)
    await expect(page.locator("form")).toBeVisible({ timeout: 10000 });
  });

  test("invalid token redirects to login", { tag: "@screenshot" }, async ({ page, takeScreenshot }) => {
    // Try to access with an invalid token
    await page.goto("/?token=invalid_token_12345");

    // Should eventually see login form after auth failure
    await expect(page.locator("form")).toBeVisible({ timeout: 10000 });

    await takeScreenshot("login-page");
  });
});

test("profile settings report the outcome of a provider link once", async ({ page, request }) => {
  const { token } = await registerUser(request, "link-outcome");
  await gotoWithSession(page, token, "/settings/user?error=CONFLICT");
  await expect(
    page
      .getByRole("alert")
      .getByText("Could not link the account. This provider account is already linked to another user."),
  ).toBeVisible();
  await expect(page).toHaveURL("/settings/user");

  await page.goto("/settings/user?oauth_linked=true");
  await expect(page.getByText("Account linked successfully")).toBeVisible();
  await expect(page).toHaveURL("/settings/user");
});

test("workspace settings fit a phone: tabs collapse to a select and the Git remote reflows", async ({
  page,
  request,
}) => {
  const { token } = await registerUser(request, "settings-narrow");
  await page.setViewportSize({ width: 390, height: 844 });
  await gotoWithSession(page, token);
  const wsID = await waitForWorkspace(page);
  await createClient(request, token).ws(wsID).updateGitRemote({
    url: "https://github.com/example/a-long-repository-name.git",
    type: "github",
    auth_type: "token",
  });
  await page.goto(`/settings/workspace/${wsID}`);

  const sections = page.getByRole("combobox", { name: "Workspace Settings", exact: true });
  await expect(sections).toHaveValue("members");
  await expect(page.getByRole("button", { name: "Git Sync", exact: true })).toHaveCount(0);
  await sections.selectOption({ label: "Git Sync" });
  await expect(page).toHaveURL(/#sync$/);
  await expect(page.getByText("https://github.com/example/a-long-repository-name.git")).toBeVisible();
  const push = page.getByRole("button", { name: "Push to remote", exact: true });
  const pull = page.getByRole("button", { name: "Pull from remote", exact: true });
  await expect(push).toBeInViewport({ ratio: 1 });
  await expect(pull).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

  // A wide pane shows every tab, with the current one marked.
  await page.setViewportSize({ width: 1280, height: 800 });
  const gitTab = page.getByRole("button", { name: "Git Sync", exact: true });
  await expect(gitTab).toHaveAttribute("aria-current", "true");
  await expect(sections).toBeHidden();
});
