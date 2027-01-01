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
  // scripts/tour_video.py renders the product tour, which takes minutes and tests nothing.
  testIgnore: process.env.MDDB_TOUR_DIR ? undefined : "product-tour.spec.ts",
  // Runs after webServer starts, so it registers the server's first account.
  globalSetup: "./e2e/global-setup.ts",
  fullyParallel: true,
  // 33% floors to 1 worker on 4-vCPU CI runners. Without screencasts on 4 CPUs of
  // an i7-13700, the suite takes 232 s with 2 workers, 172 s with 3, and 209 s with 4.
  // TODO: compare the test-e2e step of hosted runs with its 356 s median at 2
  // workers, and return to 2 if 3 is no faster. With screencasts on, hosted runs
  // took as long with 3 workers, because the server requests slowed down.
  workers: process.env.CI ? 3 : "33%",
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
    // Traces keep actions, DOM snapshots, console, and network. Screencasts add
    // 16% to the suite's time, since every test records before it can fail.
    trace: { mode: "retain-on-failure", screenshots: false },
  },
  projects: [
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"], channel: "chrome" },
    },
  ],
  // Start the server before running tests with isolated test data directory.
  // Run through `make test-e2e [FILES=e2e/file.spec.ts[:LINE]]`, which rebuilds
  // the embedded frontend first; a direct run refuses a stale build.
  // scripts/run-dev.py --fake builds with the e2e tag (fake OAuth providers, an
  // email outbox, a raised user quota, and a 10000x rate-limit multiplier) and
  // writes a temporary config, never an environment variable. Server logs are
  // captured to data-e2e/server.log (copied to report by make test-e2e).
  webServer: {
    command: `uv run --locked python scripts/clean_data_e2e.py && uv run --locked python scripts/run-dev.py --http :${port} --data-dir ./data-e2e --fake > ./data-e2e/server.log 2>&1`,
    url: `${baseURL}/api/mddb/v1/health`,
    reuseExistingServer: false, // Always start fresh so the server uses this config's settings
    // run-dev.py compiles the server within this limit, after downloading modules
    // when the Go cache is cold. A server that exits fails the run at once.
    timeout: 180_000,
    // Playwright kills the process group with SIGKILL by default, which skips
    // run-dev.py's cleanup and leaves its temporary config directory behind.
    gracefulShutdown: { signal: "SIGTERM", timeout: 5000 },
  },
});
