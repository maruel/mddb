// E2E tests for mobile-responsive sidebar and UI.
import {
  test,
  expect,
  registerUser,
  waitForWorkspace,
  fillEditorContent,
  createClient,
  gotoWithSession,
} from "./helpers";

// Use mobile viewport for all tests in this file
test.use({
  viewport: { width: 375, height: 667 }, // iPhone SE size
});

test.describe("Mobile UI - Sidebar Toggle", () => {
  test("hamburger menu shows and hides sidebar", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
    const { token } = await registerUser(request, "mobile-sidebar");
    await gotoWithSession(page, token);

    // Wait for app to load
    await waitForWorkspace(page);
    await takeScreenshot("mobile-initial");

    // On mobile, sidebar should be hidden by default
    const sidebar = page.locator("aside");
    // Sidebar might be rendered but not visible (hidden via CSS)
    // Check if it's not in the visible viewport or has specific mobile classes
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await expect(hamburgerButton).toBeVisible({ timeout: 5000 });

    // Click hamburger to open sidebar
    await hamburgerButton.click();

    // Sidebar should now be visible
    await expect(sidebar).toBeVisible({ timeout: 3000 });
    await expect(sidebar).toHaveClass(/open/);
    await takeScreenshot("mobile-sidebar-open");

    // Click hamburger again to close
    await hamburgerButton.click();

    // Sidebar should be hidden again (or lose the open class)
    await expect(sidebar).not.toHaveClass(/open/);

    // Wait for close animation to complete (sidebar fully off-screen)
    await expect(async () => {
      const box = await sidebar.boundingBox();
      expect(box === null || box.x + box.width <= 0).toBe(true);
    }).toPass({ timeout: 500 });

    await takeScreenshot("mobile-sidebar-closed");
  });

  test("clicking backdrop closes mobile sidebar", async ({ page, request }) => {
    const { token } = await registerUser(request, "mobile-backdrop");
    await gotoWithSession(page, token);
    await waitForWorkspace(page);

    // Open sidebar
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await hamburgerButton.click();

    const sidebar = page.locator("aside");
    await expect(sidebar).toHaveClass(/open/, { timeout: 3000 });

    // Click on backdrop (the dark overlay behind the sidebar)
    // The backdrop is behind the sidebar (z-index 99 vs 100), so we must click
    // on the visible portion to the right of the sidebar.
    const backdrop = page.locator('[class*="backdrop"], [class*="Backdrop"]');
    await expect(backdrop).toBeVisible();
    const sidebarBox = await sidebar.boundingBox();
    const backdropBox = await backdrop.boundingBox();
    // Click horizontally centered between sidebar's right edge and backdrop's right edge
    const clickX = sidebarBox!.width + (backdropBox!.width - sidebarBox!.width) / 2;
    await backdrop.click({ position: { x: clickX, y: backdropBox!.height / 2 } });
    // Sidebar should close
    await expect(sidebar).not.toHaveClass(/open/);
  });

  test("selecting a page closes mobile sidebar", async ({ page, request }) => {
    const { token } = await registerUser(request, "mobile-select");
    await gotoWithSession(page, token);

    const wsID = await waitForWorkspace(page);

    // Create a page
    const client = createClient(request, token);
    const pageData = await client.ws(wsID).createPage("0", {
      title: "Mobile Test Page",
      content: "Mobile content",
    });

    await page.reload();
    await waitForWorkspace(page);

    // Open sidebar
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await hamburgerButton.click();

    const sidebar = page.locator("aside");
    await expect(sidebar).toHaveClass(/open/, { timeout: 3000 });

    // Click on the page in sidebar
    const pageNode = page.locator(`[data-testid="sidebar-node-${pageData.id}"]`);
    await expect(pageNode).toBeVisible({ timeout: 5000 });
    await pageNode.click();

    // Sidebar should auto-close
    await expect(sidebar).not.toHaveClass(/open/, { timeout: 3000 });

    // Page content should be visible
    await expect(page.getByText("Mobile content", { exact: true })).toBeVisible({ timeout: 5000 });
  });

  test("opening the history of the current page closes mobile sidebar", async ({ page, request }) => {
    const { token } = await registerUser(request, "mobile-history");
    await gotoWithSession(page, token);
    const wsID = await waitForWorkspace(page);
    const node = await createClient(request, token).ws(wsID).createPage("0", { title: "History", content: "Text" });
    await page.goto(`/w/@${wsID}/@${node.id}`);
    await expect(page.getByText("Text", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Toggle menu" }).click();
    const sidebar = page.locator("aside");
    await expect(sidebar).toHaveClass(/open/);

    await page.getByTestId(`sidebar-node-${node.id}`).click({ button: "right" });
    await page.getByTestId("context-menu-history").click();

    await expect(page.getByRole("heading", { name: "Version History" })).toBeVisible();
    await expect(sidebar).not.toHaveClass(/open/);
  });
});

test.describe("Mobile UI - Layout", () => {
  test("content area uses full width on mobile", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
    const { token } = await registerUser(request, "mobile-layout");
    await gotoWithSession(page, token);

    const wsID = await waitForWorkspace(page);

    // Create a page
    const client = createClient(request, token);
    const pageData = await client.ws(wsID).createPage("0", {
      title: "Mobile Layout Test",
      content: "Testing mobile layout",
    });

    await page.reload();
    await waitForWorkspace(page);

    // Open sidebar and select page
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await hamburgerButton.click();
    await page.locator(`[data-testid="sidebar-node-${pageData.id}"]`).click();
    await expect(page.getByText("Testing mobile layout", { exact: true })).toBeVisible({ timeout: 5000 });

    // Main content should be nearly full width (accounting for some padding)
    const mainContent = page.locator('main, [class*="main"]');
    const box = await mainContent.boundingBox();
    expect(box).toBeTruthy();
    // Should be at least 90% of viewport width
    expect(box!.width).toBeGreaterThan(375 * 0.9);

    await takeScreenshot("mobile-full-width");
  });

  test("editor works on mobile with virtual keyboard consideration", async ({ page, request }) => {
    const { token } = await registerUser(request, "mobile-editor");
    await gotoWithSession(page, token);

    const wsID = await waitForWorkspace(page);

    // Create a page
    const client = createClient(request, token);
    const pageData = await client.ws(wsID).createPage("0", {
      title: "Mobile Editor Test",
      content: "Original content",
    });

    await page.reload();
    await waitForWorkspace(page);

    // Navigate to page
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await hamburgerButton.click();
    await page.locator(`[data-testid="sidebar-node-${pageData.id}"]`).click();

    // Wait for the page content to fully load (title should show the original value)
    const titleInput = page.locator('input[placeholder*="Title"]');
    await expect(titleInput).toBeVisible({ timeout: 5000 });
    await expect(titleInput).toHaveValue("Mobile Editor Test", { timeout: 5000 });

    // Focus and type in title
    await titleInput.focus();
    await titleInput.fill("Updated Mobile Title");
    await expect(titleInput).toHaveValue("Updated Mobile Title");

    // Focus on content (switch to markdown mode for reliable interaction)
    await fillEditorContent(page, "Updated mobile content");

    // Poll API until both title and content are saved
    await expect(async () => {
      const getResponse = await request.get(`/api/mddb/v1/workspaces/${wsID}/nodes/${pageData.id}/page`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      const savedData = await getResponse.json();
      expect(savedData.title).toBe("Updated Mobile Title");
      expect(savedData.content.trim()).toBe("Updated mobile content");
    }).toPass({ timeout: 8000 });
  });
});

test.describe("Mobile UI - Touch Interactions", () => {
  // Enable touch support for this test suite
  test.use({ hasTouch: true });

  test("tap on sidebar node navigates correctly", async ({ page, request }) => {
    const { token } = await registerUser(request, "mobile-tap");
    await gotoWithSession(page, token);

    const wsID = await waitForWorkspace(page);

    // Create multiple pages
    const page1Response = await request.post(`/api/mddb/v1/workspaces/${wsID}/nodes/0/page/create`, {
      headers: { Authorization: `Bearer ${token}` },
      data: { title: "Tap Page 1", content: "Tap content 1" },
    });
    const page1Data = await page1Response.json();

    const page2Response = await request.post(`/api/mddb/v1/workspaces/${wsID}/nodes/0/page/create`, {
      headers: { Authorization: `Bearer ${token}` },
      data: { title: "Tap Page 2", content: "Tap content 2" },
    });
    const page2Data = await page2Response.json();

    await page.reload();
    await waitForWorkspace(page);

    // Open sidebar
    const hamburgerButton = page.locator('button[aria-label="Toggle menu"], [class*="hamburger"]');
    await hamburgerButton.click();

    // Tap on first page
    await page.locator(`[data-testid="sidebar-node-${page1Data.id}"]`).tap();
    await expect(page.getByText("Tap content 1", { exact: true })).toBeVisible({ timeout: 5000 });

    // Open sidebar again
    await hamburgerButton.click();

    // Tap on second page
    await page.locator(`[data-testid="sidebar-node-${page2Data.id}"]`).tap();
    await expect(page.getByText("Tap content 2", { exact: true })).toBeVisible({ timeout: 5000 });
  });
});
