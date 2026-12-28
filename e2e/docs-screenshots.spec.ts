// Paired light and dark documentation scenes captured from the same rendered app state.

import { randomUUID } from "node:crypto";
import type { APIRequestContext, Page } from "@playwright/test";
import type { VoiceChoicesResp } from "@gomodedev/gomode/sdk/voicegateway/v3/types.gen.ts";
import { test, expect, createClient, gotoWithSession, waitForAnimations, waitForWorkspace } from "./helpers";
import type { APIClient } from "../sdk/mddb/ts/v1/api.gen";
import { nodeUrl } from "../frontend/src/utils/urls";
import { fakeBrowserSpeech, scriptTextGateway, type VoiceTurn } from "@gomodedev/gomode/web/VoicePlaywright";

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

const NOW = new Date("2026-03-02T09:30:00Z");

const ROADMAP_PROPERTIES = [
  { name: "Feature", type: "text" as const },
  {
    name: "Status",
    type: "select" as const,
    options: [
      { id: "planned", name: "Planned" },
      { id: "in_progress", name: "In progress" },
      { id: "shipped", name: "Shipped" },
    ],
  },
  {
    name: "Area",
    type: "multi_select" as const,
    options: [
      { id: "editor", name: "Editor" },
      { id: "sync", name: "Sync" },
      { id: "tables", name: "Tables" },
      { id: "voice", name: "Voice" },
    ],
  },
  { name: "Target", type: "date" as const },
  { name: "Estimate", type: "number" as const },
  { name: "Reviewed", type: "checkbox" as const },
];

const ROADMAP_RECORDS = [
  ["Offline editing", "in_progress", "editor,sync", "2026-04-15", 8, "true"],
  ["Board view swimlanes", "planned", "tables", "2026-05-01", 5, "false"],
  ["Git push on save", "shipped", "sync", "2026-02-10", 3, "true"],
  ["Voice page summaries", "in_progress", "voice", "2026-04-30", 13, "false"],
  ["Formula columns", "planned", "tables", "2026-06-12", 8, "false"],
  ["Markdown import", "shipped", "editor", "2026-01-20", 2, "true"],
  ["Shared templates", "planned", "editor,tables", "2026-06-30", 5, "false"],
] as const;

function launchPlan(roadmapLink: string): string {
  return `## Goals

Ship the spring release to every workspace by **April 30**. Each team owns one milestone and tracks it in the
[Roadmap](${roadmapLink}).

## Milestones

1. Freeze the editor and table features.
2. Run the beta with three partner teams.
3. Publish the release notes and the migration guide.

## Checklist

- [x] Draft the announcement
- [x] Review the accessibility of new dialogs
- [ ] Record the product walkthrough
- [ ] Update the help center

> Every page is a Markdown file in a Git repository, so the plan keeps its full history.

\`\`\`bash
git clone https://github.com/acme/handbook.git
\`\`\`
`;
}

interface DemoWorkspace {
  client: APIClient;
  workspaceId: string;
  launchPlanId: string;
  roadmapId: string;
  tableViewId: string;
  boardViewId: string;
}

