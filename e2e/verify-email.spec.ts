// Follows the links of sent verification emails, and failed links, to the page that reports their outcome.

import { test, expect, createClient, emailLink, gotoWithSession, registerUser, waitForEmail } from "./helpers";

// The link of the only verification email, which registration sent.
async function registrationLink(email: string): Promise<string> {
  return emailLink(await waitForEmail(email, 1));
}

test("an incomplete link asks a signed-out browser to sign in for a new one", async ({ page }) => {
  await page.goto("/api/mddb/v1/auth/email/verify");
  await expect(page.getByRole("heading", { name: "Email not verified" })).toBeVisible();
  await expect(
    page
      .getByRole("alert")
      .getByText("Could not verify the email. This link is incomplete. Open the whole link from the email.", {
        exact: true,
      }),
  ).toBeVisible();
  await expect(page.getByText("Sign in to get a new verification email.")).toBeVisible();
  await expect(page).toHaveURL("/verify-email");
});

test("a signed-in account requests a new link from a failed one", async ({ page, request }) => {
  const { email, token } = await registerUser(request, "verify-link");
  await waitForEmail(email, 1);
  await gotoWithSession(page, token, "/api/mddb/v1/auth/email/verify");
  await expect(
    page
      .getByRole("alert")
      .getByText("Could not verify the email. This link is incomplete. Open the whole link from the email.", {
        exact: true,
      }),
  ).toBeVisible();
  await expect(page).toHaveURL("/verify-email");
  await expect(page.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  await page.getByRole("button", { name: "Send verification email" }).click();
  await expect(page.getByRole("status")).toHaveText(`Sent a verification email to ${email}.`);
  await expect(page.getByRole("button", { name: "Send verification email" })).toHaveCount(0);
  await waitForEmail(email, 2);
  await page.reload();
  await expect(page).not.toHaveURL(/verify-email/);
});

test("a signed-out browser opens the link of the sign-up email", async ({ page, request }) => {
  const { email, token } = await registerUser(request, "verify-signed-out");
  await page.goto(await registrationLink(email));
  await expect(page.getByRole("heading", { name: "Email verified" })).toBeVisible();
  await expect(page).toHaveURL("/verify-email");
  await expect(page.getByRole("link", { name: "Login" })).toHaveAttribute("href", "/login");
  expect((await createClient(request, token).getMe()).email_verified).toBe(true);
});

test("an account that signed up opens its link and sees the verified email in profile settings", async ({ page }) => {
  const email = `verify-signed-up-${crypto.randomUUID()}@example.com`;
  await page.goto("/login");
  await page.getByRole("button", { name: /register/i }).click();
  await page.locator("#name").fill("Verify Test User");
  await page.locator("#email").fill(email);
  await page.locator("#password").fill("testpassword123");
  await page.locator('button[type="submit"]').click();
  await expect(page).toHaveURL(/\/w\//, { timeout: 10000 });
  await page.goto(await registrationLink(email));
  await expect(page).toHaveURL("/settings/user");
  await expect(page.getByText("Email verified", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Send verification email" })).toHaveCount(0);
});

test("a link that verified another account says so to the signed-in one", async ({ page, request }) => {
  const verified = await registerUser(request, "verify-other");
  const signedIn = await registerUser(request, "verify-session");
  await gotoWithSession(page, signedIn.token, await registrationLink(verified.email));
  await expect(page.getByRole("heading", { name: "Email verified" })).toBeVisible();
  await expect(page.getByRole("status")).toHaveText(
    `This link verified the email of another account. You are signed in as ${signedIn.email}.`,
  );
  await expect(page).toHaveURL("/verify-email");
  expect((await createClient(request, verified.token).getMe()).email_verified).toBe(true);
  expect((await createClient(request, signedIn.token).getMe()).email_verified).toBeFalsy();
  await page.getByRole("link", { name: "Continue" }).click();
  await expect(page).not.toHaveURL(/verify-email/);
});

test("profile settings send a new link that verifies the email", async ({ page, request }) => {
  const { email, token } = await registerUser(request, "verify-resend");
  const first = await registrationLink(email);
  await gotoWithSession(page, token, "/settings/user");
  await expect(page.getByText("Email not verified", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Send verification email" }).click();
  await expect(page.getByRole("status")).toHaveText(`Sent a verification email to ${email}.`);
  const link = emailLink(await waitForEmail(email, 2));
  expect(link).not.toBe(first);
  await page.goto(link);
  await expect(page).toHaveURL("/settings/user");
  await expect(page.getByText("Email verified", { exact: true })).toBeVisible();
});
