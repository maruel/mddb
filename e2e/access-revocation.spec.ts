// Verifies that organization removal, role downgrades and revoked logins reach an open page without a reload.

import type { Page } from "@playwright/test";
import { test, expect, registerUser, createClient, gotoWithSession, waitForWorkspace } from "./helpers";

// An owner's workspace page, open in the browser of a member who edits it.
async function openSharedPage(page: Page, request: Parameters<typeof createClient>[0]) {
  const owner = await registerUser(request, "revocation-owner");
  const ownerClient = createClient(request, owner.token);
  const org = await ownerClient.createOrganization({ name: "Revocation" });
  const ws = await ownerClient.org(org.id).createWorkspace({ name: "Shared" });
  const member = await registerUser(request, "revocation-member");
  const memberClient = createClient(request, member.token);
  const me = await memberClient.getMe();
  await ownerClient.org(org.id).updateOrgMemberRole({ user_id: me.id, role: "org:member" });
  await ownerClient.ws(ws.id).updateWSMemberRole({ user_id: me.id, role: "ws:editor" });
  const ownerWs = ownerClient.ws(ws.id);
  const node = await ownerWs.createPage("0", { title: "Shared page", content: "Before" });

  await gotoWithSession(page, member.token, `/w/@${ws.id}/${node.id}`);
  expect(await waitForWorkspace(page)).toBe(ws.id);
  const editor = page.getByTestId("wysiwyg-editor").locator(".ProseMirror");
  await expect(editor).toContainText("Before");
  await expect(page.getByTestId("connection-status")).toHaveText("Connected");
  // A reload or navigation to a new document drops this marker.
  await page.evaluate(() => Object.assign(window, { revocationDocument: true }));
  const edit = async (content: string) =>
    ownerWs.updatePage(node.id, {
      expected_revision: (await ownerWs.getNode(node.id)).revision ?? "",
      title: "Shared page",
      content,
    });
  return { org, ws, me, member, memberClient, ownerClient, editor, edit };
}

async function expectSameDocument(page: Page) {
  expect(await page.evaluate(() => "revocationDocument" in window)).toBe(true);
}

test.describe("Access revocation", () => {
  test("organization removal leaves the workspace without a reload", async ({ page, request }) => {
    const shared = await openSharedPage(page, request);
    await shared.ownerClient.org(shared.org.id).removeOrgMember({ user_id: shared.me.id });
    // The next workspace event is the delivery that ends the stream.
    await shared.edit("After removal");
    await expect(page).not.toHaveURL(new RegExp(shared.ws.id), { timeout: 10000 });
    await expectSameDocument(page);
  });

  test("a downgraded editor keeps reading live edits under the new role", async ({ page, request }) => {
    const shared = await openSharedPage(page, request);
    await shared.ownerClient.ws(shared.ws.id).updateWSMemberRole({ user_id: shared.me.id, role: "ws:viewer" });
    const identity = page.waitForResponse((r) => r.url().endsWith("/api/v1/auth/me") && r.ok());
    const reconnected = page.waitForRequest((r) => r.url().includes(`/api/v1/workspaces/${shared.ws.id}/events`));
    await shared.edit("Edited before the stream noticed");
    expect(((await (await identity).json()) as { workspace_role?: string }).workspace_role).toBe("ws:viewer");
    await reconnected;
    await expect(page.getByTestId("connection-status")).toHaveText("Connected");
    await shared.edit("Visible to the viewer");
    await expect(shared.editor).toContainText("Visible to the viewer");
    await expect(page).toHaveURL(new RegExp(shared.ws.id));
    await expectSameDocument(page);
  });

  test("revoking the login signs the page out at once", async ({ page, request }) => {
    const shared = await openSharedPage(page, request);
    const browserSession = (await shared.memberClient.getMe()).session_id;
    const other = await createClient(request).login({ email: shared.member.email, password: "testpassword123" });
    await createClient(request, other.token).revokeSession({ session_id: browserSession ?? "" });
    await expect(page).toHaveURL(/\/login/, { timeout: 10000 });
    await expect(shared.editor).toHaveCount(0);
    await expectSameDocument(page);
  });
});
