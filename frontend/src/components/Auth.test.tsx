// Tests for the Auth component.
import { describe, it, beforeEach, afterEach } from "node:test";
import { expect, vi } from "@tests/expect";
import { wireResponse } from "@tests/wire";
import { render, screen, fireEvent, waitFor, cleanup } from "@solidjs/testing-library";
import type { JSX } from "solid-js";
import { Router, Route } from "@solidjs/router";
import Auth from "./Auth";
import { I18nProvider } from "../i18n";
import type { UserResponse, ErrorResponse, ProvidersResponse } from "@sdk/types.gen";

const providers: ProvidersResponse = { providers: ["google", "microsoft"] };

// Mock fetch
const mockFetch = vi.fn<typeof globalThis.fetch>();

// Note: @solidjs/router uses browser's History API directly.
// We spy on history methods but don't mock them since the router needs real navigation.
const historyPushStateSpy = vi.spyOn(window.history, "pushState");

function renderWithProviders(component: () => JSX.Element) {
  return render(() => (
    <Router>
      <Route path="*" component={() => <I18nProvider>{component()}</I18nProvider>} />
    </Router>
  ));
}

describe("Auth", () => {
  const mockOnLogin = vi.fn();

  beforeEach(() => {
    cleanup();
    vi.clearAllMocks();
    vi.stubGlobal("fetch", mockFetch);
    mockFetch.mockReset();
    historyPushStateSpy.mockClear();
    // Default mock for providers endpoint (called on component mount)
    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      throw new Error(`Unexpected fetch to ${String(url)}`);
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("renders login form by default", async () => {
    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
      expect(screen.getByLabelText(/password/i)).toBeTruthy();
    });

    // Name field should not be visible in login mode
    expect(screen.queryByLabelText(/^name$/i)).toBeFalsy();
  });

  it("switches to register form when clicking register link", async () => {
    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByText(/register/i)).toBeTruthy();
    });

    // Find and click the register button/link
    const registerButtons = screen.getAllByText(/register/i);
    const toggleButton = registerButtons.find(
      (el) => el.tagName.toLowerCase() === "button" && el.getAttribute("type") === "button",
    );
    if (toggleButton) {
      fireEvent.click(toggleButton);
    }

    await waitFor(() => {
      // Name field should now be visible
      expect(screen.getByLabelText(/^name$/i)).toBeTruthy();
    });
  });

  it("handles successful login", async () => {
    const mockUser: UserResponse = {
      id: "user-1",
      email: "test@example.com",
      name: "Test User",
      settings: { theme: "light", language: "en" },
      created: new Date(1704067200 * 1000),
      modified: new Date(1704067200 * 1000),
    };

    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      if (url === "/api/mddb/v1/auth/browser/login") {
        return wireResponse(mockUser);
      }
      throw new Error(`Unexpected fetch to ${String(url)}`);
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
    });

    // Fill in the form
    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "test@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "password123" },
    });

    // Submit the form
    const submitButton = screen.getByRole("button", { name: /login/i });
    fireEvent.click(submitButton);

    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith("/api/mddb/v1/auth/browser/login", {
        method: "POST",
        headers: expect.objectContaining({ "Content-Type": "application/json", "Idempotency-Key": expect.any(String) }),
        body: JSON.stringify({ email: "test@example.com", password: "password123" }),
        signal: expect.any(AbortSignal),
      });
    });

    await waitFor(() => {
      expect(mockOnLogin).toHaveBeenCalledWith(mockUser);
    });
  });

  it("handles login error", async () => {
    const errorResponse: ErrorResponse = {
      error: {
        code: "UNAUTHORIZED",
        message: "Invalid credentials",
      },
    };

    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      if (url === "/api/mddb/v1/auth/browser/login") {
        return wireResponse(errorResponse, { status: 401 });
      }
      throw new Error(`Unexpected fetch to ${String(url)}`);
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
    });

    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "test@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "wrongpassword" },
    });

    const submitButton = screen.getByRole("button", { name: /login/i });
    fireEvent.click(submitButton);

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toBe("Incorrect email or password.");
    });

    expect(mockOnLogin).not.toHaveBeenCalled();
  });

  it("handles network error", async () => {
    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      throw new Error("Network error");
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
    });

    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "test@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "password123" },
    });

    const submitButton = screen.getByRole("button", { name: /login/i });
    fireEvent.click(submitButton);

    await waitFor(() => {
      expect(screen.getByText(/error occurred/i)).toBeTruthy();
    });

    expect(mockOnLogin).not.toHaveBeenCalled();
  });

  describe("registration rejection", () => {
    const cases: Array<{ name: string; status: number; body: ErrorResponse; want: string }> = [
      {
        name: "explains the password rules",
        status: 400,
        body: {
          error: { code: "INVALID_FORMAT", message: "password: must contain at least one letter and one digit" },
          details: { field: "password" },
        },
        want: "Use at least 8 characters, with a letter and a digit.",
      },
      {
        name: "explains an email already in use",
        status: 409,
        body: { error: { code: "EMAIL_IN_USE", message: "User already exists" } },
        want: "An account already uses this email.",
      },
    ];
    for (const tc of cases) {
      it(tc.name, async () => {
        mockFetch.mockImplementation(async (url) => {
          if (url === "/api/mddb/v1/auth/providers") return wireResponse(providers);
          if (url === "/api/mddb/v1/auth/browser/register") {
            return wireResponse(tc.body, { status: tc.status });
          }
          throw new Error(`Unexpected fetch to ${String(url)}`);
        });
        renderWithProviders(() => <Auth onLogin={mockOnLogin} />);
        await waitFor(() => {
          expect(screen.getByLabelText(/email/i)).toBeTruthy();
        });
        fireEvent.click(screen.getByRole("button", { name: /register/i }));
        await waitFor(() => {
          expect(screen.getByLabelText(/name/i)).toBeTruthy();
        });
        fireEvent.input(screen.getByLabelText(/name/i), { target: { value: "New User" } });
        fireEvent.input(screen.getByLabelText(/email/i), { target: { value: "new@example.com" } });
        fireEvent.input(screen.getByLabelText(/password/i), { target: { value: "password" } });
        fireEvent.click(screen.getByRole("button", { name: /^register$/i }));

        await waitFor(() => {
          expect(screen.getByRole("alert").textContent).toBe(tc.want);
        });
        expect(mockOnLogin).not.toHaveBeenCalled();
      });
    }
  });

  it("handles successful registration", async () => {
    const mockUser: UserResponse = {
      id: "user-1",
      email: "new@example.com",
      name: "New User",
      settings: { theme: "light", language: "en" },
      created: new Date(1704067200 * 1000),
      modified: new Date(1704067200 * 1000),
    };

    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      if (url === "/api/mddb/v1/auth/browser/register") {
        return wireResponse(mockUser);
      }
      throw new Error(`Unexpected fetch to ${String(url)}`);
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByText(/register/i)).toBeTruthy();
    });

    // Switch to register mode
    const registerButtons = screen.getAllByText(/register/i);
    const toggleButton = registerButtons.find(
      (el) => el.tagName.toLowerCase() === "button" && el.getAttribute("type") === "button",
    );
    if (toggleButton) {
      fireEvent.click(toggleButton);
    }

    await waitFor(() => {
      expect(screen.getByLabelText(/^name$/i)).toBeTruthy();
    });

    // Fill in the registration form
    fireEvent.input(screen.getByLabelText(/^name$/i), {
      target: { value: "New User" },
    });
    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "new@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "newpassword123" },
    });

    // Submit the form - find the submit button
    const submitButtons = screen.getAllByRole("button");
    const submitButton = submitButtons.find((btn) => btn.getAttribute("type") === "submit");
    if (submitButton) {
      fireEvent.click(submitButton);
    }

    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith("/api/mddb/v1/auth/browser/register", {
        method: "POST",
        headers: expect.objectContaining({ "Content-Type": "application/json", "Idempotency-Key": expect.any(String) }),
        body: JSON.stringify({
          email: "new@example.com",
          password: "newpassword123",
          name: "New User",
        }),
        signal: expect.any(AbortSignal),
      });
    });
  });

  it("shows OAuth login buttons", async () => {
    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByText(/google/i)).toBeTruthy();
      expect(screen.getByText(/microsoft/i)).toBeTruthy();
    });

    // Check OAuth links
    const googleLink = screen.getByText(/google/i);
    expect(googleLink.getAttribute("href")).toBe("/auth/google/start");

    const microsoftLink = screen.getByText(/microsoft/i);
    expect(microsoftLink.getAttribute("href")).toBe("/auth/microsoft/start");
  });

  describe("provider sign-in failure", () => {
    afterEach(() => {
      window.history.replaceState(null, "", "/");
    });

    it("explains the code and drops it from the URL", async () => {
      window.history.replaceState(null, "", "/device?oauth_error=EXPIRED&user_code=ABCD");
      renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

      await waitFor(() => {
        expect(screen.getByRole("alert").textContent).toBe(
          "Sign-in timed out or started in another browser. Try again.",
        );
      });
      expect(window.location.pathname + window.location.search).toBe("/device?user_code=ABCD");
    });

    it("explains a refused account", async () => {
      window.history.replaceState(null, "", "/login?oauth_error=QUOTA_EXCEEDED");
      renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

      await waitFor(() => {
        expect(screen.getByRole("alert").textContent).toBe(
          "This server has reached its account limit. Ask its administrator to raise it.",
        );
      });
    });

    it("explains a rate-limited sign-in", async () => {
      window.history.replaceState(null, "", "/device?oauth_error=RATE_LIMITED&user_code=ABCD");
      renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

      await waitFor(() => {
        expect(screen.getByRole("alert").textContent).toBe(
          "Too many sign-in attempts from this network. Wait a minute and try again.",
        );
      });
    });

    it("explains an unknown code generically", async () => {
      window.history.replaceState(null, "", "/login?oauth_error=INTERNAL_ERROR");
      renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

      await waitFor(() => {
        expect(screen.getByRole("alert").textContent).toBe("Sign-in failed. Try again.");
      });
    });

    it("clears the explanation on the next attempt", async () => {
      window.history.replaceState(null, "", "/login?oauth_error=OAUTH_ERROR");
      mockFetch.mockImplementation(async (url) => {
        if (url === "/api/mddb/v1/auth/providers") {
          return wireResponse(providers);
        }
        return new Promise(() => {});
      });
      renderWithProviders(() => <Auth onLogin={mockOnLogin} />);
      await waitFor(() => {
        expect(screen.getByRole("alert")).toBeTruthy();
      });

      fireEvent.input(screen.getByLabelText(/email/i), { target: { value: "test@example.com" } });
      fireEvent.input(screen.getByLabelText(/password/i), { target: { value: "password123" } });
      fireEvent.click(screen.getByRole("button", { name: /login/i }));

      await waitFor(() => {
        expect(screen.queryByRole("alert")).toBeNull();
      });
    });
  });

  it("shows privacy policy link", async () => {
    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByText(/privacy/i)).toBeTruthy();
    });

    // Verify the privacy link is rendered with correct href
    const privacyLink = screen.getByText(/privacy/i);
    expect(privacyLink.getAttribute("href")).toBe("/privacy");
    // Note: Clicking triggers browser navigation which is covered by e2e tests
  });

  it("disables submit button while loading", async () => {
    // Make login fetch hang
    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      // Make login request hang
      return new Promise(() => {});
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
    });

    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "test@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "password123" },
    });

    const submitButton = screen.getByRole("button", { name: /login/i });
    fireEvent.click(submitButton);

    await waitFor(() => {
      expect(submitButton).toHaveProperty("disabled", true);
    });
  });

  it("handles response without token or user", async () => {
    mockFetch.mockImplementation(async (url) => {
      if (url === "/api/mddb/v1/auth/providers") {
        return wireResponse(providers);
      }
      if (url === "/api/mddb/v1/auth/browser/login") {
        return wireResponse({});
      }
      throw new Error(`Unexpected fetch to ${String(url)}`);
    });

    renderWithProviders(() => <Auth onLogin={mockOnLogin} />);

    await waitFor(() => {
      expect(screen.getByLabelText(/email/i)).toBeTruthy();
    });

    fireEvent.input(screen.getByLabelText(/email/i), {
      target: { value: "test@example.com" },
    });
    fireEvent.input(screen.getByLabelText(/password/i), {
      target: { value: "password123" },
    });

    const submitButton = screen.getByRole("button", { name: /login/i });
    fireEvent.click(submitButton);

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toBe("An unexpected error occurred");
    });

    expect(mockOnLogin).not.toHaveBeenCalled();
  });
});
