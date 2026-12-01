# Pending mddb release notes

## Features

- Go Mode glasses can jump between headings on a displayed page. A Yes gesture advances and a No gesture goes back when the connected glasses support it. Swipe to scroll the text one line at a time.
- Guests: someone outside the organization who accepts a workspace invitation joins as a guest instead of an organization member. A guest uses only the workspaces it was invited to, as an editor or viewer, and does not see the organization's settings. Guests count against a separate organization limit, `Max Guests (Org)`, not the member limit. An organization can let only its administrators invite guests. An organization administrator can make a guest a member, and an organization invitation does the same. Organization owners and administrators are notified when a guest joins a workspace.
- An open page that loses its connection for a few minutes or less catches up on the changes it missed when it reconnects, instead of reloading the workspace tree and the open document.

## Fixes

- Hosted Notion imports enforce storage limits per node, including its assets. If a limit stops an import, previously imported nodes remain available. Tables imported without views now appear in the workspace.
- Git sync refuses incoming symbolic links and submodules. History reads no longer let a commit identifier act as a git option, and asset operations keep filenames inside the selected node.
- Workspace access changes take effect on open event streams, and switching workspaces while settings load or save keeps the response with its original workspace.
- An embedded voice session ends when the login that started it signs out, is revoked, or expires, instead of running for up to two hours.
- Browser push notifications stop when the login that enabled them signs out, is revoked, or expires. After a different account signs in on the same browser, that browser receives the new account's notifications instead of the previous account's. A user can turn off only their own browser subscription.
- A proxy error after a successful write could previously cause the browser to create a duplicate page, workspace, or asset. The browser now retries writes only on an explicit rate-limit refusal with a retry delay.
- MCP write tools share the HTTP write rate limit and return structured quota and rate-limit errors. OAuth signup observes the server account limit, and storage writes check workspace, organization, and server capacity.
- The page tree stays reachable with Tab after another client deletes the page that had keyboard focus. In a table, opening a row or column menu closes an open filter panel or options editor; only one table menu or panel is open at a time.
- Changing a role no longer adds a member. Joining an organization or a workspace takes an invitation that the person accepts. Only an owner can grant the owner role, invite an owner, or change or remove an owner; an administrator could previously make itself owner. The last owner cannot step down.
- The organization member list shows each member's role; it used to show an empty role selector.
- Page history, the Git remote's last synchronization, and notification ages show the correct time; they used to read seconds as milliseconds.

## Upgrading

