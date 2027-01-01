// The sample workspace behind the documentation captures and the product tour, with its scripted voice session.

import { randomUUID } from "node:crypto";
import type { APIRequestContext, Page } from "@playwright/test";
import type { VoiceChoicesResp } from "@gomodedev/gomode/sdk/voicegateway/v3/types.gen.ts";
import type { VoiceTurn } from "@gomodedev/gomode/web/VoicePlaywright";
import type { APIClient } from "../sdk/mddb/ts/v1/api.gen";
import { nodeUrl } from "../frontend/src/utils/urls";
import { createClient, gotoWithSession, waitForWorkspace } from "./helpers";

export const NOW = new Date("2026-03-02T09:30:00Z");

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

export interface DemoWorkspace {
  client: APIClient;
  workspaceId: string;
  launchPlanId: string;
  roadmapId: string;
  tableViewId: string;
  boardViewId: string;
}

/** An email for a scene that never shows it; scenes that share a server must not collide. */
export function uniqueEmail(): string {
  return `alex.morgan-${randomUUID()}@example.com`;
}

/** Opens a new account's sample workspace. Each scene owns an account with a fixed display name. */
export async function openDemoWorkspace(page: Page, request: APIRequestContext, email: string): Promise<DemoWorkspace> {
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

// Point the Go Mode manifest at this server's voice gateway and offer the scene's models, so the browser voice bar
// appears.
export async function enableBrowserVoice(page: Page, baseURL: string, choices: VoiceChoicesResp) {
  await page.route("**/.well-known/gomode.json", async (route) => {
    const response = await route.fetch();
    const manifest = await response.json();
    manifest.webShell.voiceGateway = { url: baseURL };
    await route.fulfill({ response, json: manifest });
  });
  await page.route("**/api/voicegateway/v3/voice/choices", (route) => route.fulfill({ json: choices }));
}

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

export const TEXT_VOICE: VoiceChoicesResp = {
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

/** What the user says in the scripted session, one request for each of checklistTurns. */
export const CHECKLIST_REQUESTS = [
  "What's left on the spring launch checklist?",
  "Mark the product walkthrough as done.",
];

/** The model's side: it calls the session's real mddb tools and words each reply from their results. */
export function checklistTurns(): [VoiceTurn, VoiceTurn] {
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
  return [status, check];
}
