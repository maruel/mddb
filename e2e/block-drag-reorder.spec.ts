// E2E tests for block drag-and-drop reordering functionality.
// Tests use synthetic drag events via dispatchEvent since Playwright's native drag
// methods (dragTo, mouse.down/move/up) do not reliably trigger the browser's native
// drag events needed for ProseMirror's drag-and-drop system.

import type { JSHandle, Locator, Page } from "@playwright/test";
import { test, expect, registerUser, waitForWorkspace, createClient, gotoWithSession } from "./helpers";

// Helper to setup editor with test content
async function setupEditorWithBlocks(page: Page, request: Parameters<typeof registerUser>[0]) {
  const { token } = await registerUser(request, "block-dnd");
  await gotoWithSession(page, token);

  const wsId = await waitForWorkspace(page);

  // Create test page with simple blocks for drag testing
  const markdownContent = `First paragraph

Second paragraph

Third paragraph`;

  const client = createClient(request, token);
  const pageResp = await client.ws(wsId).createPage("0", {
    title: "Drag Test",
    content: markdownContent,
  });

  await page.reload();
  await waitForWorkspace(page);
  await page.locator(`[data-testid="sidebar-node-${pageResp.id}"]`).click();
  await expect(page.locator('[data-testid="wysiwyg-editor"]')).toBeVisible({ timeout: 5000 });

  const prosemirror = page.locator('[data-testid="wysiwyg-editor"] .ProseMirror');
  await expect(prosemirror).toBeVisible({ timeout: 5000 });

  return { prosemirror, wsId, nodeId: pageResp.id, token };
}

const dropIndicator = (page: Page) =>
  page.getByTestId("wysiwyg-editor").locator("..").locator('[role="presentation"][aria-hidden="true"]');

// Start dragging a block and hold it over the lower or upper part of another
// one, until the editor shows where it would land.
async function dragBlockOver(
  prosemirror: Locator,
  sourceIndex: number,
  targetIndex: number,
  half: "upper" | "lower",
): Promise<JSHandle<DataTransfer>> {
  const dataTransfer = await prosemirror.evaluateHandle(
    (editor, [from, to, fraction]) => {
      const handle = editor.querySelectorAll('[data-testid="row-handle"]')[from];
      const target = editor.querySelectorAll(".block-row")[to];
      if (!handle || !target) throw new Error("Invalid block indices");
      const init = { bubbles: true, cancelable: true, dataTransfer: new DataTransfer() };
      handle.dispatchEvent(new DragEvent("dragstart", init));
      const rect = target.getBoundingClientRect();
      editor.dispatchEvent(
        new DragEvent("dragover", {
          ...init,
          clientX: rect.left + rect.width / 2,
          clientY: rect.top + rect.height * fraction,
        }),
      );
      return init.dataTransfer;
    },
    [sourceIndex, targetIndex, half === "lower" ? 0.75 : 0.25] as const,
  );
  await expect(dropIndicator(prosemirror.page())).toBeVisible();
  return dataTransfer;
}

async function dropBlock(prosemirror: Locator, dataTransfer: JSHandle<DataTransfer>) {
  await prosemirror.dispatchEvent("drop", { dataTransfer });
  await prosemirror.dispatchEvent("dragend", { dataTransfer });
  await expect(dropIndicator(prosemirror.page())).toHaveCount(0);
}

test.describe("Block drag and drop reordering", () => {
  for (const { name, source, target, half, order } of [
    {
      name: "first block to after third block",
      source: 0,
      target: 2,
      half: "lower",
      order: ["Second", "Third", "First"],
    },
    {
      name: "third block to before first block",
      source: 2,
      target: 0,
      half: "upper",
      order: ["Third", "First", "Second"],
    },
    { name: "middle block to end", source: 1, target: 2, half: "lower", order: ["First", "Third", "Second"] },
    { name: "middle block to beginning", source: 1, target: 0, half: "upper", order: ["Second", "First", "Third"] },
  ] as const) {
    test(`drag ${name}`, async ({ page, request }) => {
      const { prosemirror } = await setupEditorWithBlocks(page, request);
      const blocks = prosemirror.locator(".block-row");
      await expect(blocks).toHaveText(["First paragraph", "Second paragraph", "Third paragraph"]);

      await dropBlock(prosemirror, await dragBlockOver(prosemirror, source, target, half));

      await expect(blocks).toHaveText(order.map((word) => `${word} paragraph`));
    });
  }

  test("hovering a block reveals its drag handle", async ({ page, request }) => {
    const { prosemirror } = await setupEditorWithBlocks(page, request);
    const block = prosemirror.locator(".block-row").first();
    await block.hover();
    await expect(block.getByTestId("row-handle")).toBeVisible();
  });

  test("drop indicator appears during drag and hides when the drag is abandoned", async ({ page, request }) => {
    const { prosemirror } = await setupEditorWithBlocks(page, request);
    const blocks = prosemirror.locator(".block-row");
    await expect(blocks).toHaveCount(3);

    const dataTransfer = await dragBlockOver(prosemirror, 0, 2, "lower");
    await expect(dropIndicator(page)).toHaveCSS("top", /^\d+(\.\d+)?px$/);
    await prosemirror.dispatchEvent("dragend", { dataTransfer });

    await expect(dropIndicator(page)).toHaveCount(0);
    await expect(blocks).toHaveText(["First paragraph", "Second paragraph", "Third paragraph"]);
  });
});