// Each scene owns an account with a fixed display name. A scene that shows the email passes a fixed one; the
// default is unique so that scenes sharing a server never collide.
async function openDemoWorkspace(
  page: Page,
  request: APIRequestContext,
  email = `alex.morgan-${randomUUID()}@example.com`,
): Promise<DemoWorkspace> {
  const auth = await createClient(request).register({
    email,
    password: "demo-password-1",
    name: "Alex Morgan",
  });
  const client = createClient(request, auth.token);
  await client.updateUserSettings({ settings: { theme: "system", language: "en" } });
  await page.clock.setFixedTime(NOW);
  // Model an already dismissed installation offer; it has its own foreground journey.
  await page.addInitScript(() => localStorage.setItem("mddb_pwa_dismissed", "2026-03-01T00:00:00.000Z"));
  // Remote web fonts would make pixels depend on the network; the installed Noto Color Emoji renders icons.
  await page.route(/^https:\/\/fonts\.(googleapis|gstatic)\.com\//, (route) => route.abort());
  await gotoWithSession(page, auth.token);
  const workspaceId = await waitForWorkspace(page);
  const me = await client.getMe();
  await client.org(me.organization_id!).updateOrganization({ name: "Acme" });
  const ws = client.ws(workspaceId);
  await ws.updateWorkspace({ name: "Product team" });

  // Create nodes serially: the sidebar lists siblings in creation order.
  const createPage = async (parent: string, title: string, icon: string, content: string) => {
    const created = await ws.createPage(parent, { title, content });
    await ws.updatePageFrontmatter(created.id, { icon, cover: "" });
    return created.id;
  };
  const handbook = await createPage("0", "Team handbook", "📘", "How the product team plans, ships, and reviews work.");
  await createPage(handbook, "Onboarding", "👋", "Accounts, tools, and the first week.");
  await createPage(handbook, "Meeting rituals", "🗓️", "Weekly planning, demos, and retrospectives.");
  const roadmap = await ws.createTable("0", { title: "Roadmap", properties: [...ROADMAP_PROPERTIES] });
  for (const [feature, status, area, target, estimate, reviewed] of ROADMAP_RECORDS) {
    await ws.createRecord(roadmap.id, {
      data: { Feature: feature, Status: status, Area: area, Target: target, Estimate: estimate, Reviewed: reviewed },
    });
  }
  // The first saved view replaces the implicit one, so save both.
  const table = await ws.createView(roadmap.id, { name: "All features", type: "table" });
  const board = await ws.createView(roadmap.id, { name: "By status", type: "board" });
  const launchPlanId = await createPage(
    "0",
    "Spring launch plan",
    "🚀",
    launchPlan(nodeUrl(workspaceId, "Product team", roadmap.id, "Roadmap")),
  );
  await createPage("0", "Meeting notes", "📝", "Decisions and follow-ups from each weekly sync.");
  await ws.updateGitRemote({ url: "https://github.com/acme/handbook.git", type: "github", auth_type: "token" });
  return {
    client,
    workspaceId,
    launchPlanId,
    roadmapId: roadmap.id,
    tableViewId: table.view.id,
    boardViewId: board.view.id,
  };
}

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
  const demo = await openDemoWorkspace(page, request);
  await page.goto(nodeUrl(demo.workspaceId, undefined, demo.launchPlanId));
  const editor = page.getByTestId("wysiwyg-editor");
  await expect(editor.getByText("Update the help center")).toBeVisible();
  await expect(editor.getByRole("link", { name: "Roadmap", exact: true })).toBeVisible();
  await settleWorkspace(page);
  await capturePair(page, "document-editor", takeScreenshot);
});

test("roadmap table view", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request);
  await page.goto(`${nodeUrl(demo.workspaceId, undefined, demo.roadmapId)}?view=${demo.tableViewId}`);
  await expect(page.locator("table").getByText("Shared templates")).toBeVisible();
  await settleWorkspace(page);
  await capturePair(page, "table-view", takeScreenshot);
});

test("roadmap board view", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request);
  await page.goto(`${nodeUrl(demo.workspaceId, undefined, demo.roadmapId)}?view=${demo.boardViewId}`);
  await expect(page.getByTestId("board-column")).toHaveCount(3);
  await settleWorkspace(page);
  await capturePair(page, "board-view", takeScreenshot);
});

