// Shared e2e helpers for registration, sent emails, workspace management, screenshots, and host auth bridges.

import {
  test as base,
  expect,
  type BrowserContext,
  type Page,
  type APIRequestContext,
  type APIResponse,
  type TestInfo,
} from "@playwright/test";
import { randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import type { DeviceLoginCode, DeviceLoginRequest } from "@gomodedev/gomode/web/DeviceLogin";
import { InvalidResponseError, validatedClient } from "@gomodedev/gomode/web/Errors";
import { APIError, createApiClient, type APIClient, type FetchFn } from "../sdk/mddb/ts/v1/api.gen";
import type { WorkspaceRole } from "../sdk/mddb/ts/v1/types.gen";

// Install the asynchronous native auth bridge used by host journeys.
export interface AuthBridgeOptions {
  document: string;
  token: string;
  appendRequest?: boolean;
  eventsKey?: string;
  recordFunction?: string;
  voiceConnected?: boolean;
  voiceSessionVersion?: number;
}

export async function installAuthBridge(target: Page | BrowserContext, options: AuthBridgeOptions) {
  await target.addInitScript((config) => {
    const bridge: {
      onmessage?: ((event: { data: string }) => void) | null;
      postMessage(message: string): void;
    } = {
      postMessage(message: string) {
        const { frontendDocument, frontendRequest, ...auth } = JSON.parse(message) as Record<string, unknown>;
        if (frontendDocument !== config.document || typeof frontendRequest !== "string")
          throw new Error("Invalid bridge owner");
        if (config.eventsKey) {
          const events = JSON.parse(sessionStorage.getItem(config.eventsKey) ?? "[]") as unknown[];
          events.push(auth);
          sessionStorage.setItem(config.eventsKey, JSON.stringify(events));
        }
        if (config.recordFunction) {
          const record = (window as unknown as Record<string, unknown>)[config.recordFunction];
          if (typeof record !== "function") throw new Error(`Missing ${config.recordFunction}`);
          void record(message);
        }
        if (auth.authChanged === true && auth.nativeAccess === true) {
          const frontendToken = config.appendRequest === true ? `${config.token}${frontendRequest}` : config.token;
          bridge.onmessage?.({
            data: JSON.stringify({
              frontendDocument,
              frontendRequest,
              frontendToken,
              voiceSessionVersion: config.voiceSessionVersion,
            }),
          });
        }
      },
    };
    Object.assign(window, {
      goModeHost: config.voiceConnected === true ? { isVoiceConnected: () => true } : {},
      goModeFrontendDocument: Promise.resolve(config.document),
      gomodeAuth: bridge,
    });
  }, options);
}

// Helper to create a typed API client from Playwright's request context; an answer that fails the client's
// validation rejects with InvalidResponseError.
export function createClient(request: APIRequestContext, token?: string): APIClient {
  const fetchFn: FetchFn = async (url, init) => {
    const headers = new Headers(init?.headers);
    if (token && !headers.has("Authorization")) {
      headers.set("Authorization", `Bearer ${token}`);
    }

    // Playwright's fetch expects 'data' for the body, not 'body'
    // The SDK serializes the body to a string in init.body
    const response = await request.fetch(url, {
      method: init?.method || "GET",
      data: init?.body,
      headers: Object.fromEntries(headers),
    });

    try {
      const status = response.status();
      // Fetch forbids bodies for these statuses, even an empty buffer.
      const body = status === 204 || status === 205 || status === 304 ? null : new Uint8Array(await response.body());
      return new Response(body, {
        status,
        statusText: response.statusText(),
        headers: response.headersArray().map(({ name, value }): [string, string] => [name, value]),
      });
    } finally {
      await response.dispose();
    }
  };

  return validatedClient(createApiClient, fetchFn);
}

// Installs a normal API-issued credential as the host cookie for unrelated UI
// fixtures. Browser credential tests exercise the actual login form separately.
export async function gotoWithSession(page: Page, token: string, path?: string) {
  const serviceURL = String(test.info().project.use.baseURL);
  await page.context().addCookies([
    {
      name: "__Host-mddb_session",
      value: token,
      domain: new URL(serviceURL).hostname,
      path: "/",
      httpOnly: true,
      secure: true,
      sameSite: "Lax",
    },
  ]);
  await page.goto(path ?? "/");
}

export async function pauseBrowserClock(page: Page) {
  await page.clock.install();
  const time = Date.now();
  // Hold wall time steady until pauseAt reaches the browser, even when the call is delayed.
  await page.clock.setFixedTime(time);
  await page.clock.pauseAt(time);
  // Let Date advance again when the test steps or resumes the paused timers.
  await page.clock.setSystemTime(time);
}

// Helper to register a user and get token (with retry for rate limiting)
export async function registerUser(request: APIRequestContext, prefix: string) {
  const email = `${prefix}-${randomUUID()}@example.com`;
  const client = createClient(request);
  const maxAttempts = 3;

  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    try {
      const auth = await client.register({
        email,
        password: "testpassword123",
        name: `${prefix} Test User`,
      });
      if (!auth.token.trim()) throw new Error("Registration returned no usable token");
      return { email, token: auth.token };
    } catch (err) {
      if (err instanceof InvalidResponseError) {
        // eslint-disable-next-line preserve-caught-error -- validation and parser errors can quote private response data.
        throw new Error("Registration returned no usable token");
      }
      if (!(err instanceof APIError)) throw err;
      if (err.status !== 429 || attempt === maxAttempts) {
        // eslint-disable-next-line preserve-caught-error -- SDK errors contain response data; report only HTTP status.
        throw new Error(`Registration failed (HTTP ${err.status})`);
      }
      const retryAfter = err.details?.retry_after_seconds ?? 1;
      // Bound fixture waits instead of letting a malformed or unexpectedly long
      // server delay overflow setTimeout or conceal a setup failure.
      if (typeof retryAfter !== "number" || !Number.isFinite(retryAfter) || retryAfter < 0 || retryAfter > 60) {
        // eslint-disable-next-line preserve-caught-error -- SDK error details may contain private response data.
        throw new Error("Registration rate limit returned an invalid retry delay");
      }
      await new Promise((resolve) => setTimeout(resolve, retryAfter * 1000 + 100));
    }
  }

  throw new Error(`Registration failed after ${maxAttempts} attempts`);
}

