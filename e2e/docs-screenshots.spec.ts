// Paired light and dark documentation scenes captured from the same rendered app state.

import type { Page } from "@playwright/test";
import type { VoiceChoicesResp } from "@gomodedev/gomode/sdk/voicegateway/v3/types.gen.ts";
import {
  CHECKLIST_REQUESTS,
  checklistTurns,
  enableBrowserVoice,
  NOW,
  openDemoWorkspace,
  TEXT_VOICE,
  uniqueEmail,
} from "./demo-workspace";
import { test, expect, createClient, waitForAnimations } from "./helpers";
import { nodeUrl } from "../frontend/src/utils/urls";
import { fakeBrowserSpeech, scriptTextGateway } from "@gomodedev/gomode/web/VoicePlaywright";

// Fixed viewport, scheme, locale, timezone, and clock keep every pixel repeatable. Partial raster repaints
// only invalidated tile regions, which makes antialiased rounded edges depend on paint history.
test.use({
  viewport: { width: 1280, height: 800 },
  deviceScaleFactor: 1,
  colorScheme: "light",
  locale: "en-US",
  timezoneId: "UTC",
  launchOptions: { args: ["--disable-partial-raster"] },
});

// Wait for the live connection, then park the pointer and focus where they draw no hover or focus state.
async function settleWorkspace(page: Page) {
  await expect(page.getByRole("banner").getByRole("status")).toHaveText("Connected");
  await settle(page);
}

// Park the pointer and focus where they draw no hover or focus state, then wait for every transition to end.
async function settle(page: Page) {
  await page.mouse.move(1279, 799);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await waitForAnimations(page);
}

// Switch the browser preference on the same page so both captures share the viewport and fixture.
async function capturePair(page: Page, name: string, takeScreenshot: (name: string) => Promise<void>) {
  const root = page.locator("html");
  await expect(root).toHaveCSS("color-scheme", "light");
  await takeScreenshot(`${name}-light`);
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(root).toHaveCSS("color-scheme", "dark");
  await takeScreenshot(`${name}-dark`);
}

test("document page in the editor", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
  const editor = page.getByTestId("wysiwyg-editor");
  await expect(editor.getByText("Update the help center")).toBeVisible();
  await expect(editor.getByRole("link", { name: "Roadmap", exact: true })).toBeVisible();
  await settleWorkspace(page);
  await capturePair(page, "document-editor", takeScreenshot);
});

test("roadmap table view", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await page.goto(`${nodeUrl(demo.workspaceId, undefined, demo.roadmapId)}?view=${demo.tableViewId}`);
  await expect(page.locator("table").getByText("Shared templates")).toBeVisible();
  await settleWorkspace(page);
  await capturePair(page, "table-view", takeScreenshot);
});

test("roadmap board view", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await page.goto(`${nodeUrl(demo.workspaceId, undefined, demo.roadmapId)}?view=${demo.boardViewId}`);
  await expect(page.getByTestId("board-column")).toHaveCount(3);
  await settleWorkspace(page);
  await capturePair(page, "board-view", takeScreenshot);
});

test("workspace Git sync settings", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await page.goto(`/settings/workspace/${demo.workspaceId}`);
  const gitTab = page.getByRole("button", { name: "Git Sync", exact: true });
  await gitTab.click();
  await expect(gitTab).toHaveAttribute("aria-current", "true");
  await settle(page);
  await capturePair(page, "settings-git-sync", takeScreenshot);
});

