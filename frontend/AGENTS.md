# Frontend Development Guidelines

## Tests

Unit tests run with `tsx --test`, not vitest. Assertions and mocks come from the `tests/expect.ts` facade:
vitest's standalone expect and spy packages, plus a `vi` shim over node:test fake timers. There is no module
mocking: contexts export their context objects for real providers, and App tests render the real tree with
`globalThis.fetch` stubbed. `tests/setup-dom.ts`, loaded with `--import`, installs jsdom, the Solid TSX
transform, and CSS and asset stubs. jsdom, not happy-dom, handles the select `value` fixup and the Markdown
sanitizer.

## Build

`make build` runs `go generate`, which builds the frontend into `backend/frontend/dist/` for `go:embed`; the
dist directory is tracked in git. `pnpm dev` serves Vite with live reload and proxies the API to
`localhost:8080`.

CSS Module declarations (`*.module.css.d.ts`) are generated. `make fix` updates
them; `make verify` and build check freshness. `pnpm dev` watches CSS edits and
regenerates declarations. Do not edit generated declarations by hand.

## Go Mode

`@gomodedev/gomode` is pinned to a git commit in `package.json`. To exercise a local gomode checkout, pack it
rather than linking it: `pnpm link ../gomode` resolves gomode's own `@solidjs/router` and `solid-js` copies,
so the app runs against a second router instance and the tests fail. In the gomode checkout run
`pnpm pack --pack-destination /tmp`, then in mddb run
`pnpm add @gomodedev/gomode@file:/tmp/gomodedev-gomode-0.1.0.tgz`. Restore the pinned dependency and lockfile
before committing with `git checkout -- package.json pnpm-lock.yaml && pnpm install --frozen-lockfile`. Do not
commit a local override.

## Routing

The router runs in `explicitLinks` mode: it intercepts only `<A>` from `@solidjs/router`. Use `<A>` for
internal routes and `<a>` for external links, downloads, and API redirects. Derive active navigation state from
router state, never `window.location`, which is not reactive.

## Localization

Every user-visible string goes through `t()` from `useI18n()`. Add each key to `src/i18n/types.ts` and to all
four dictionaries in `src/i18n/dictionaries/`: en, fr, de, and es. Where a string type is required, use
`t("key") || "fallback"`. Translate API errors with `translateError(code)`. Keep text short, and check German
for overflow.

## Icons

Icons come from `@material-symbols/svg-400`, imported as Solid components with the `?solid` suffix:
`import HomeIcon from "@material-symbols/svg-400/outlined/home.svg?solid"`. Find names with
`ls node_modules/@material-symbols/svg-400/outlined | grep keyword`. Icons size like text (`1em`) and use
`currentColor`; `src/global.css` holds the shared rules.

## Editor

Insert formatted content through ProseMirror marks, such as `schema.marks.link`, not Markdown text.
