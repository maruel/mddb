# Pending mddb release notes

## Features

- Voice problems state what failed and why in the account's language, such as a lost connection or a rate limit with its wait, instead of a fixed sentence or the raw error.
- **Sign in with another device** shows a QR code. Scan it with a phone camera to open the approval page with the device code filled in and checked, then tap **Approve sign-in**. A signed-out phone keeps the code through sign-in. The approval warning now reads "Never approve a code or link sent by someone else."
- The device approval page names the signed-in account, "Signed in as {name}.", or its email when the account has no name, and offers **Use another account**, which returns from sign-in with the entered or scanned code still filled in and checked for the new account. When this browser's session changed after the page loaded, the server refuses the code check or **Approve sign-in**. The page stays open: it clears the code, shows "Your account or request changed. Check the code again.", and names the current account, or shows sign-in when the browser is signed out. A sign-in or sign-out in another tab names the new account, or shows sign-in, at once; the server then refuses a code checked under the earlier account. A code from the QR address fills in once and is then removed from the address, so it is not filled in again.
- Voice settings end the **Voice** section with **Voice gateway**: the gateway's URL and the Go Mode version it runs. The embedded voice gateway serves the new `GET /api/voicegateway/v3/voice/info`.
- An email verification link reports its outcome. A browser signed in to the verified account opens profile
  settings with "Email verified"; a signed-out one sees "Email verified" and **Login**; one signed in to another
  account sees "This link verified the email of another account. You are signed in as {email}." and **Continue**. A failed link explains why, such as "This link
  expired. Links work for 24 hours." After an expired, used, incomplete, or outdated link, a signed-in account gets
  **Send verification email** beside **Continue**, and a signed-out browser signs in on the page to get it. Profile settings mark an unverified email and offer the same button. The server redirects a
  link to `/verify-email?email_verified=<user ID>`, naming the verified account, or `/verify-email?error=<code>`, with an error code such as
  `EXPIRED`; links already sent use the new page.
- Every error reads and looks the same way, in the account's language: what failed, named, then why, such as "Could not
  save the page. This workspace reached its storage limit: 1.0 GB." A failed sign-in, registration, or email verification
  link also names what failed first, such as "Could not sign in. Incorrect email or password." Causes that are not
  mddb's own use Go Mode's wording, as voice does. A rate limit says how long to wait, such as "Too many requests.
  Try again in 30 seconds." A lost connection says "Check your connection.", or "The browser is offline." when it
  is. An answer the app cannot read says "The server sent an unexpected answer." A quota names the limit it
  reached. Page and panel errors share one alert style with an icon, and their recovery button, such as **Try
  again**, sits inside the alert. A collapsed **Details** under the alert shows the error code and the server's
  message with the request ID, or the error code of a failed link, or, for an unexpected failure in the app, its
  name and message. A failed workspace save, move, or load notice now sits below the page instead of
  over its controls and names what failed, such as "Could not move the page."; a notice that has details stays
  until it is closed and shows the same **Details**, and other notices still close after a few seconds.
  **Details** shows at most 2000 characters, and looks the same in voice problems and voice settings.
- A failed browser navigation, such as an OAuth sign-in, an account link, or an email verification link, now returns
  with one query parameter, `error=<code>`, in place of `oauth_error=` and `verify_error=`. These redirects now use
  `303 See Other` to a path on the same host. A sign-in from `/verify-email` returns to `/verify-email?resend=1`,
  so a failed sign-in there is explained as a sign-in failure, not a link failure.
- A failed Git sync names the operation and its cause, such as "Could not pull. This workspace reached its storage
  limit: 1.0 GB." A merge conflict lists the conflicting pages by title, each linked to its page, and any other
  file by path; a remote branch that holds a symbolic link or
  submodule names it. A remote that refuses the sync or cannot be reached, and a conflict, keep the Git output under
  **Details**. The sync status and Git remote responses report `last_sync_failure` (`operation`, `code`,
  `details`, `output`) in place of `last_sync_error`. A failure recorded by an earlier release shows only its status
  badge until the next sync. The push and pull routes now answer a refused or unreachable remote with
  `502 REMOTE_FAILED`, a merge conflict with `409 CONFLICT` and its `pages` and `files`, and a link or submodule with
  `422 UNSUPPORTED_CONTENT` and its `path`, instead of `500 INTERNAL_ERROR`.