test("workspace members with a guest", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  // The member table shows emails, so this scene's accounts use fixed ones; each run starts a fresh server.
  const demo = await openDemoWorkspace(page, request, "alex.morgan@example.com");
  const org = demo.client.org((await demo.client.getMe()).organization_id!);
  const ws = demo.client.ws(demo.workspaceId);
  const join = async (name: string, email: string) => {
    const auth = await createClient(request).register({ email, password: "demo-password-1", name });
    return createClient(request, auth.token);
  };
  // Join serially: the table lists members in the order they joined.
  const member = await join("Jordan Lee", "jordan.lee@example.com");
  const orgInvitation = await org.createOrgInvitation({ email: "", role: "org:member" });
  await member.acceptOrgInvitation({ token: new URL(orgInvitation.invite_url).searchParams.get("token")! });
  const memberInvitation = await ws.createWSInvitation({ email: "", role: "ws:editor" });
  await member.acceptWSInvitation({ token: new URL(memberInvitation.invite_url).searchParams.get("token")! });
  // An outsider who accepts a workspace invitation joins the organization as a guest.
  const guest = await join("Sam Rivera", "sam.rivera@partner.example");
  const guestInvitation = await ws.createWSInvitation({ email: "", role: "ws:viewer" });
  await guest.acceptWSInvitation({ token: new URL(guestInvitation.invite_url).searchParams.get("token")! });

  await page.goto(`/settings/workspace/${demo.workspaceId}`);
  const guestRow = page.getByRole("row").filter({ hasText: "sam.rivera@partner.example" });
  await expect(guestRow.getByText("Guest", { exact: true })).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: "jordan.lee@example.com" })).toBeVisible();
  await settle(page);
  await capturePair(page, "settings-members", takeScreenshot);
});

// The server refuses every workspace switch with a fixed request ID, as when an administrator removed the member
// from the target workspace, so the Details text repeats across runs.
async function refuseWorkspaceSwitch(page: Page) {
  await page.route("**/api/mddb/v1/auth/switch-workspace", (route) =>
    route.fulfill({
      status: 403,
      headers: { "X-Request-ID": "d5r8kq2m4x7c0" },
      json: { error: { code: "FORBIDDEN", message: "User is not a member of this workspace" } },
    }),
  );
}

test("refused switch to a created workspace", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await refuseWorkspaceSwitch(page);
  await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
  await expect(page.getByTestId("wysiwyg-editor").getByText("Update the help center")).toBeVisible();
  await page.getByTestId("create-workspace-button").click();
  const dialog = page.getByRole("dialog", { name: "Create Workspace", exact: true });
  await dialog.getByRole("textbox").fill("Design team");
  await dialog.getByRole("button", { name: "Create", exact: true }).click();
  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Could not switch workspace.");
  await alert.getByText("Details", { exact: true }).click();
  await expect(alert.getByText("Request ID: d5r8kq2m4x7c0")).toBeVisible();
  await settleWorkspace(page);
  await capturePair(page, "workspace-switch-refused", takeScreenshot);
});

test(
  "failure notice for a refused workspace switch",
  { tag: "@screenshot" },
  async ({ page, request, takeScreenshot }) => {
    const demo = await openDemoWorkspace(page, request, uniqueEmail());
    const org = demo.client.org((await demo.client.getMe()).organization_id!);
    await org.createWorkspace({ name: "Design team" });
    await refuseWorkspaceSwitch(page);
    // Reload so the sidebar lists the new workspace.
    await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
    await expect(page.getByTestId("wysiwyg-editor").getByText("Update the help center")).toBeVisible();
    await page.getByRole("button", { name: "Other workspaces", exact: true }).click();
    await page.getByRole("button", { name: "Design team", exact: true }).click();
    const feedback = page.getByTestId("workspace-feedback");
    await expect(feedback).toContainText("Could not switch workspace.");
    await feedback.getByText("Details", { exact: true }).click();
    await expect(feedback.getByText("Request ID: d5r8kq2m4x7c0")).toBeVisible();
    await settleWorkspace(page);
    await capturePair(page, "workspace-feedback", takeScreenshot);
  },
);

