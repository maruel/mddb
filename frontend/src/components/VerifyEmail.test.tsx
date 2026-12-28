// Tests the verification link outcome page for signed-in and signed-out browsers.

import { defaultErrorMessages } from "@gomodedev/gomode/web/ErrorMessages";
import { afterEach, describe, it } from "node:test";
import { createSignal } from "solid-js";
import { Router, Route } from "@solidjs/router";
import { cleanup, render, screen, waitFor, within } from "@solidjs/testing-library";
import { expect } from "@tests/expect";
import { wireResponse } from "@tests/wire";
import type { UserResponse } from "@sdk/types.gen";
import { AuthContext, type AuthContextValue } from "../contexts/AuthContext";
import { createApi } from "../useApi";
import { I18nProvider } from "../i18n";
import VerifyEmail from "./VerifyEmail";

const fetchOriginal = globalThis.fetch;
afterEach(() => {
  cleanup();
  globalThis.fetch = fetchOriginal;
  window.history.replaceState(null, "", "/");
});

const account: UserResponse = {
  id: "user",
  email: "user@example.test",
  name: "User",
  session_id: "session",
  settings: { theme: "light", language: "en" },
  created: new Date(1000),
  modified: new Date(1000),
  organizations: [],
  workspaces: [],
};

// Renders the page at url for signedIn, or signed out when null.
function mount(url: string, signedIn: UserResponse | null) {
  const client = createApi(undefined, "session");
  const [user, setUser] = createSignal<UserResponse | null>(signedIn);
  const auth: AuthContextValue = {
    user,
    identity: () => 1,
    ready: () => true,
    frontendIdentity: () => null,
    api: () => client,
    wsApi: () => null,
    orgApi: () => null,
    login: setUser,
    setUser,
    logout: async () => undefined,
    refreshUser: async () => undefined,
  };
  globalThis.fetch = async () => wireResponse({ providers: ["google"] });
  window.history.replaceState(null, "", url);
  render(() => (
    <Router>
      <Route
        path="/verify-email"
        component={() => (
          <I18nProvider>
            <AuthContext.Provider value={auth}>
              <VerifyEmail />
            </AuthContext.Provider>
          </I18nProvider>
        )}
      />
      <Route path="/" component={() => <p>Home</p>} />
      <Route path="/settings/user" component={() => <p>Profile</p>} />
    </Router>
  ));
}

describe("VerifyEmail", () => {
  it("confirms a verified email to a signed-out browser and drops the outcome from the URL", async () => {
    mount("/verify-email?email_verified=user", null);
    await screen.findByRole("heading", { name: "Email verified" });
    expect(screen.getByRole("link", { name: "Login" }).getAttribute("href")).toBe("/login");
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/verify-email"));
  });

  it("takes the verified account to profile settings to confirm the verification", async () => {
    mount("/verify-email?email_verified=user", { ...account, email_verified: true });
    await screen.findByText("Profile");
    // The router renders the destination before it commits the location.
    await waitFor(() =>
      expect(window.location.pathname + window.location.search).toBe("/settings/user?email_verified=true"),
    );
  });

  it("tells another signed-in account that the link verified a different account", async () => {
    mount("/verify-email?email_verified=other", account);
    await screen.findByRole("heading", { name: "Email verified" });
    expect(screen.getByRole("status").textContent).toBe(
      "This link verified the email of another account. You are signed in as user@example.test.",
    );
    expect(screen.getByRole("link", { name: "Continue" }).getAttribute("href")).toBe("/");
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/verify-email"));
    expect(screen.queryByText("Profile")).toBeNull();
  });

  it("offers a signed-in account a new link after an expired one", async () => {
    mount("/verify-email?error=EXPIRED", account);
    await waitFor(() =>
      expect(
        within(screen.getByRole("alert")).getByText(
          "Could not verify the email. This link expired. Links work for 24 hours.",
        ),
      ).toBeInTheDocument(),
    );
    screen.getByRole("button", { name: "Send verification email" });
    expect(screen.getByRole("link", { name: "Continue" }).getAttribute("href")).toBe("/");
    await waitFor(() => expect(window.location.search).toBe(""));
  });

  it("asks a signed-out browser to sign in and returns to the outcome", async () => {
    mount("/verify-email?error=NOT_FOUND", null);
    await waitFor(() =>
      expect(
        within(screen.getByRole("alert")).getByText(
          "Could not verify the email. This link is invalid or was already used.",
        ),
      ).toBeInTheDocument(),
    );
    screen.getByText("Sign in to get a new verification email.");
    const provider = await screen.findByRole("link", { name: /google/i });
    expect(provider.getAttribute("href")).toBe(
      `/auth/google/start?next=${encodeURIComponent("/verify-email?resend=1")}`,
    );
  });

  it("explains a failed sign-in on return as a sign-in failure, not a link failure", async () => {
    mount("/verify-email?resend=1&error=EXPIRED", null);
    await waitFor(() =>
      expect(
        within(screen.getByRole("alert")).getByText(
          "Could not sign in. Sign-in timed out or started in another browser. Try again.",
        ),
      ).toBeInTheDocument(),
    );
    screen.getByText("Sign in to get a new verification email.");
    await screen.findByRole("link", { name: /google/i });
    expect(screen.queryByText("This link expired. Links work for 24 hours.")).toBeNull();
    await waitFor(() => expect(window.location.search).toBe("?resend=1"));
  });

  it("offers a new link after a successful sign-in", async () => {
    mount("/verify-email?resend=1", account);
    await screen.findByRole("button", { name: "Send verification email" });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("reports an already verified account instead of offering a new link", async () => {
    mount("/verify-email?error=NOT_FOUND", { ...account, email_verified: true });
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("user@example.test is already verified."));
    expect(screen.queryByRole("button", { name: "Send verification email" })).toBeNull();
  });

  it("asks to retry a rate-limited link later without a new link", async () => {
    mount("/verify-email?error=RATE_LIMITED", account);
    await waitFor(() =>
      expect(
        within(screen.getByRole("alert")).getByText(
          `Could not verify the email. ${defaultErrorMessages.errorRateLimited}`,
        ),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByRole("button", { name: "Send verification email" })).toBeNull();
    screen.getByRole("link", { name: "Continue" });
  });

  it("explains a code without a verification override generally", async () => {
    mount("/verify-email?error=INTERNAL_ERROR", null);
    await waitFor(() =>
      expect(
        within(screen.getByRole("alert")).getByText(`Could not verify the email. ${defaultErrorMessages.errorServer}`),
      ).toBeInTheDocument(),
    );
  });

  it("leaves a page without an outcome", async () => {
    mount("/verify-email", null);
    await screen.findByText("Home");
  });
});