- The embedded voice gateway serves Go Mode voice gateway v3 at `/api/voicegateway/v3/voice/` in place of v2,
  and browser and Android voice speak v3. Gateway voice calls the read-only workspace tools, such as `node_read` and
  `records_query`, without holding the reply: the model may keep speaking while they run, and a call it cancels
  closes its MCP request. Write tools and `node_show_on_glasses`, which changes what the glasses show, still hold
  the reply.
- Embedded voice offers **MOSS-Live** when `MOSS_API_KEY` is set. A copied `voice-choices.toml` adds the
  `[[realtime]]` entry with `provider = "moss"` to offer it.
- Voice instructions end with the session language named in English for both sides, such as "The user speaks
  Canadian French. Reply in Canadian French." for `fr-CA`.
- During Android voice, phone notifications posted since the conversation began reach the model as silent context. The embedded voice gateway's activity log keeps them for 90 days.

## Upgrading

- OAuth sign-in moved out of the versioned API to the same layout as caic: a browser starts at `/auth/{provider}/start` and the provider returns to `/auth/{provider}/callback`. `/api/v1/auth/oauth/{provider}` and `/api/v1/auth/oauth/{provider}/callback` are gone, with no redirect. Before upgrading, add the new redirect address to each OAuth app, where `<base_url>` is `server.base_url`: Google, `<base_url>/auth/google/callback`, under Authorized redirect URIs of the OAuth 2.0 Client ID; Microsoft, `<base_url>/auth/microsoft/callback`, under the app registration's Web redirect URIs; GitHub, `<base_url>/auth/github/callback`, as an Authorization callback URL of the OAuth App. Remove the old `/api/v1/auth/oauth/{provider}/callback` address after the upgrade. A sign-in started before the upgrade fails; sign in again. `POST /api/mddb/v1/auth/oauth/link` and `/unlink` keep their behavior under the new API prefix.
- Device sign-in moved to Go Mode's `/api/devicelogin/v1/` routes: `start`, `poll`, `lookup`, and `approve`. `/api/v1/auth/device/*` and `/api/v1/auth/browser/device/poll` are gone, and `poll` returns the user and sets the HttpOnly session cookie; no route returns the session token in the body. A browser still showing a device sign-in or approval page from before the upgrade fails until it reloads.
- mddb serves its API under `/api/mddb/v1/` in place of `/api/v1/`, matching caic's `/api/caic/v2/`. The old prefix
  is gone, with no redirect. OAuth `/auth/{provider}/start` and `/callback`, `/assets/`, and `/.well-known/gomode.json`
  stay where they are, so OAuth apps keep their redirect addresses, and Go Mode finds the MCP and voice token
  endpoints through discovery. Session cookies use `Path=/` and stay valid. Before upgrading:
  - Change each GitHub webhook's payload URL to `<base_url>/api/mddb/v1/webhooks/github`.
  - Point reverse proxy health checks at `/api/mddb/v1/health`, as `contrib/mddb.caddyfile` does.
  - Move scripts and API clients to the new prefix; the TypeScript SDK under `sdk/mddb/ts/v1` already uses it.
  - Expect email verification links sent before the upgrade to return 404; request a new one with
    `POST /api/mddb/v1/auth/email/send-verification`. A browser tab opened before the upgrade fails until it reloads.
- Building mddb now requires Go 1.27.5 or later. Upgrade the Go toolchain if automatic downloads are disabled.
- If you maintain a custom `voice-choices.toml`, copy the new `[[realtime]]` entries from Go Mode to offer
  `gpt-live`, `gemini-live-1`, `gemini-live-duplex`, and `qwen-audio-live` (and `media = "provider"` for direct provider media).
