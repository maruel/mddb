# E2E testing guidelines and best practices for Playwright tests

## Running

`make test-e2e` rebuilds the embedded frontend, builds the server with the `e2e` build tag, cleans `data-e2e/`,
starts it, and runs every spec in parallel; it is the only e2e gate. Rebuilding first is why a committed
`backend/frontend/dist` snapshot never serves superseded browser code here. The tag raises every rate limit
10000x, because the suite registers a fresh account per test and would otherwise exhaust the production auth
tier. Tests have zero retries, so they must be deterministic. Iterate on one test with
`make test-e2e FILES=e2e/file.spec.ts:LINE`; it rebuilds the frontend and skips the tagged Go tests and the
saved-data check. Add `PLAYWRIGHT_ARGS="--trace on"` to record a trace, or `PLAYWRIGHT_ARGS=--ui` for
interactive UI mode. A bare `pnpm exec playwright test` refuses to start when the embedded frontend is older
than its sources. The server listens on port 8080; set `MDDB_E2E_PORT` to run suites from several worktrees at
once.

The `e2e` build tag also swaps the OAuth providers for fakes that log in deterministic accounts, raises the
server user quota so every spec can register its own user, and appends every email to `data-e2e/outbox.jsonl`
instead of sending it, so specs follow the links of verification emails. A binary built without the tag has none
of it, so `make build` and `make test` keep production behavior.

## Documentation captures

`docs-screenshots.spec.ts` owns the website scenes, and `demo-workspace.ts` the sample workspace that they share with
the product tour. `make screenshots-update` writes
`screenshots/docs/<name>-light.webp` and `screenshots/docs/<name>-dark.webp` for each scene. It captures both
schemes on the same page, then repeats on a fresh server. The pairs must have matching dimensions and
each image must match its second capture pixel for pixel. Commit the generated lossless WebP files.
Fonts and the Chrome build change pixels, so use captures from this container. Failed captures stay in
`test-results/docs-screenshots/`. At release preparation, stage the referenced images on the docs branch with
`uv run --locked python scripts/publish_screenshots.py ../docs.mddb.app`.

## Product tour video

`uv run --locked python scripts/tour_video.py <directory>` renders the tour into a directory, such as the website's
`public/videos`, in landscape and in portrait for phones, each in both themes; add `--draft` for quick previews. Do
not commit videos here. Change the story in `product-tour.spec.ts`, and the camera, cursor, caption styling, and
phone frame in `tour.ts`. The suite skips the tour. It starts its own e2e server, so it cannot run beside
`make test-e2e` on the same port.

Run one video encoder at a time, in the script and by hand: each AV1 encoder takes gigabytes of memory, and several
at once run the machine out of it.

## Helpers

Import `test`, `expect`, and helpers from `./helpers`:

- `registerUser(request, prefix)` creates an isolated user and returns `{ email, token }`. Every test registers
  its own user through it; it retries on 429.
- `waitForEmail(address, count)` waits until `count` emails reached the address and returns the latest;
  `emailLink(email)` returns its only link. Registration sends the first verification email.
- `createClient(request, token)` returns the typed SDK client. Use it for all API calls instead of raw
  `request.get` or `request.post`, so tests share the backend's generated contracts.
- `gotoWithSession(page, token, path?)` installs a normal API-issued credential as an HttpOnly Secure
  host cookie for unrelated UI setup. Authentication tests must exercise the actual browser login routes.
- `waitForWorkspace(page)` waits for the usable workspace tree and returns its ID.
- `switchToMarkdownMode`, `getEditorContent`, and `fillEditorContent` drive the editor.
- The `takeScreenshot` fixture captures images. Declare a test that uses it with `{ tag: "@screenshot" }`.

## App Behavior

- Open the app with `gotoWithSession(page, token)`, then call `waitForWorkspace(page)` before workspace interactions.
- Autosave runs 2 s after the last edit, or at once when the user opens another node. Poll the API with
  `expect(...).toPass()` to observe the save.
- Sidebar nodes carry `data-testid="sidebar-node-<id>"`. Their `delete-node-button` appears on hover.
- Timeouts: 15 s for the first sidebar load, 10 s for URL changes, 5 s for other elements and polling.