test("device sign-in with a QR code", { tag: "@screenshot" }, async ({ page, takeScreenshot }) => {
  await page.clock.setFixedTime(NOW);
  await page.addInitScript(() => localStorage.setItem("mddb_pwa_dismissed", "2026-03-01T00:00:00.000Z"));
  await page.route(/^https:\/\/fonts\.(googleapis|gstatic)\.com\//, (route) => route.abort());
  // A fixed code repeats the QR code across runs; the interval outlasts the scene, so it never polls.
  await page.route("**/api/devicelogin/v1/start", (route) =>
    route.fulfill({
      json: {
        request_id: "docs-screenshot",
        device_code: "docs-screenshot-device-code",
        user_code: "BKTR-7MQX-4HWP",
        verification_uri: "https://mddb.example.com/device",
        verification_uri_complete: "https://mddb.example.com/device?user_code=BKTR-7MQX-4HWP",
        expires_in: 600,
        interval: 600,
      },
    }),
  );
  await page.goto("/login");
  await page.getByRole("link", { name: "Sign in with another device", exact: true }).click();
  await expect(page.getByText("BKTR-7MQX-4HWP", { exact: true })).toBeVisible();
  await expect(page.getByText("Expires in 10:00", { exact: true })).toBeVisible();
  await settle(page);
  await capturePair(page, "device-sign-in", takeScreenshot);
});

const LIVE_VOICE: VoiceChoicesResp = {
  choices: [{ id: "live", label: "Gemini Live", transports: ["webrtc"] }],
  defaults: [{ transport: "webrtc", id: "live" }],
};

test(
  "document page with the idle voice bar",
  { tag: "@screenshot" },
  async ({ page, request, baseURL, takeScreenshot }) => {
    await enableBrowserVoice(page, baseURL!, LIVE_VOICE);
    const demo = await openDemoWorkspace(page, request, uniqueEmail());
    await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
    await expect(page.getByTestId("wysiwyg-editor").getByText("Update the help center")).toBeVisible();
    await expect(
      page.getByTestId("voice-overlay").getByRole("button", { name: "Voice settings", exact: true }),
    ).toBeVisible();
    await settleWorkspace(page);
    await capturePair(page, "document-editor-voice", takeScreenshot);
  },
);

test("voice settings over a document", { tag: "@screenshot" }, async ({ page, request, baseURL, takeScreenshot }) => {
  await enableBrowserVoice(page, baseURL!, LIVE_VOICE);
  const demo = await openDemoWorkspace(page, request, uniqueEmail());
  await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
  await expect(page.getByTestId("wysiwyg-editor").getByText("Update the help center")).toBeVisible();
  await expect(page.getByTestId("voice-overlay")).toBeVisible();
  await page.getByRole("button", { name: "Voice settings", exact: true }).click();
  await expect(
    page.getByRole("radiogroup", { name: "Model", exact: true }).locator('input[value="live"]'),
  ).toBeChecked();
  await settleWorkspace(page);
  await capturePair(page, "voice-settings", takeScreenshot);
});

// The user asks what is left on the open plan, then checks an item off by voice. Recognition hears both
// requests; the scripted model calls the session's real mddb tools, words each reply from their results, and the
// open page shows the edit as it lands.
test(
  "live voice session that reads and edits a document",
  { tag: "@screenshot" },
  async ({ page, request, baseURL, takeScreenshot }) => {
    await enableBrowserVoice(page, baseURL!, TEXT_VOICE);
    await fakeBrowserSpeech(page, CHECKLIST_REQUESTS);
    const gateway = await scriptTextGateway(page, checklistTurns());
    const demo = await openDemoWorkspace(page, request, uniqueEmail());
    await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
    const editor = page.getByTestId("wysiwyg-editor");
    const walkthrough = editor.locator('.block-row[data-type="task"]', { hasText: "Record the product walkthrough" });
    await expect(walkthrough).toHaveAttribute("data-checked", "false");
    const overlay = page.getByTestId("voice-overlay");
    await overlay.getByRole("button", { name: "Connect voice assistant", exact: true }).click();
    const tools = (await gateway.setup).tools.map((tool) => tool.name);
    for (const name of ["nodes_list", "node_read", "node_update"]) expect(tools).toContain(name);
    const turns = await gateway.played;
    // The edit reaches the open page live, without a reload.
    await expect(walkthrough).toHaveAttribute("data-checked", "true");
    const helpCenter = editor.locator('.block-row[data-type="task"]', { hasText: "Update the help center" });
    await expect(helpCenter).toHaveAttribute("data-checked", "false");
    const transcript = overlay.getByRole("region", { name: "Transcript", exact: true });
    for (const turn of turns) {
      await expect(transcript).toContainText(`You: ${turn.question}`);
      await expect(transcript).toContainText(`Assistant: ${turn.answer}`);
    }
    // Speech output has ended and recognition listens for the next request.
    await expect(overlay.getByRole("status", { name: "Voice activity", exact: true })).toContainText("Listening…");
    // The transcript panel shortens the page; bring the whole checklist above it.
    await helpCenter.scrollIntoViewIfNeeded();
    await settleWorkspace(page);
    await capturePair(page, "document-voice-session", takeScreenshot);
  },
);
