// Follows email verification links from the server's redirect to the page that reports their outcome.

import { test, expect, createClient, gotoWithSession, registerUser } from "./helpers";

test("an incomplete link asks a signed-out browser to sign in for a new one", async ({ page }) => {
  await page.goto("/api/mddb/v1/auth/email/verify");
  await expect(page.getByRole("heading", { name: "Email not verified" })).toBeVisible();
  await expect(page.getByRole("alert")).toHaveText("This link is incomplete. Open the whole link from the email.");
  await expect(page.getByText("Sign in to get a new verification email.")).toBeVisible();
  await expect(page).toHaveURL("/verify-email");
});

test("a signed-in account requests a new link from a failed one", async ({ page, request }) => {
  const { token } = await registerUser(request, "verify-link");
  await gotoWithSession(page, token, "/api/mddb/v1/auth/email/verify");
  await expect(page.getByRole("alert")).toHaveText("This link is incomplete. Open the whole link from the email.");
  await expect(page).toHaveURL("/verify-email");
  await expect(page.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  // The e2e server has no SMTP server, so it refuses to send.
  await page.getByRole("button", { name: "Send verification email" }).click();
  await expect(page.getByRole("alert").nth(1)).toHaveText(
    "Could not send the email. This server does not support this feature.",
  );
  await page.reload();
  await expect(page).not.toHaveURL(/verify-email/);
});

test("a signed-in browser confirms a verified email in profile settings", async ({ page, request }) => {
  const { token } = await registerUser(request, "verify-done");
  const me = await createClient(request, token).getMe();
  // The e2e server has no SMTP server to issue a token, so this enters at the success redirect.
  await gotoWithSession(page, token, `/verify-email?email_verified=${me.id}`);
  await expect(page.getByText("Email verified", { exact: true })).toBeVisible();
  await expect(page).toHaveURL("/settings/user");
});

test("a link that verified another account says so to the signed-in one", async ({ page, request }) => {
  const verified = await registerUser(request, "verify-other");
  const signedIn = await registerUser(request, "verify-session");
  const other = await createClient(request, verified.token).getMe();
  await gotoWithSession(page, signedIn.token, `/verify-email?email_verified=${other.id}`);
  await expect(page.getByRole("heading", { name: "Email verified" })).toBeVisible();
  await expect(page.getByRole("status")).toHaveText(
    `This link verified the email of another account. You are signed in as ${signedIn.email}.`,
  );
  await expect(page).toHaveURL("/verify-email");
  await page.getByRole("link", { name: "Continue" }).click();
  await expect(page).not.toHaveURL(/verify-email/);
});
