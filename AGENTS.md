# mddb

mddb is a Notion-like document and database system: a Go backend with an embedded SolidJS frontend, storing
data as Markdown, JSONL, and assets in git repositories. Read [backend/AGENTS.md](backend/AGENTS.md),
[frontend/AGENTS.md](frontend/AGENTS.md), or [e2e/AGENTS.md](e2e/AGENTS.md) before editing those trees.

## Workflow

- Run `make git-hooks` before the first change. Use `git rbr <upstream>` (or `git rbr --continue` after resolving
  source conflicts) to rebase while automatically regenerating conflicting `backend/frontend/dist`, `sdk/mddb`, and
  `*.module.css.d.ts` files.
- After a change, run `make fix`, then `make verify`, the read-only pre-push gate. `make test` runs Go and
  frontend unit tests; `make coverage` reports their coverage.
- `make verify` lints the default Go build. After a change to an `e2e`-tagged or Windows-only Go file, also run
  `make lint-variants`; CI runs it after `make verify`.
- After a UI or API change, also run `make test-e2e`. The server log is at `data-e2e/server.log`.
- After a visible UI change, run `make screenshots-update` and commit the documentation captures.
- `make` lists the common targets and their cost.
- `.editorconfig` sets indentation and width. Ruff repeats the width in `pyproject.toml` because it does not
  read `.editorconfig`.
- The first-line comment of each file feeds the file index in `AGENTS_INDEX.md`; update it when the file's purpose changes.
- Plans are `docs/PLAN_*.md` files in the owning module.
- Keep durable contracts in comments beside the owning source.

## Release notes and live documentation

When changing user-visible behavior or a host contract, record the outcome and any upgrade steps
in [RELEASE_NOTES.md](RELEASE_NOTES.md) in the same change. Edits to `docs.mddb.app` go live
immediately, so queue guide edits for unreleased behavior by page under `## Documentation updates`.

## Contract Changes

Wire APIs change in place. Wire APIs are HTTP routes, SSE events, MCP tools, resources and cursors, and SDK types.
A change keeps the version that a route path or `version` field holds, except a version that a client checks for an
exact match, such as a WebSocket subprotocol: bump it on a break and serve only the new one, so an older client
refuses cleanly.

- Change the contract, its server, its clients, and the generated SDKs in the same change. Do not add vN+1 beside
  vN, an adapter for an older client, or a `TODO(YYYY-MM-DD): delete vN` marker. A client on an older build fails
  until it reloads or updates.
- `make fix` and `make verify` reject an SDK change that breaks the API version released in the most recent tag
  reachable from `HEAD`. To accept the break, set `AcceptBreaks` in the `SDKAPI` of the owning `sdk.go`, such as
  `backend/internal/server/dto/v1/sdk.go`. `go doc github.com/maruel/apisdkgen/apispec.AcceptedBreaks` describes
  its fields.

Persisted data stays readable across releases. Persisted data is the workspace files, JSONL tables, configuration,
caches, cookies, and browser storage that a released mddb wrote. A file path or `version` field holds its version; a
format without one is version 1.

- Breaking: remove or rename a field or enum value; change a type, unit, or meaning; make an optional field required;
  reject data that version N accepts. Adding an optional field or changing a default is not breaking and keeps vN.
- A breaking change copies the `data/vN` package to `data/vN+1` and changes the copy. Persisted schemas live in
  `data/vN` beneath their owner, such as `backend/internal/storage/identity/data/v1`. Use the vN types directly; do not
  declare aliases or forwarding wrappers for them.
- Each `data/vN` package declares its persisted root types as `Storage` in `schema.go`. `make fix` regenerates
  `schema.json` beside it; it and `make verify` reject a change that stops the reader from accepting data written by the
  previous release tag. JSON readers and writers use `encoding/json/v2`.
- Writers move to vN+1 in the same change. Readers convert vN to the current types through an adapter. A file that its
  owner saves whole migrates on open: read vN, then save vN+1.
- A cache that its reader rebuilds on a version mismatch replaces its package instead of adding vN+1.
- Delete vN, with its adapter and tests, once the first release tag that writes vN+1 is more than 90 days old. Find
  that tag with
  `git fetch --tags origin && git tag --contains <commit that moved writers to vN+1> --sort=creatordate | head -1`
  and its date with `git log -1 --format=%cs <tag>`. Mark each vN declaration and adapter with this undated marker:
  `TODO: delete vN once the first release tag that writes vN+1 is more than 90 days old.`
- Data that nothing rewrites keeps its vN reader with no marker.

## Roll Go Mode

Run `scripts/roll_gomode.sh <tag|commit>`. It pins the `github.com/gomodedev/gomode` Go module and the
`@gomodedev/gomode` package in `package.json` to the same version, prints the Go Mode release notes since the previous
pin, tidies `go.mod`, rebuilds `backend/frontend/dist`, and checks that Go and TypeScript compile. Apply each upgrade
step they list, rerun the script until it succeeds, and record the steps operators must apply in
[RELEASE_NOTES.md](RELEASE_NOTES.md). Then run `make fix`, `make verify`, `make test`, and `make test-e2e
FILES=e2e/voice-context-health.spec.ts`, which checks browser and native voice recovery. Commit the updated
`backend/frontend/dist`.

## Node.js tools

Run Node.js tools with `pnpm exec`, such as `pnpm exec tsc`. It uses the version that `devEngines` in `package.json`
pins; `npx` refuses to run under any other.

## Python tools

Run Python tools and repository scripts with `uv run --locked`.
Run `uv lock` after changing Python dependencies.

## File index

[AGENTS_INDEX.md](AGENTS_INDEX.md) maps source files to their topics; nested
`AGENTS_INDEX.md` files cover large subdirectories. Read it to choose which files to open
before you list directories or search the repository.
