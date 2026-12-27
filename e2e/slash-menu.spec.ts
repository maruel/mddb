// Keeps the slash command menu open across an autosave and closed once dismissed.

import { test, expect, gotoWithSession, createClient } from "./helpers";
import { gate } from "./gomode-fixtures";

test("an autosave that completes while the slash menu is open keeps it open", async ({
  page,
  request,
  sharedWorkspace,
}) => {
  const { token, wsID } = sharedWorkspace;
  const ws = createClient(request, token).ws(wsID);
  const node = await ws.createPage("0", { title: "Slash during save", content: "Intro" });
  await gotoWithSession(page, token, `/w/@${wsID}/@${node.id}`);
  const editor = page.locator('[data-testid="wysiwyg-editor"] .ProseMirror');
  await expect(editor).toHaveText("Intro");
  const saveStarted = gate(),
    releaseSave = gate();
  await page.route(`**/nodes/${node.id}/page`, async (route) => {
    saveStarted.resolve();
    await releaseSave.promise;
    await route.continue();
  });
  await editor.click();
  await page.keyboard.press("End");
  await page.keyboard.press("Enter");
  await page.keyboard.type("/");
  const menu = page.getByTestId("slash-command-menu");
  await expect(menu).toBeVisible();
  // The autosave carries the "/" that opened the menu.
  await saveStarted.promise;
  const saved = page.waitForResponse((response) => response.url().endsWith(`/nodes/${node.id}/page`));
  releaseSave.resolve();
  await saved;
  await expect(page.getByRole("status").filter({ hasText: "Saved" })).toBeVisible();
  await expect(menu).toBeVisible();
  await page.keyboard.type("head");
  await expect(menu.locator('[class*="slashMenuItem"]')).toHaveCount(3);
  await page.keyboard.press("Enter");
  await expect(editor.locator("h1")).toBeVisible();
});

test("a dismissed slash command stays closed when the cursor returns to it", async ({
  page,
  request,
  sharedWorkspace,
}) => {
  const { token, wsID } = sharedWorkspace;
  const ws = createClient(request, token).ws(wsID);
  const node = await ws.createPage("0", { title: "Dismissed slash", content: "" });
  await gotoWithSession(page, token, `/w/@${wsID}/@${node.id}`);
  const editor = page.locator('[data-testid="wysiwyg-editor"] .ProseMirror');
  await expect(editor).toBeVisible();
  const creations: string[] = [];
  page.on("request", (call) => {
    if (call.url().endsWith("/page/create")) creations.push(call.url());
  });
  await editor.click();
  await page.keyboard.type("/pag");
  const menu = page.getByTestId("slash-command-menu");
  await expect(menu.getByText("Subpage")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(menu).toBeHidden();
  await page.getByRole("textbox", { name: "Title", exact: true }).click();
  await editor.locator("p", { hasText: "/pag" }).click();
  await page.keyboard.press("Home");
  await page.keyboard.press("End");
  await expect(menu).toBeHidden();
  // Enter starts a new line instead of choosing the Subpage command.
  await page.keyboard.press("Enter");
  await page.keyboard.type("Next");
  await expect(editor.locator("p")).toHaveText(["/pag", "Next"]);
  await expect(menu).toBeHidden();
  expect(creations).toEqual([]);
});