// A role change never adds a member, so fixtures join through a bearer
// invitation that the recipient accepts.
function inviteToken(link: string): string {
  const token = new URL(link).searchParams.get("token");
  if (!token) throw new Error("Invitation link has no token");
  return token;
}

export async function joinWorkspace(admin: APIClient, recipient: APIClient, wsId: string, role: WorkspaceRole) {
  const invitation = await admin.ws(wsId).createWSInvitation({ email: "", role });
  await recipient.acceptWSInvitation({ token: inviteToken(invitation.invite_url) });
}

// The e2e server appends each email it would send to this file instead of
// sending it; backend/cmd/mddb/e2e_enabled.go owns the format.
const OUTBOX_PATH = join(import.meta.dirname, "..", "data-e2e", "outbox.jsonl");

export interface SentEmail {
  to: string[];
  subject: string;
  body: string;
}

function isSentEmail(v: unknown): v is SentEmail {
  return (
    typeof v === "object" &&
    v !== null &&
    "to" in v &&
    Array.isArray(v.to) &&
    v.to.every((r) => typeof r === "string") &&
    "subject" in v &&
    typeof v.subject === "string" &&
    "body" in v &&
    typeof v.body === "string"
  );
}

async function readEmails(to: string): Promise<SentEmail[]> {
  let raw: string;
  try {
    raw = await readFile(OUTBOX_PATH, "utf8");
  } catch (err) {
    if (err instanceof Error && "code" in err && err.code === "ENOENT") return [];
    throw err;
  }
  // The last segment is empty, or a line the server is still writing.
  return raw
    .split("\n")
    .slice(0, -1)
    .map((line) => {
      const m: unknown = JSON.parse(line);
      if (!isSentEmail(m)) throw new Error("The e2e outbox holds a malformed email");
      return m;
    })
    .filter((m) => m.to.includes(to));
}

// Waits until exactly count emails were sent to the address and returns the latest.
export async function waitForEmail(to: string, count: number): Promise<SentEmail> {
  let emails: SentEmail[] = [];
  await expect.poll(async () => (emails = await readEmails(to)).length).toBe(count);
  const latest = emails.at(-1);
  if (latest === undefined) throw new Error(`No email was sent to ${to}`);
  return latest;
}

