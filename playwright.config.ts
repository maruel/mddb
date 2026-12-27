// Configures the complete browser suite against one isolated real backend.
import { defineConfig, devices } from "@playwright/test";
import { staleBundle } from "./scripts/frontend_bundle";

// Workers reload this config; the runner process checks once.
if (process.env.TEST_WORKER_INDEX === undefined) {
  const stale = staleBundle(import.meta.dirname);
  if (stale !== null)
    throw new Error(`Stale frontend bundle: ${stale}. Rebuild with make frontend-build or make test-e2e.`);
}

// Worktrees on one machine run their suites at once by setting distinct ports.
const port = process.env.MDDB_E2E_PORT ?? "8080";
const baseURL = `http://localhost:${port}`;

export default defineConfig({
  testDir: "./e2e",
  // Runs after webServer starts, so it registers the server's first account.
  globalSetup: "./e2e/global-setup.ts",
  fullyParallel: true,
  // 33% floors to 1 worker on 4-vCPU CI runners, while 3 workers saturate the
  // 4 vCPUs with Chrome and slow server/Git requests ~2.5x; 2 is the sweet spot.
  workers: process.env.CI ? 2 : "33%",
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: [
    ["html", { open: "never" }],
    ["json", { outputFile: "playwright-report/results.json" }],
  ],
  use: {
    baseURL,
    // Block the PWA service worker so page.route() never races against sw.js
    // interception or background asset precaching; extension-based zoom/font
    // tests launch their own persistent contexts with service workers allowed.
    serviceWorkers: "block",
    trace: "retain-on-failure",
  },
  projects: [
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"], channel: "chrome" },
    },
  ],
  // Start the server before running tests with isolated test data directory.
  // Run through `make test-e2e [SPEC=e2e/file.spec.ts[:LINE]]`, which rebuilds
  // the embedded frontend first; a direct run refuses a stale build.
  // scripts/run-dev.py --fake builds with the e2e tag (fake OAuth providers, an
  // email outbox, a raised user quota, and a 10000x rate-limit multiplier) and
  // writes a temporary config, never an environment variable. Server logs are
  // captured to data-e2e/server.log (copied to report by make e2e).
  webServer: {
    command: `uv run --locked python scripts/clean_data_e2e.py && uv run --locked python scripts/run-dev.py --http :${port} --data-dir ./data-e2e --fake > ./data-e2e/server.log 2>&1`,
    url: `${baseURL}/api/mddb/v1/health`,
    reuseExistingServer: false, // Always start fresh so the server uses this config's settings
    // `go run` compiles the server within this limit, after downloading modules
    // when the Go cache is cold. A server that exits fails the run at once.
    timeout: 180_000,
    // Playwright kills the process group with SIGKILL by default, which skips
    // run-dev.py's cleanup and leaves its temporary config directory behind.
    gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
  },
});
