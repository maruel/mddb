# Pending mddb release notes

## Features

- Go Mode glasses can jump between headings on a displayed page. A Yes gesture advances and a No gesture goes back when the connected glasses support it. Swipe to scroll the text one line at a time.

## Fixes

- Hosted Notion imports enforce storage limits per node, including its assets. If a limit stops an import, previously imported nodes remain available. Tables imported without views now appear in the workspace.
- Git sync refuses incoming symbolic links and submodules. History reads no longer let a commit identifier act as a git option, and asset operations keep filenames inside the selected node.
- Workspace access changes take effect on open event streams, and switching workspaces while settings load or save keeps the response with its original workspace.
- An embedded voice session ends when the login that started it signs out, is revoked, or expires, instead of running for up to two hours.
- Browser push notifications stop when the login that enabled them signs out, is revoked, or expires. After a different account signs in on the same browser, that browser receives the new account's notifications instead of the previous account's. A user can turn off only their own browser subscription.
- A proxy error after a successful write could previously cause the browser to create a duplicate page, workspace, or asset. The browser now retries writes only on an explicit rate-limit refusal with a retry delay.
- MCP write tools share the HTTP write rate limit and return structured quota and rate-limit errors. OAuth signup observes the server account limit, and storage writes check workspace, organization, and server capacity.
- The page tree stays reachable with Tab after another client deletes the page that had keyboard focus. In a table, opening a row or column menu closes an open filter panel or options editor; only one table menu or panel is open at a time.

## Upgrading

- For heading navigation, update the Go Mode app to a version that sends the active voice conversation with glasses input.
- Update clients that still use `/api/voicegateway/v1` to voice gateway v2 before upgrading mddb. The embedded gateway now serves v2 only.
- The embedded voice gateway requires I-JSON. Send voice messages in valid UTF-8 with unique object keys. The gateway sends empty tool-call arguments as `{}`.
- If you use browser voice with `mode = "external"` and the gateway is on a different origin from mddb, upgrade the standalone Go Mode gateway before upgrading mddb. Use a gateway release that allows `X-Request-ID` and `Idempotency-Key` in CORS preflights. With gateway v0.6.0, the browser blocks voice requests.
- Before upgrading, check that the mddb service account can read every workspace and that the data directory contains no symbolic links. An unreadable workspace prevents startup. A storage measurement failure during operation shuts the server down.
- mddb reads the JSON files in workspaces, the data directory, and the config directory more strictly. A member name must match the case mddb writes and appear once per object; mddb used to accept another case and keep the last duplicate. Before upgrading, check files that you edit by hand or receive through Git sync.
- The first rewrite of a table after the upgrade can change lines whose content did not change: `<`, `>`, `&`, U+2028, and U+2029 are no longer escaped, and an empty value written as `null` becomes `[]` or `{}`.

## Documentation updates

- In `docs.mddb.app/guide/notion-import.md`, explain per-node admission, that completed nodes survive interruption, and how to interpret the retained count before retrying.
- In `guide/github-sync.md`, document that a pull containing symbolic links or submodules is refused. In `guide/go-mode.md`, distinguish quota refusals from rate-limit refusals with a retry delay.
- In `docs.mddb.app/guide/voice.md`, state that signing out or revoking a login ends its embedded voice session.
- In `docs.mddb.app/guide/voice.md`, document the gateway-first upgrade for cross-origin browser voice. At release time, name the first published Go Mode gateway tag containing `8344f4c` in the guide and release body.
- In `docs.mddb.app/guide/voice.md`, document the v2 upgrade and the I-JSON requirement for voice messages.
- In `guide/running.md`, add the data-directory permissions and symbolic-link checks to the upgrade instructions, including the startup and runtime behavior when storage cannot be measured.
- In `guide/github-sync.md`, state that pulled `metadata.json` and `data.jsonl` files need case-sensitive, unique member names and valid UTF-8, as the workspace `AGENTS.md` describes.
- In `guide/go-mode.md`, explain heading jumps within the displayed document preview. A Yes gesture advances and a No gesture goes back when available. Describe nod and shake as examples on compatible Even G2 firmware, and explain that swipes scroll the text locally. At release time, name the first published Go Mode app release containing `8653f78` in the guide and release notes.
