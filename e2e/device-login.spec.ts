// Pairs isolated display and approver browsers through normal mddb sessions and revocation.

// Go Mode allows 20 code checks and decisions and 10 code starts per client address per ten
// minutes; every test here shares one address and one server, so keep the spec within that budget.
import {
  waitForWorkspace,
  test,
  expect,
  registerUser,
  createClient,
  gotoWithSession,
  readDeviceLoginCode,
  readDeviceLoginProof,
} from "./helpers";
import type { UserResponse } from "../sdk/mddb/ts/v1/types.gen";

test("another-device login preserves user permissions and supports individual revocation", async ({
  browser,
  request,
}) => {
  const { token, email } = await registerUser(request, "device-pair");
  const approverContext = await browser.newContext();
  const displayContext = await browser.newContext({ viewport: { width: 480, height: 800 } });
  try {
    const approver = await approverContext.newPage();
    const display = await displayContext.newPage();
    const consoleErrors: string[] = [];
    for (const page of [approver, display]) page.on("pageerror", (err) => consoleErrors.push(err.message));
    await gotoWithSession(approver, token);
    await waitForWorkspace(approver);
    await approver.goto("/device");
    await display.goto("/login");
    await display.getByRole("link", { name: "Sign in with another device" }).click();
    const code = display.locator("section p").filter({ hasText: /^[A-Z2-9]{4}-[A-Z2-9]{4}-[A-Z2-9]{4}$/ });
    await expect(code).toBeVisible();
    await expect(display.getByText(/Expires in/)).toBeVisible();
    await display.setViewportSize({ width: 320, height: 800 });
    expect(await display.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    expect(await code.evaluate((el) => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(32);
    await display.screenshot({ path: test.info().outputPath("device-code-320.png"), fullPage: true });
    await expect(display.getByText("http://localhost:8080/device", { exact: true })).toBeVisible();
    const input = approver.getByRole("textbox", { name: "Device code" });
    await expect(input).toBeFocused();
    await expect(input).toHaveAttribute("inputmode", "text");
    let lookups = 0;
    approver.on("request", (req) => {
      if (req.url().endsWith("/api/devicelogin/v1/lookup")) lookups++;
    });
    const value = await code.innerText();
    const raw = value.replace(/-/g, "").toLowerCase();
    await input.pressSequentially(raw.slice(0, -1));
    await input.press("Enter");
    expect(lookups).toBe(0);
    await expect(approver.getByRole("status", { includeHidden: true })).toHaveText("");
    await expect(input).toHaveValue(value.slice(0, -1));
    await input.pressSequentially(raw.slice(-1));
    await expect(approver.getByText("Network", { exact: true })).toBeVisible();
    expect(lookups).toBe(1);
    await expect(approver.getByText(/Never approve a code or link sent by someone else/)).toBeVisible();
    await approver.setViewportSize({ width: 320, height: 800 });
    expect(await approver.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await approver.getByRole("button", { name: "Approve sign-in", exact: true }).focus();
    await approver.screenshot({ path: test.info().outputPath("device-approve-320.png"), fullPage: true });
    await expect(display.getByText("Waiting for approval…")).toBeVisible();
    const pollResponse = display.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/poll") && r.ok());
    await approver.getByRole("button", { name: "Approve sign-in", exact: true }).click();
    await expect(approver.getByText("Sign-in approved. You can close this page.")).toBeVisible();
    const response = await pollResponse;
    const user: UserResponse = await response.json();
    expect("token" in user).toBe(false);
    expect(user.email).toBe(email);
    await expect(display).toHaveURL(/\/w\/@/);
    expect(await display.evaluate(() => localStorage.getItem("mddb_token"))).toBeNull();
    expect(await display.evaluate(() => document.cookie.includes("__Host-mddb_session="))).toBe(false);
    const displayApi = createClient(displayContext.request);
    expect((await displayApi.getMe()).email).toBe(email);
    const me = await displayApi.getMe();
    const draft = await displayApi
      .ws(me.workspace_id!)
      .createPage("0", { title: "Paired device draft", content: "Device content" });
    await display.goto(`/w/@${me.workspace_id}/@${draft.id}`);
    await display.getByPlaceholder("Title", { exact: true }).fill("Edited from paired device");
    await expect
      .poll(async () => (await displayApi.ws(me.workspace_id!).getNode(draft.id)).title)
      .toBe("Edited from paired device");
    await display.goto("/settings/user");
    await expect(display.getByRole("button", { name: "Enable browser notifications", exact: true })).toBeVisible();
    const approverApi = createClient(request, token);
    const sessions = await approverApi.listSessions();
    const created = sessions.sessions?.find((s) => !s.is_current);
    expect(created).toBeDefined();
    if (!created) throw new Error("Missing display session");
    expect(created.expires_at.getTime() - created.created.getTime()).toBeGreaterThan((31 * 24 * 3600 - 1) * 1000);
    expect(created.expires_at.getTime() - created.created.getTime()).toBeLessThanOrEqual(31 * 24 * 3600 * 1000);
    await approverApi.revokeSession({ session_id: created.id });
    await expect(displayApi.getMe()).rejects.toThrow();
    expect((await approverApi.getMe()).email).toBe(email);
    await display.reload();
    await expect(display).toHaveURL(/\/login/);
    await expect.poll(() => display.evaluate(() => localStorage.getItem("mddb_token"))).toBeNull();
    expect(consoleErrors).toEqual([]);
  } finally {
    await approverContext.close();
    await displayContext.close();
  }
});

test("the QR address keeps its code through sign-in and through a change to another account", async ({
  browser,
  request,
}) => {
  const wrong = await registerUser(request, "device-wrong");
  const displayContext = await browser.newContext();
  const approverContext = await browser.newContext();
  try {
    const display = await displayContext.newPage();
    const approver = await approverContext.newPage();
    const started = display.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/start"));
    await display.goto("/device-login");
    const response = await started;
    expect(response.status()).toBe(200);
    const { user_code, verification_uri_complete } = (await response.json()) as {
      user_code: string;
      verification_uri_complete: string;
    };
    expect(verification_uri_complete).toBe(`http://localhost:8080/device?user_code=${user_code}`);
    await expect(display.getByRole("img", { name: "QR code of the address with the device code" })).toBeVisible();
    const google = approver.getByRole("link", { name: /Google/ });
    const withCode = `/api/v1/auth/oauth/google?next=${encodeURIComponent(`/device?user_code=${user_code}`)}`;
    const input = approver.getByRole("textbox", { name: "Device code" });
    const approve = approver.getByRole("button", { name: "Approve sign-in", exact: true });

    await test.step("signed out", async () => {
      await approver.goto(verification_uri_complete);
      await expect(google).toHaveAttribute("href", withCode);
    });

    await test.step("signed in as the wrong account", async () => {
      await gotoWithSession(approver, wrong.token, `/device?user_code=${user_code}`);
      await expect(approver.getByText("Signed in as device-wrong Test User.", { exact: true })).toBeVisible();
      await expect(input).toHaveValue(user_code);
      await expect(approve).toBeVisible();
      // The approval consumes user_code from the address, so a remount or reload does not fill it in again.
      await expect(approver).toHaveURL("http://localhost:8080/device");
    });

    await test.step("another account", async () => {
      await approver.getByRole("button", { name: "Use another account", exact: true }).click();
      await expect(approver.getByRole("textbox", { name: "Email", exact: true })).toBeVisible();
      await expect(google).toHaveAttribute("href", withCode);
      const checked = approver.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/lookup"));
      await google.click();
      await expect(approver.getByText("Signed in as Google Test User.", { exact: true })).toBeVisible();
      await expect(input).toHaveValue(user_code);
      expect((await checked).ok()).toBe(true);
      await expect(approve).toBeVisible();
    });
  } finally {
    await displayContext.close();
    await approverContext.close();
  }
});

test("closing approval leaves the display signed out and approval requires sign in", async ({ browser, request }) => {
  const { token } = await registerUser(request, "device-abandon");
  const approverContext = await browser.newContext();
  const displayContext = await browser.newContext();
  try {
    const display = await displayContext.newPage();
    const approver = await approverContext.newPage();
    await approver.goto("/device");
    await expect(approver.getByRole("textbox", { name: "Email" })).toBeVisible();
    await expect(approver.getByRole("button", { name: "Approve sign-in" })).toHaveCount(0);
    await expect(approver.getByRole("link", { name: "Sign in with another device" })).toHaveCount(0);
    // Use the ordinary token handoff to authenticate, then return to manual approval.
    await gotoWithSession(approver, token);
    await waitForWorkspace(approver);
    await approver.goto("/device");
    await display.goto("/device-login");
    const code = display.locator("section p").filter({ hasText: /^[A-Z2-9]{4}-[A-Z2-9]{4}-[A-Z2-9]{4}$/ });
    await expect(code).toBeVisible();
    await approver.getByRole("textbox", { name: "Device code" }).fill(await code.innerText());
    await expect(approver.getByRole("button", { name: "Approve sign-in", exact: true })).toBeVisible();
    await approver.close();
    await expect(display.getByRole("status")).toHaveText("Waiting for approval…");
    expect((await display.request.get("/api/v1/auth/me")).status()).toBe(401);
    expect(await display.evaluate(() => localStorage.getItem("mddb_token"))).toBeNull();
  } finally {
    await approverContext.close();
    await displayContext.close();
  }
});

// The page keeps the session it rendered until the server refuses it, then re-reads the cookie's identity in place:
// the refusal stays visible and a code from the QR address is not filled in again. Go Mode allows 20 lookups and
// decisions per client IP in ten minutes across the suite, so only one case approves after the refusal.
for (const replacement of ["same account", "another account"] as const) {
  for (const refused of ["lookup", "approve"] as const) {
    test(`server refuses the ${refused} after a replacement session for ${replacement}, then the page shows it in place`, async ({
      browser,
      request,
    }, testInfo) => {
      const first = await registerUser(request, "device-first");
      const other = replacement === "another account" ? await registerUser(request, "device-second") : null;
      const context = await browser.newContext({ viewport: { width: 1280, height: 960 } });
      const displayContext = await browser.newContext();
      // The one case that approves after the refusal signs in a display to show which account approved.
      const approves = replacement === "another account" && refused === "approve";
      try {
        const approver = await context.newPage();
        const display = await displayContext.newPage();
        const startResponse = approves
          ? display.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/start"))
          : request.post("/api/devicelogin/v1/start", { data: {} });
        if (approves) await display.goto("/device-login");
        const started = await readDeviceLoginCode(await startResponse);
        const original = await createClient(request, first.token).getMe();
        const token =
          other?.token ??
          (await createClient(request).login({ email: first.email, password: "testpassword123" })).token;
        const current = await createClient(request, token).getMe();
        const input = approver.getByRole("textbox", { name: "Device code" });
        const approve = approver.getByRole("button", { name: "Approve sign-in", exact: true });
        let proof: Awaited<ReturnType<typeof readDeviceLoginProof>> | null = null;
        if (refused === "approve") {
          const checked = approver.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/lookup"));
          await gotoWithSession(approver, first.token, `/device?user_code=${started.user_code}`);
          proof = await readDeviceLoginProof(await checked);
          await expect(approve).toBeVisible();
        } else {
          await gotoWithSession(approver, first.token, "/device");
          await expect(input).toBeFocused();
        }
        await expect(approver.getByText(`Signed in as ${original.name}.`, { exact: true })).toBeVisible();
        const entry = await input.elementHandle();
        await approver.evaluate(() => {
          (window as unknown as { identityDocument?: string }).identityDocument = "rendered";
        });
        const cookie = (await context.cookies()).find((c) => c.name === "__Host-mddb_session");
        if (!cookie) throw new Error("Missing approver cookie");
        await context.addCookies([{ ...cookie, value: token }]);
        const refusal = approver.waitForResponse((r) => r.url().endsWith(`/api/devicelogin/v1/${refused}`));
        const reread = approver.waitForResponse((r) => r.url().endsWith("/api/v1/auth/session"));
        if (refused === "approve") await approve.click();
        else await input.fill(started.user_code);
        const response = await refusal;
        expect(response.status()).toBe(401);
        expect(response.request().headers()["x-mddb-session"]).toBe(original.session_id);
        expect((await reread).status()).toBe(200);
        await expect(approver.getByText(`Signed in as ${current.name}.`, { exact: true })).toBeVisible();
        await expect(approver.getByRole("status")).toHaveText("Your account or request changed. Check the code again.");
        await expect(input).toHaveValue("");
        await expect(input).toBeFocused();
        await expect(approve).toHaveCount(0);
        expect(await entry?.evaluate((el) => el.isConnected)).toBe(true);
        expect(
          await approver.evaluate(() => (window as unknown as { identityDocument?: string }).identityDocument),
        ).toBe("rendered");
        if (approves) {
          for (const width of [390, 1280]) {
            await approver.setViewportSize({ width, height: 960 });
            expect(await approver.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
            await approver.screenshot({ path: testInfo.outputPath(`device-refused-${width}.png`), fullPage: true });
          }
        }
        if (proof && replacement === "same account") {
          // The lookup's CSRF token binds the original session, so no session header replays it.
          for (const pin of ["", current.session_id ?? ""]) {
            const replay = await context.request.post("/api/devicelogin/v1/approve", {
              headers: {
                "X-MDDB-Session": pin,
                "X-Device-Login-CSRF": proof.csrf_token,
                Origin: "http://localhost:8080",
              },
              data: { user_code: started.user_code, approve: true },
            });
            expect(replay.status()).toBe(403);
          }
        }
        if (replacement === "same account" && refused === "lookup") {
          // This cell replaces the recheck below with an account change, to stay within the lookup budget.
          await test.step("use another account after the refusal", async () => {
            // The refusal emptied code entry, so changing account carries no code through sign-in.
            await approver.getByRole("button", { name: "Use another account", exact: true }).click();
            await expect(approver.getByRole("link", { name: /Google/ })).toHaveAttribute(
              "href",
              `/api/v1/auth/oauth/google?next=${encodeURIComponent("/device")}`,
            );
            await approver.getByLabel("Email", { exact: true }).fill(first.email);
            await approver.getByLabel("Password", { exact: true }).fill("testpassword123");
            await approver.getByRole("button", { name: "Login", exact: true }).click();
            await expect(approver.getByText(`Signed in as ${original.name}.`, { exact: true })).toBeVisible();
            await expect(input).toHaveValue("");
          });
          return;
        }
        const recheck = approver.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/lookup"));
        await input.fill(started.user_code);
        expect((await recheck).request().headers()["x-mddb-session"]).toBe(current.session_id);
        await expect(approve).toBeVisible();
        if (approves) {
          await approve.click();
          await expect(approver.getByRole("status")).toHaveText("Sign-in approved. You can close this page.");
          await expect(display).toHaveURL(/\/w\/@/, { timeout: 15000 });
          expect((await createClient(displayContext.request).getMe()).email).toBe(current.email);
        }
      } finally {
        await context.close();
        await displayContext.close();
      }
    });
  }
}

test("another tab signing in or out updates the approval in place without filling the QR code in again", async ({
  browser,
  request,
}) => {
  const first = await registerUser(request, "device-tab-first");
  const second = await registerUser(request, "device-tab-second");
  const context = await browser.newContext();
  try {
    // Opened signed out, so it can sign in while the approval page is signed in.
    const otherTab = await context.newPage();
    await otherTab.goto("/login");
    await expect(otherTab.getByLabel("Email", { exact: true })).toBeVisible();
    // An incomplete code shows the prefill without spending Go Mode's per-IP lookup budget.
    const approver = await context.newPage();
    await gotoWithSession(approver, first.token, "/device?user_code=BCDF-GHJK");
    const input = approver.getByRole("textbox", { name: "Device code" });
    await expect(input).toHaveValue("BCDF-GHJK");
    await expect(approver).toHaveURL("http://localhost:8080/device");
    await expect(approver.getByText("Signed in as device-tab-first Test User.", { exact: true })).toBeVisible();
    await input.fill("");
    const entry = await input.elementHandle();
    await approver.evaluate(() => {
      (window as unknown as { identityDocument?: string }).identityDocument = "rendered";
    });

    await test.step("sign-in in another tab", async () => {
      await otherTab.getByLabel("Email", { exact: true }).fill(second.email);
      await otherTab.getByLabel("Password", { exact: true }).fill("testpassword123");
      await otherTab.getByRole("button", { name: "Login", exact: true }).click();
      await expect(approver.getByText("Signed in as device-tab-second Test User.", { exact: true })).toBeVisible();
      await expect(input).toHaveValue("");
      expect(await entry?.evaluate((el) => el.isConnected)).toBe(true);
    });

    await test.step("sign-out in another tab", async () => {
      await waitForWorkspace(otherTab);
      await otherTab.getByTestId("user-menu-button").click();
      await otherTab.getByRole("menuitem", { name: "Logout", exact: true }).click();
      await expect(approver.getByRole("textbox", { name: "Email", exact: true })).toBeVisible();
      await expect(approver.getByRole("link", { name: /Google/ })).toHaveAttribute(
        "href",
        `/api/v1/auth/oauth/google?next=${encodeURIComponent("/device")}`,
      );
    });
    expect(await approver.evaluate(() => (window as unknown as { identityDocument?: string }).identityDocument)).toBe(
      "rendered",
    );
  } finally {
    await context.close();
  }
});

test("display failures offer explicit localized recovery without replaying decisions", async ({ browser, request }) => {
  const { token } = await registerUser(request, "device-errors");
  const displayContext = await browser.newContext({ viewport: { width: 320, height: 960 } });
  try {
    const display = await displayContext.newPage();
    await display.route("**/api/devicelogin/v1/start", (route) =>
      route.fulfill({
        json: {
          device_code: "private-test-secret",
          user_code: "BCDF-GHJK-MNPQ",
          verification_uri: "http://localhost:8080/device",
          verification_uri_complete: "http://localhost:8080/device?user_code=BCDF-GHJK-MNPQ",
          expires_in: 600,
          interval: 1,
        },
      }),
    );
    for (const [error, message] of [
      ["expired_token", "This code expired. Create a new code."],
      ["access_denied", "Sign-in denied."],
      ["rate_limited", "Too many attempts. Wait ten minutes before creating a new code."],
      ["audit_failed", "Sign-in could not be recorded. Create a new code."],
      ["session_failed", "A session could not be completed. Create a new code."],
      ["network", "Sign-in could not be confirmed. Check whether this browser is signed in, or create a new code."],
    ]) {
      await display.route("**/api/devicelogin/v1/poll", (route) =>
        error === "network"
          ? route.abort()
          : route.fulfill({ status: error === "rate_limited" ? 429 : 400, json: { error } }),
      );
      await display.goto("/device-login");
      await expect(display.getByRole("status")).toHaveText(message ?? "");
      await expect(display.getByRole("button", { name: "Create a new code", exact: true })).toBeVisible();
      if (error === "network")
        await expect(display.getByRole("button", { name: "Check sign-in", exact: true })).toBeVisible();
      expect(await display.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await display.unroute("**/api/devicelogin/v1/poll");
    }
    await display.getByRole("button", { name: "Check sign-in", exact: true }).click();
    await expect(display.getByRole("status")).toHaveText(
      "Sign-in could not be confirmed. Check whether this browser is signed in, or create a new code.",
    );
    await expect(display.getByRole("button", { name: "Create a new code", exact: true })).toBeVisible();
    await displayContext.addCookies([
      {
        name: "__Host-mddb_session",
        value: token,
        domain: "localhost",
        path: "/",
        secure: true,
        httpOnly: true,
        sameSite: "Lax",
      },
    ]);
    await display.getByRole("button", { name: "Check sign-in", exact: true }).click();
    await expect(display).toHaveURL(/\/w\/@/, { timeout: 15000 });
  } finally {
    await displayContext.close();
  }
});

test("approval failures offer explicit localized recovery without replaying decisions", async ({
  browser,
  request,
}) => {
  const { token } = await registerUser(request, "device-approval-errors");
  const approverContext = await browser.newContext({ viewport: { width: 320, height: 960 } });
  try {
    const approver = await approverContext.newPage();
    await gotoWithSession(approver, token, "/device");
    const details = {
      user_code: "BCDF-GHJK-MNPQ",
      ip: "192.0.2.0/24",
      user_agent: "Touchscreen car browser",
      created_at: Date.now() / 1000,
      expires_at: Date.now() / 1000 + 600,
      csrf_token: "test-csrf",
    };
    for (const [error, message] of [
      ["expired_token", "This code expired. Create a new code on the device you want to sign in."],
      ["rate_limited", "Too many attempts. Wait 60 seconds before checking the code again."],
      ["audit_failed", "Your approval could not be recorded. Check the code again before approving."],
      ["csrf_failed", "Your account or request changed. Check the code again."],
      ["already_decided", "This code is being processed or already used. Check the other device."],
      ["network", "Your decision could not be confirmed. Check the code again, and check the other device."],
    ]) {
      const lookupFailure = error === "expired_token" || error === "rate_limited";
      await approver.route("**/api/devicelogin/v1/lookup", (route) =>
        route.fulfill(
          lookupFailure
            ? { status: error === "rate_limited" ? 429 : 400, headers: { "Retry-After": "60" }, json: { error } }
            : { json: details },
        ),
      );
      await approver.route("**/api/devicelogin/v1/approve", (route) =>
        error === "network" ? route.abort() : route.fulfill({ status: 500, json: { error } }),
      );
      await approver.goto("/device");
      await approver.getByRole("textbox", { name: "Device code" }).fill(details.user_code);
      if (!lookupFailure) await approver.getByRole("button", { name: "Approve sign-in", exact: true }).click();
      await expect(approver.getByRole("status")).toHaveText(message ?? "");
      await expect(approver.getByRole("button", { name: "Approve sign-in", exact: true })).toHaveCount(0);
      expect(await approver.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await approver.unroute("**/api/devicelogin/v1/lookup");
      await approver.unroute("**/api/devicelogin/v1/approve");
    }
  } finally {
    await approverContext.close();
  }
});

test("pairing code, countdown, account and decisions reflow at native 200% and 320px", async ({
  browser,
  request,
}, testInfo) => {
  const { mkdir, writeFile } = await import("node:fs/promises");
  const path = await import("node:path");
  const extension = testInfo.outputPath("zoom-extension");
  await mkdir(extension, { recursive: true });
  await writeFile(
    path.join(extension, "manifest.json"),
    JSON.stringify({
      manifest_version: 3,
      name: "Device pairing zoom",
      version: "1.0",
      background: { service_worker: "background.js" },
    }),
  );
  await writeFile(path.join(extension, "background.js"), "chrome.runtime.onInstalled.addListener(() => {});");
  const context = await browser.browserType().launchPersistentContext(testInfo.outputPath("zoom-profile"), {
    channel: "chromium",
    headless: true,
    baseURL: "http://localhost:8080",
    viewport: { width: 1280, height: 960 },
    args: [`--disable-extensions-except=${extension}`, `--load-extension=${extension}`],
  });
  try {
    const worker = context.serviceWorkers()[0] ?? (await context.waitForEvent("serviceworker"));
    const page = context.pages()[0];
    if (!page) throw new Error("Missing browser page");
    await page.goto("/device-login");
    await page.evaluate(() =>
      window.dispatchEvent(
        Object.assign(new Event("beforeinstallprompt"), {
          prompt: async () => undefined,
          userChoice: Promise.resolve({ outcome: "dismissed" }),
        }),
      ),
    );
    await expect(page.getByText("Install mddb", { exact: true })).toHaveCount(0);
    const code = await page.getByLabel("Device code", { exact: true }).innerText();
    await worker.evaluate("chrome.tabs.setZoom(2)");
    const cdp = await context.newCDPSession(page);
    await expect.poll(() => page.evaluate(() => innerWidth)).toBe(640);
    await expect(page.getByText(/Expires in/)).toBeVisible();
    const displayCapture = await cdp.send("Page.captureScreenshot", { format: "png", fromSurface: false });
    await writeFile(testInfo.outputPath("display-200-percent.png"), Buffer.from(displayCapture.data, "base64"));
    const { token } = await registerUser(request, "device-zoom");
    await gotoWithSession(page, token, "/device");
    await page.evaluate(() =>
      window.dispatchEvent(
        Object.assign(new Event("beforeinstallprompt"), {
          prompt: async () => undefined,
          userChoice: Promise.resolve({ outcome: "dismissed" }),
        }),
      ),
    );
    await expect(page.getByText("Install mddb", { exact: true })).toHaveCount(0);
    await page.getByRole("textbox", { name: "Device code" }).fill(code);
    for (const width of [1280, 640]) {
      await page.setViewportSize({ width, height: 960 });
      await expect.poll(() => page.evaluate(() => innerWidth)).toBe(width / 2);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      for (const name of ["Approve sign-in", "Use another account"]) {
        const button = page.getByRole("button", { name, exact: true });
        await button.scrollIntoViewIfNeeded();
        const box = await button.boundingBox();
        if (!box) throw new Error("Missing decision control");
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width / 2);
        expect(box.height).toBeGreaterThanOrEqual(44);
      }
      await page.getByRole("button", { name: "Approve sign-in", exact: true }).scrollIntoViewIfNeeded();
      const capture = await cdp.send("Page.captureScreenshot", { format: "png", fromSurface: false });
      await writeFile(
        testInfo.outputPath(`approval-${width / 2}-200-percent.png`),
        Buffer.from(capture.data, "base64"),
      );
    }
    await worker.evaluate("chrome.tabs.setZoom(1)");
    await page.setViewportSize({ width: 320, height: 960 });
    await page.screenshot({ path: testInfo.outputPath("approval-320-full.png"), fullPage: true });
    await page.setViewportSize({ width: 640, height: 960 });
    await worker.evaluate("chrome.tabs.setZoom(2)");
    await expect.poll(() => page.evaluate(() => innerWidth)).toBe(320);
    await page.getByRole("button", { name: "Approve sign-in", exact: true }).click();
    await expect(page.getByRole("status")).toHaveText("Sign-in approved. You can close this page.");
    await cdp.detach();
  } finally {
    await context.close();
  }
});

test("approval after its session ends returns to sign-in without filling the QR code in again", async ({
  browser,
  request,
}) => {
  const { token } = await registerUser(request, "device-signedout");
  const context = await browser.newContext();
  try {
    const page = await context.newPage();
    const started = await readDeviceLoginCode(await request.post("/api/devicelogin/v1/start", { data: {} }));
    await gotoWithSession(page, token, `/device?user_code=${started.user_code}`);
    await expect(page.getByRole("button", { name: "Approve sign-in", exact: true })).toBeVisible();
    await page.evaluate(() => {
      (window as unknown as { identityDocument?: string }).identityDocument = "rendered";
    });
    await context.clearCookies();
    const refused = page.waitForResponse((r) => r.url().endsWith("/api/devicelogin/v1/approve"));
    await page.getByRole("button", { name: "Approve sign-in", exact: true }).click();
    expect((await refused).status()).toBe(401);
    await expect(page.getByRole("textbox", { name: "Email", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Approve sign-in", exact: true })).toHaveCount(0);
    await expect(page.getByRole("link", { name: /Google/ })).toHaveAttribute(
      "href",
      `/api/v1/auth/oauth/google?next=${encodeURIComponent("/device")}`,
    );
    expect(await page.evaluate(() => (window as unknown as { identityDocument?: string }).identityDocument)).toBe(
      "rendered",
    );
    const pending = await request.post("/api/devicelogin/v1/lookup", {
      headers: { Authorization: `Bearer ${token}` },
      data: { user_code: started.user_code },
    });
    expect(pending.status()).toBe(200);
  } finally {
    await context.close();
  }
});