// Returns the only link in an email body.
export function emailLink(email: SentEmail): string {
  const links = email.body.match(/https?:\/\/\S+/g) ?? [];
  const [link] = links;
  if (links.length !== 1 || link === undefined) {
    throw new Error(`Email "${email.subject}" has ${links.length} links, want 1`);
  }
  return link;
}

// Native device-login routes are owned by Go Mode and have no mddb SDK entry.
// Validate only the owner-defined fields consumed by the fixture.
export async function readDeviceLoginCode(
  response: Pick<APIResponse, "ok" | "status" | "json">,
): Promise<Pick<DeviceLoginCode, "user_code" | "device_code">> {
  const body = await readFixtureResponse(response, "Device login start");
  if (
    typeof body !== "object" ||
    body === null ||
    !("user_code" in body) ||
    typeof body.user_code !== "string" ||
    !body.user_code.trim() ||
    !("device_code" in body) ||
    typeof body.device_code !== "string" ||
    !body.device_code.trim()
  ) {
    throw new Error("Device login start returned invalid user_code or device_code");
  }
  return { user_code: body.user_code, device_code: body.device_code };
}

export async function readDeviceLoginProof(
  response: Pick<APIResponse, "ok" | "status" | "json">,
): Promise<Pick<DeviceLoginRequest, "csrf_token">> {
  const body = await readFixtureResponse(response, "Device login lookup");
  if (
    typeof body !== "object" ||
    body === null ||
    !("csrf_token" in body) ||
    typeof body.csrf_token !== "string" ||
    !body.csrf_token.trim()
  ) {
    throw new Error("Device login lookup returned invalid csrf_token");
  }
  return { csrf_token: body.csrf_token };
}

async function readFixtureResponse(
  response: Pick<APIResponse, "ok" | "status" | "json">,
  operation: string,
): Promise<unknown> {
  if (!response.ok()) throw new Error(`${operation} failed (HTTP ${response.status()})`);
  try {
    return await response.json();
  } catch {
    throw new Error(`${operation} returned invalid JSON`);
  }
}

// Wait for the workspace shell before extracting its stable ID from the route.
export async function waitForWorkspace(page: Page): Promise<string> {
  const tree = page.getByTestId("workspace-tree");
  // Mobile keeps its prepared tree mounted while the sidebar is closed.
  await expect(tree).toBeAttached({ timeout: 15000 });
  await expect(tree).toHaveAttribute("aria-busy", "false", { timeout: 15000 });
  await expect(page).toHaveURL(/\/w\/@[^/]+/);
  const url = page.url();
  const wsMatch = url.match(/\/w\/@([^+/]+)/);
  expect(wsMatch).toBeTruthy();
  const workspaceId = wsMatch?.[1];
  if (!workspaceId) {
    throw new Error("Failed to extract workspace ID from URL");
  }
  return workspaceId;
}

// Wait for every running transition to end. Call it before clicking a control
// that an earlier action set in motion: Playwright's stability check compares
// only two frames, so the control can still slide out from under the pointer
// between mousedown and mouseup, and the browser then fires no click on it.
export async function waitForAnimations(page: Page) {
  await page.waitForFunction(() => document.getAnimations().length === 0);
}

// Convert text to a filesystem-safe slug
function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 50);
}

// Worker-scoped account and workspace shared across content-only specs so each
// test creates its own page or table without paying user/org/submodule setup.
export interface SharedWorkspace {
  email: string;
  token: string;
  orgID: string;
  wsID: string;
}

// Screenshot helper type
type ScreenshotFn = (name: string, options?: { fullPage?: boolean }) => Promise<void>;

// Custom fixtures for extended test
type CustomFixtures = {
  /** What the policy of the pages blocked. A test fails when it leaves any. */
  policyViolations: string[];
  takeScreenshot: ScreenshotFn;
};
type CustomWorkerFixtures = { sharedWorkspace: SharedWorkspace };