test("workspace Git sync settings", { tag: "@screenshot" }, async ({ page, request, takeScreenshot }) => {
  const demo = await openDemoWorkspace(page, request);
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
  const demo = await openDemoWorkspace(page, request);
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
    const demo = await openDemoWorkspace(page, request);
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

// Point the Go Mode manifest at this server's voice gateway and offer the scene's models, so the browser voice bar
// appears.
async function enableBrowserVoice(page: Page, baseURL: string, choices: VoiceChoicesResp) {
  await page.route("**/.well-known/gomode.json", async (route) => {
    const response = await route.fetch();
    const manifest = await response.json();
    manifest.webShell.voiceGateway = { url: baseURL };
    await route.fulfill({ response, json: manifest });
  });
  await page.route("**/api/voicegateway/v3/voice/choices", (route) => route.fulfill({ json: choices }));
}

const LIVE_VOICE: VoiceChoicesResp = {
  choices: [{ id: "live", label: "Gemini Live", transports: ["webrtc"] }],
  defaults: [{ transport: "webrtc", id: "live" }],
};

test(
  "document page with the idle voice bar",
  { tag: "@screenshot" },
  async ({ page, request, baseURL, takeScreenshot }) => {
    await enableBrowserVoice(page, baseURL!, LIVE_VOICE);
    const demo = await openDemoWorkspace(page, request);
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
  const demo = await openDemoWorkspace(page, request);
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

// Open checklist items of a page body, in order.
function openTasks(content: string): string[] {
  return [...content.matchAll(/^- \[ \] (.+)$/gm)].map((match) => match[1]!);
}

// Join items the way a spoken reply lists them, lowercasing each sentence-cased item.
function spokenList(items: string[]): string {
  const phrases = items.map((item) => item.charAt(0).toLowerCase() + item.slice(1));
  return phrases.length < 2 ? (phrases[0] ?? "") : `${phrases.slice(0, -1).join(", ")} and ${phrases.at(-1)}`;
}

function readNode(name: string, result: unknown) {
  const node = (result as { node?: unknown }).node as Record<string, unknown> | undefined;
  const { id, title, content, revision } = node ?? {};
  if (
    typeof id !== "string" ||
    typeof title !== "string" ||
    typeof content !== "string" ||
    typeof revision !== "string"
  )
    throw new Error(`${name} returned ${JSON.stringify(result)}`);
  return { id, title, content, revision };
}

const TEXT_VOICE: VoiceChoicesResp = {
  choices: [
    {
      id: "gemma",
      label: "Gemma",
      composable: true,
      transports: ["text"],
      speechModes: [{ input: "client", output: "client" }],
    },
  ],
  defaults: [{ transport: "text", id: "gemma" }],
};

// The user asks what is left on the open plan, then checks an item off by voice. Recognition hears both
// requests; the scripted model calls the session's real mddb tools, words each reply from their results, and the
// open page shows the edit as it lands.
test(
  "live voice session that reads and edits a document",
  { tag: "@screenshot" },
  async ({ page, request, baseURL, takeScreenshot }) => {
    await enableBrowserVoice(page, baseURL!, TEXT_VOICE);
    await fakeBrowserSpeech(page, [
      "What's left on the spring launch checklist?",
      "Mark the product walkthrough as done.",
    ]);
    let plan: ReturnType<typeof readNode> | undefined;
    const status: VoiceTurn = async (_question, tool) => {
      const { nodes } = (await tool("nodes_list", {})) as { nodes?: { id: string; title: string }[] };
      const listed = nodes?.find((node) => /spring launch plan/i.test(node.title));
      if (!listed) throw new Error(`nodes_list has no launch plan: ${JSON.stringify(nodes)}`);
      plan = readNode("node_read", await tool("node_read", { nodeId: listed.id }));
      return `You still need to ${spokenList(openTasks(plan.content))}.`;
    };
    const check: VoiceTurn = async (question, tool) => {
      // The model already read the page this conversation, so it edits that revision.
      if (!plan) throw new Error("The plan was not read");
      const asked = /^Mark (?:the )?(.+) as done\.$/.exec(question)?.[1];
      const task = openTasks(plan.content).find((item) => asked && item.toLowerCase().includes(asked));
      if (!task) throw new Error(`No open task matches ${question}`);
      const updated = readNode(
        "node_update",
        await tool("node_update", {
          nodeId: plan.id,
          expectedRevision: plan.revision,
          title: plan.title,
          content: plan.content.replace(`- [ ] ${task}`, `- [x] ${task}`),
        }),
      );
      return `Done, the ${asked} is checked off. You still need to ${spokenList(openTasks(updated.content))}.`;
    };
    const gateway = await scriptTextGateway(page, [status, check]);
    const demo = await openDemoWorkspace(page, request);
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
