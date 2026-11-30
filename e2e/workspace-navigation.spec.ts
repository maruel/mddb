// End-to-end keyboard navigation coverage for the workspace sidebar tree.

import { createClient, expect, waitForWorkspace, registerUser, test, gotoWithSession } from "./helpers";

test.describe("Workspace tree navigation", () => {
  test("activates tree items and moves a page with the keyboard context-menu workflow", async ({ page, request }) => {
    const { token } = await registerUser(request, "keyboard-tree");
    await gotoWithSession(page, token);
    const workspaceId = await waitForWorkspace(page);
    const client = createClient(request, token);
    const source = await client.ws(workspaceId).createPage("0", {
      title: "A keyboard source",
      content: "Keyboard source content",
    });
    const target = await client.ws(workspaceId).createPage("0", {
      title: "B keyboard target",
      content: "Keyboard target content",
    });

    await page.reload();
    const tree = page.getByRole("tree", { name: "Workspace pages" });
    await expect(tree).toBeVisible({ timeout: 10000 });
    const sourceItem = tree.getByRole("treeitem", { name: "A keyboard source" });
    const targetItem = tree.getByRole("treeitem", { name: "B keyboard target" });
    await expect(sourceItem).toHaveAttribute("aria-level", "1");

    const activeTreeItem = tree.locator('[role="treeitem"][tabindex="0"]');
    await expect(activeTreeItem).toHaveCount(1);
    for (let attempt = 0; attempt < 20; attempt += 1) {
      await page.keyboard.press("Tab");
      if (await activeTreeItem.evaluate((item) => document.activeElement === item)) break;
    }
    await expect(activeTreeItem).toBeFocused();
    // First-login provisioning may select the new source page before this test tabs into the tree.
    if (await sourceItem.evaluate((item) => document.activeElement === item)) {
      await page.keyboard.press("ArrowDown");
      await expect(targetItem).toBeFocused();
      await page.keyboard.press("ArrowUp");
    } else {
      await page.keyboard.press("ArrowDown");
    }
    await expect(sourceItem).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(tree.locator('[role="treeitem"]:focus')).toHaveCount(0);
    await page.keyboard.press("Shift+Tab");
    await expect(sourceItem).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.getByText("Keyboard source content", { exact: true })).toBeVisible({ timeout: 5000 });
    await expect(sourceItem).toHaveAttribute("aria-current", "page");

    await page.keyboard.press("Shift+F10");
    await expect(page.getByRole("menu")).toBeVisible({ timeout: 3000 });
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(sourceItem).toBeFocused();

    await page.keyboard.press("ArrowDown");
    await expect(targetItem).toBeFocused();
    await page.keyboard.press("Control+V");

    const targetNode = page.locator(`[data-testid="sidebar-node-${target.id}"]`);
    await expect(targetNode.locator(`[data-testid="sidebar-node-${source.id}"]`)).toBeVisible({ timeout: 5000 });
    await expect(sourceItem).toBeFocused();
    const breadcrumbs = page.getByRole("navigation", { name: "Breadcrumbs" });
    await expect(breadcrumbs).toContainText("B keyboard target");
    await expect(breadcrumbs).toContainText("A keyboard source");

    await page.keyboard.press("Shift+F10");
    await expect(page.getByRole("menu")).toBeVisible({ timeout: 3000 });
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");

    await expect(tree.locator(`[data-node-id="${source.id}"]`)).toBeFocused({ timeout: 5000 });
    await expect(targetNode.locator(`[data-testid="sidebar-node-${source.id}"]`)).not.toBeVisible();
  });

  test("keeps a Tab stop when another client deletes the focused page", async ({ page, request }) => {
    const { token } = await registerUser(request, "tree-tab-stop");
    await gotoWithSession(page, token);
    const workspaceId = await waitForWorkspace(page);
    const ws = createClient(request, token).ws(workspaceId);
    const selected = await ws.createPage("0", { title: "A selected", content: "Selected content" });
    const focused = await ws.createPage("0", { title: "B focused", content: "Focused content" });

    await page.reload();
    const tree = page.getByRole("tree", { name: "Workspace pages" });
    const selectedItem = tree.locator(`[data-node-id="${selected.id}"]`);
    const focusedItem = tree.locator(`[data-node-id="${focused.id}"]`);
    await selectedItem.click({ timeout: 15000 });
    await expect(page.getByText("Selected content", { exact: true })).toBeVisible({ timeout: 5000 });
    await page.keyboard.press("ArrowDown");
    await expect(focusedItem).toBeFocused();
    await expect(focusedItem).toHaveAttribute("tabindex", "0");

    await ws.deletePage(focused.id);
    await expect(focusedItem).toHaveCount(0, { timeout: 5000 });

    await expect(tree.locator('[role="treeitem"][tabindex="0"]')).toHaveCount(1);
    await expect(selectedItem).toHaveAttribute("tabindex", "0");
  });
});