// Extended test with takeScreenshot and sharedWorkspace fixtures
export const test = base.extend<CustomFixtures, CustomWorkerFixtures>({
  sharedWorkspace: [
    async ({ playwright }, use, workerInfo) => {
      const baseURL = workerInfo.project.use.baseURL;
      if (!baseURL) throw new Error("Playwright config has no baseURL");
      const request = await playwright.request.newContext({ baseURL });
      try {
        const { email, token } = await registerUser(request, `worker-${workerInfo.workerIndex}`);
        const client = createClient(request, token);
        const org = await client.createOrganization({ name: `Worker ${workerInfo.workerIndex} Org` });
        const ws = await client.org(org.id).createWorkspace({ name: `Worker ${workerInfo.workerIndex} Workspace` });
        await client.switchWorkspace({ ws_id: ws.id });
        // Seed one page so the first deep-linked test never races with empty-workspace Welcome creation.
        await client.ws(ws.id).createPage("0", { title: "Worker Seed", content: "" });
        await use({ email, token, orgID: org.id, wsID: ws.id });
      } finally {
        await request.dispose();
      }
    },
    { scope: "worker" },
  ],
  // A feature that loads from a new place works in the Vite server and fails in
  // production, where pagePolicy in backend/internal/server/static.go applies.
  policyViolations: [
    async ({ browser, context }, use) => {
      const violations: string[] = [];
      const watch = (watched: BrowserContext) =>
        void watched.on("console", (message) => {
          if (message.text().includes("Content Security Policy")) violations.push(message.text());
        });
      watch(context);
      // Some tests create contexts for more visitors.
      browser.on("context", watch);
      await use(violations);
      browser.off("context", watch);
      expect(violations).toEqual([]);
    },
    { auto: true },
  ],
  takeScreenshot: [
    async ({ page }, use, testInfo: TestInfo) => {
      let hasScreenshot = false;
      let screenshotIndex = 0;

      const screenshotFn: ScreenshotFn = async (name, options = {}) => {
        screenshotIndex++;
        const nameSlug = slugify(name);

        // Create meaningful filename: index_screenshot-name.png
        // Playwright stores in test output dir which already has test name in path
        const filename = `${screenshotIndex.toString().padStart(2, "0")}_${nameSlug}.png`;

        // Use testInfo.outputPath for proper test output directory
        const screenshotPath = testInfo.outputPath(filename);

        // Save screenshot with meaningful name
        // Finished transitions and a hidden caret make captures repeatable.
        await page.screenshot({
          path: screenshotPath,
          fullPage: options.fullPage ?? false,
          animations: "disabled",
          caret: "hide",
        });

        // Add annotation on first screenshot - visible in test details panel
        if (!hasScreenshot) {
          testInfo.annotations.push({ type: "screenshot", description: "This test captures screenshots" });
          hasScreenshot = true;
        }

        // Attach to test report for inline viewing (uses the file we just saved)
        await testInfo.attach(name, {
          path: screenshotPath,
          contentType: "image/png",
        });
      };
      await use(screenshotFn);
    },
    { scope: "test" },
  ],
});

// TODO: specs repeat two setup patterns that belong here. About 40 locate
// '[data-testid="wysiwyg-editor"] .ProseMirror' and then wait for it to be
// visible, across 17 specs; add a waitForEditor(page) that returns the
// locator. table-operations.spec.ts and select-options.spec.ts locate column
// headers with page.locator("th").filter({ hasText }) 18 times; add a column
// header helper. waitForWorkspace already covers the sidebar wait.

// Helper to switch editor to markdown mode and get the textarea
export async function switchToMarkdownMode(page: Page) {
  const markdownEditor = page.locator('[data-testid="markdown-editor"]');
  // If already in markdown mode, just return the editor
  if (await markdownEditor.isVisible()) {
    return markdownEditor;
  }
  // Click the markdown mode button (always visible at bottom-right)
  await page.locator('[data-testid="editor-mode-markdown"]').click();
  await expect(markdownEditor).toBeVisible({ timeout: 3000 });
  return markdownEditor;
}

// Helper to get editor content (works with both modes)
export async function getEditorContent(page: Page): Promise<string> {
  // Check if markdown editor is visible
  const markdownEditor = page.locator('[data-testid="markdown-editor"]');
  if (await markdownEditor.isVisible()) {
    return await markdownEditor.inputValue();
  }
  // Otherwise get content from WYSIWYG editor
  const wysiwygEditor = page.locator('[data-testid="wysiwyg-editor"] .ProseMirror');
  return await wysiwygEditor.innerText();
}

// Helper to fill editor content (switches to markdown mode for reliability)
export async function fillEditorContent(page: Page, content: string) {
  const textarea = await switchToMarkdownMode(page);
  await textarea.fill(content);
}

export { expect } from "@playwright/test";