- For heading navigation, update the Go Mode app to a version that sends the active voice conversation with glasses input.
- Update clients that still use `/api/voicegateway/v1` to voice gateway v2 before upgrading mddb. The embedded gateway now serves v2 only.
- The embedded voice gateway requires I-JSON. Send voice messages in valid UTF-8 with unique object keys. The gateway sends empty tool-call arguments as `{}`.
- If you use browser voice with `mode = "external"` and the gateway is on a different origin from mddb, upgrade the standalone Go Mode gateway before upgrading mddb. Use a gateway release that allows `X-Request-ID` and `Idempotency-Key` in CORS preflights. With gateway v0.6.0, the browser blocks voice requests.
- Before upgrading, check that the mddb service account can read every workspace and that the data directory contains no symbolic links. An unreadable workspace prevents startup. A storage measurement failure during operation shuts the server down.
- mddb reads the JSON files in workspaces, the data directory, and the config directory more strictly. A member name must match the case mddb writes and appear once per object; mddb used to accept another case and keep the last duplicate. Before upgrading, check files that you edit by hand or receive through Git sync.
- API clients that added a member with `POST /api/v1/organizations/{orgID}/users/role` or `POST /api/v1/workspaces/{wsID}/users/role` now receive 404. Create an invitation and have the person accept it instead.
- Existing organizations admit no guests until an administrator raises `Max Guests (Org)` in the organization settings; new organizations admit 10. Until then, a workspace invitation accepted by someone outside the organization is refused, including invitations sent before the upgrade. A workspace administrator invitation is refused for anyone outside the organization: invite them as an editor or viewer, or invite them to the organization first.
- The first rewrite of a table after the upgrade can change lines whose content did not change: `<`, `>`, `&`, U+2028, and U+2029 are no longer escaped, and an empty value written as `null` becomes `[]` or `{}`.
- Every JSON API, event stream, and MCP endpoint uses `encoding/json/v2`. mddb refuses a request body whose member names differ in case from the API or repeat, that holds invalid UTF-8, or that has data after the value. Responses send empty lists and maps as `[]` and `{}` instead of `null`.
- The TypeScript SDK types each time as a `Date`; on the wire it stays a number of seconds with millisecond precision. Lists in SDK types are no longer `null`. Replace arithmetic on SDK times, such as `expires_at * 1000`, with `Date` methods.
- Durations are a number of seconds with millisecond precision too. The Notion import status replaces `duration_ms` with `duration`, and the admin request metrics replace `uptime_seconds` with `uptime`; `server_start_time` is a time like the others.
- MCP tools and resources give a node's or record's `created` and `modified` as RFC 3339 text, such as `2026-01-02T15:04:05.123Z`, instead of seconds. Their output schemas now describe these times as `date-time` strings and record, view, and relation IDs as strings, the form the tools already sent.
- A client that holds a table view revision from an earlier release gets one conflict on its next view update: the revision now hashes the `encoding/json/v2` form. Reload the view and retry.
- With `token_mode = "scoped"`, upgrade the standalone Go Mode gateway together with mddb: the voice token's `exp` is now a number, so a gateway of one version rejects tokens of the other.
- `device-login-audit.jsonl` now writes `requested_at` and `decided_at` as seconds; lines from earlier releases keep RFC 3339 strings.
- The `server` event that opens each workspace event stream now carries the required `heartbeat_interval`, the heartbeat period in seconds. The browser replaces a stream that stays silent for three periods. Read the period from this field instead of assuming 30 seconds.
- The first start discards the IP-origin cache that `server.allow_origins` uses and fetches the IP ranges again.
- The workspace event stream `GET /api/v1/workspaces/{wsID}/events` sends workspace changes as unnamed SSE messages instead of `event: workspace` frames. An `EventSource` client receives them through `onmessage` or the `message` listener; the `server`, `heartbeat`, and `access` events keep their names. The TypeScript SDK's `ws(wsID).workspaceEvents(query, handlers)` opens the stream and validates every payload.
- Each workspace event stream opens with `retry: 1000`, and each change's `id` is an opaque cursor. To resume after a dropped connection, reconnect with the `Last-Event-ID` header or the `cursor` query parameter set to the latest `change_id`. The `server` event now carries the required `change_id`, the cursor the stream starts after, and `resumed`. When `resumed` is false, refresh over REST: the server restarted, the cursor is older than the last 64 changes of the workspace, nobody watched the workspace for 5 minutes, or the user's organization membership or organization role, or a member's or guest's workspace membership, is newer than the cursor. Removing and re-adding a member, or changing a member's organization role, also ends that member's open streams with `access`, and withdraws and ends their MCP resource subscriptions as a role change does. Organization memberships record the time of their latest role change in `role_since`; rows from earlier releases have none, so mddb dates their role from `created`. A client that refreshed on every open of the stream must refresh only when `resumed` is false.
- The error code `VALIDATION_FAILED` is now `BAD_REQUEST`, and `RATE_LIMIT_EXCEEDED` is now `RATE_LIMITED`, in HTTP responses, MCP tool errors, and the `oauth_error` parameter of OAuth sign-in redirects. HTTP statuses, messages, and details stay the same. Compare error codes with the new values. The TypeScript SDK renames `ErrorCodeValidationFailed` and `ErrorCodeRateLimitExceeded` to `ErrorCodeBadRequest` and `ErrorCodeRateLimited`.

## Documentation updates

- In the `docs.mddb.app` API guide, show API times as a number of seconds with millisecond precision, such as `1700000000.123`, and the TypeScript SDK reading them as `Date`. State that the API refuses member names that differ in case or repeat.
- In `docs.mddb.app/guide/notion-import.md`, explain per-node admission, that completed nodes survive interruption, and how to interpret the retained count before retrying.
- In `guide/go-mode.md`, show MCP times as RFC 3339 text and API times as seconds.
- In `guide/github-sync.md`, document that a pull containing symbolic links or submodules is refused. In `guide/go-mode.md`, distinguish quota refusals from rate-limit refusals with a retry delay.
- In `docs.mddb.app/guide/voice.md`, state that signing out or revoking a login ends its embedded voice session.
- In `docs.mddb.app/guide/voice.md`, document the gateway-first upgrade for cross-origin browser voice. At release time, name the first published Go Mode gateway tag containing `8344f4c` in the guide and release body.
- In `docs.mddb.app/guide/voice.md`, document the v2 upgrade and the I-JSON requirement for voice messages.
- In `guide/running.md`, add the data-directory permissions and symbolic-link checks to the upgrade instructions, including the startup and runtime behavior when storage cannot be measured.
- In `guide/github-sync.md`, state that pulled `metadata.json` and `data.jsonl` files need case-sensitive, unique member names and valid UTF-8, as the workspace `AGENTS.md` describes.
- In `guide/go-mode.md`, explain heading jumps within the displayed document preview. A Yes gesture advances and a No gesture goes back when available. Describe nod and shake as examples on compatible Even G2 firmware, and explain that swipes scroll the text locally. At release time, name the first published Go Mode app release containing `8653f78` in the guide and release notes.
- In the guide page on organization members and roles, state that people join only by accepting an invitation, and that only owners manage the owner role.
- In the same page, document guests: how a workspace invitation makes one, the editor ceiling, the guest limit and its default of 0 for organizations created before this release, the setting that reserves guest invitations to organization administrators, and promotion to member.
- In the `docs.mddb.app` guides, replace the error codes `VALIDATION_FAILED` and `RATE_LIMIT_EXCEEDED` with `BAD_REQUEST` and `RATE_LIMITED`.
