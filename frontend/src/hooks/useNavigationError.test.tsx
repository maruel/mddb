// Tests that the navigation error hook reads the redirect's error code once and strips it from the URL.

import { afterEach, describe, it } from "node:test";
import { Router, Route } from "@solidjs/router";
import { cleanup, render, screen, waitFor } from "@solidjs/testing-library";
import { expect } from "@tests/expect";
import { useNavigationError } from "./useNavigationError";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", "/");
});

function mount(url: string) {
  window.history.replaceState(null, "", url);
  render(() => (
    <Router>
      <Route
        path="*"
        component={() => {
          const code = useNavigationError();
          return <p data-testid="code">{code ?? "none"}</p>;
        }}
      />
    </Router>
  ));
}

describe("useNavigationError", () => {
  it("returns the code and strips only the error parameter", async () => {
    mount("/device?error=EXPIRED&user_code=ABCD");
    expect(screen.getByTestId("code").textContent).toBe("EXPIRED");
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/device?user_code=ABCD"));
    expect(screen.getByTestId("code").textContent).toBe("EXPIRED");
  });

  it("returns null and leaves the URL without one", async () => {
    mount("/login?next=%2Fdevice");
    expect(screen.getByTestId("code").textContent).toBe("none");
    expect(window.location.pathname + window.location.search).toBe("/login?next=%2Fdevice");
  });

  it("drops an empty parameter", async () => {
    mount("/login?error=");
    expect(screen.getByTestId("code").textContent).toBe("none");
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/login"));
  });
});