- Typed JSON API routes and embedded voice ticket requests (`POST /voice/session/ticket`) return 415 for a body with an unsupported
  `Content-Type`, or 406 if `Accept` excludes JSON. Send `Content-Type: application/json` with JSON bodies
  and allow `application/json` in `Accept`. Workspace event streams accept `text/event-stream`. Clients
  may omit `Accept` to use each route's default, and JSON bodies still work without `Content-Type`.
  Embedded voice info and choices also return 406 if `Accept` excludes JSON.
- Browser and Android voice need a gateway that serves v3. With `voice-gateway.mode = "external"`,
  upgrade that gateway to the Go Mode release this mddb pins before or with mddb: a gateway from Go Mode v0.7.1 or
  earlier serves only v2, and voice fails to connect to it.
- mddb serves only voice gateway v3: the embedded gateway no longer serves `/api/voicegateway/v2/voice/`.
  Go Mode Android APKs released before v3, v0.7.1 and earlier, fail voice until updated; update the app. To move another v2
  client to v3, switch the route prefix to `/api/voicegateway/v3/voice/` and open sessions on the
  control WebSocket with the `gomode.session.v3` subprotocol, stop a call on `tool.cancel`, and stop reading
  `interrupted.source`.
- The voice gateway no longer sends a model provider's API key when a redirect leaves the scheme, host, or port of
  the request. If a model's `server` in `voice-choices.toml` is an `http://` URL that redirects to `https://`, set
  the `https://` URL.

## Fixes

- Settings fit a phone. When the tabs of workspace, organization, or server settings do not fit on one line, they
  become one menu that shows the current tab. The Git remote of a workspace stacks its URL, branch, status, last
  sync, and actions instead of overflowing the screen.
- Profile settings list sessions as rows: the device on one line, "This device" on the current session, and
  **Sign out session** beside it, or below it on a narrow screen.
- Open voice settings leave the app half the window, so the sidebar's page tree keeps its rows on a laptop-height
  screen, such as 1280×800, instead of a strip that showed two of them.
- Member tables keep each role on whole words beside a long email, such as "Administrateur", instead of breaking it
  mid-word.
- The Git remote's **Push to remote** and **Pull from remote** show an upload and a download arrow instead of two
  near-identical clouds.
- The slash command menu opens only when you type "/". A menu you closed, with Escape or by clicking elsewhere, stays closed when the cursor returns to its "/" text, so **Enter** starts a new line there instead of running a command, such as creating a subpage.
- MCP clients see that mddb's tools reach only the workspace, and that only `node_update` can destroy content. Every tool now sends `openWorldHint: false`, and `page_create`, `table_create`, `node_append`, `workspace_select`, and `node_show_on_glasses` send `destructiveHint: false`; `node_update` sends `destructiveHint: true`. MCP reads a missing hint as `true`, so clients that confirm destructive or open-world calls stop asking for these tools.
- Embedded voice on a native llama.cpp realtime or OpenAI Realtime choice connects when the client shows reasoning. Setup failed with `unsupported llama.cpp realtime option genai.ReasoningOutput`; the session now connects without reasoning, which these backends do not produce.
- OpenAI Realtime voice lists no longer mark `alloy` as the default voice; the provider picks it.
- A voice request to a model provider fails at once when the provider's `Retry-After` exceeds the 60-second retry
  budget or the request deadline, instead of sleeping first.
- OAuth sign-in and email verification links now count against the per-IP rate limits.
  `/auth/{provider}/callback` and `/api/mddb/v1/auth/email/verify` each cost one authentication attempt, as a password
  login does, and `/auth/{provider}/start` costs one unauthenticated read. Over the limit, they redirect back into
  the app as their other failures do, with `Retry-After`: the page that started a sign-in or link shows "Too many
  sign-in attempts from this network. Wait a minute and try again.", and a verification link shows "Too many
  attempts from this network. Wait a minute and open the link again."

## Documentation updates

- Every guide page: replace the `/api/v1/` prefix of each API path with `/api/mddb/v1/`, such as the GitHub
  webhook address `<base_url>/api/mddb/v1/webhooks/github` and the health check `/api/mddb/v1/health`.
- Configuration guide: show each OAuth provider's redirect address as `<base_url>/auth/{provider}/callback`, such as `<base_url>/auth/google/callback`, wherever it lists `/api/v1/auth/oauth/{provider}/callback`.
