# Code Review Issues

Outstanding issues identified during full-stack review.

## High Priority

### Backend

- **Unimplemented search** — `search_service.go` returns "not implemented" for full-text search. Two TODOs remain.
- **Voice sessions outlive their login** — Embedded voice sessions last up to the 2 h session TTL after logout (TODO in `voice_gateway.go`); end them with their login.
- **Delivery gaps after logout** — The transport audit found web push after logout, 5 min external voice tokens, 30 s voice text tickets, and unchecked `UnsubscribePush` ownership.
- **Oversized table `metadata.json` breaks listings** — Editing an imported table whose `data.jsonl` header exceeds 64 KiB copies it into `metadata.json`; summary listings, including Go Mode node listing, then fail for every page holding the table. Bound it at writers (rejecting input v1 accepts needs v2) or degrade listings past it.

### Frontend

- **Click-outside logic duplicated 3x** — `FieldEditor.tsx` lines 77-94, 263-280, 452-467 have near-identical `createEffect` blocks. `useClickOutside` composable exists but isn't used.
- **Silent error swallowing** — `FieldValue.tsx:46-52` catches all errors (not just missing context). `Sidebar.tsx:88` workspace rename fails silently.
- **17 signals in FieldEditor.tsx** — Three dropdown editors (MultiSelect, SingleSelect, User) duplicate state management, positioning, and keyboard handling. Ripe for a shared hook.

### E2E / CI

- **Playwright trace config is dead** — `trace: 'on-first-retry'` with `retries: 0` means traces are never recorded. Change to `'on-first-failure'`.
- **`waitForTimeout` violations** — `workspace-switch-loop.spec.ts:81` (2000ms) and `block-drag-reorder.spec.ts:149` (100ms) violate the project's own best practices in `e2e/AGENTS.md`.

## Medium Priority

### Backend

- **`nil, nil` return anti-pattern** — `git_remotes.go:33` returns nil response + nil error for "no remote configured". Callers must handle an unusual contract.
- **Dead code** — `convert.go:39` has `orgMembershipToResponse()` marked `//nolint:unused // Reserved for future use`. Remove or implement.
- **No filter depth DoS protection** — `views.go:309` limits nesting to 10 but doesn't cap the number of top-level filters.
- **Session predicate repeated 4x** — `device_login_host.go`, `handler_wrapper.go`, `handlers/assets.go` and `identity/session.go` each repeat the revoked/expired/owner check. Give `SessionService` one active-session predicate.
- **Cross-organization workspace role** — `UpdateWSMemberRole` accepts a user outside the workspace's organization; the membership grants no access but takes a member slot. Refuse it.
- **No shared table predicate** — Record appends to a plain page succeed, and usage scans, imports and table-shape checks disagree: `index.md` plus `data.jsonl` without `metadata.json` is a hidden, charged table. Reject the append at the store and share one predicate.
- **Nondeterministic imported column order** — The Notion mapper iterates a Go map, so a re-import rewrites the `data.jsonl` header.
- **Re-import loses table titles** — The Notion manifest is cleared before discovery, a re-import reverts app renames, and stale app `metadata.json` properties shadow a new `data.jsonl` header.

### Frontend

- **Comma-split parsing repeated 4x** — `FieldValue.tsx:57`, `FieldEditor.tsx:113`, `SelectOptionsEditor.tsx:150`, `TableBoard.tsx:29` all do `.split(',').map(s => s.trim()).filter(Boolean)`. Extract to `parseMultiSelectValue()`.
- **9 independent UI state signals in TableTable.tsx** — editing, menus, filter panel, options editor, rename, drag, resize all independent. No mutual exclusion. A discriminated union / state machine would prevent impossible states.
- **Prop drilling in view components** — Gallery, Grid, List, Board all pass 5+ CRUD callbacks. A `TableViewContext` would simplify.
- **`setTimeout(() => el?.select(), 0)` repeated 5x** — ViewTabs, SelectOptionsEditor, FieldEditor (2x), TableCell. Extract to utility using `requestAnimationFrame`.
- **Allow documented component color exceptions** — Extend the CSS color-literal rule with a narrowly scoped inline suppression for genuinely component-owned brand or data colors that cannot be represented as shared semantic tokens.
- **Harden workspace-tree focus fallback** — After workspace replacement, fall back to the first tree item when stale roving-tabindex state leaves no active item.
- **Simplify shortcut editing guard** — Remove the redundant direct target check now that the ancestor editable-control check owns the shortcut exclusion rule.

### API

- **Limits not shown before a refusal** — Clients learn a workspace's limits and usage only from a `QUOTA_EXCEEDED` refusal.
- **Filters/sorts passed as JSON strings** — `ListRecordsRequest.Filters` and `.Sorts` are raw strings with no server-side syntax validation.
- **No batch record operations** — No `BatchUpdate`/`BatchDelete` endpoints for multi-row operations.

### E2E Coverage Gaps

- **No search/filter e2e tests** — Filter combinations, sort+filter interaction untested.
- **No multi-user collaboration tests** — Concurrent editing, conflict resolution not covered.

## Low Priority

- **Git in-memory reader EOF** — `backend/internal/storage/git/git.go` returns `fs.ErrClosed` at the end of valid in-memory file content; return `io.EOF` instead.
- **Accessibility** — `FieldValue.tsx:134` user avatar has `alt=""` instead of the user's name.
- **Editor.module.css is 727 lines** — Could split by feature (toolbar, blocks, etc.).
- **Inconsistent backend error messages** — `DeleteNode` vs `GetNodeVersion` both use `"node"` but `notifications.go` uses `"notification not found"`.
- **CI workflow duplication** — `.github/ci.yml` and `.github/pr.yml` are nearly identical; extract common steps.
- **Large test files** — `editor-toolbar.spec.ts` (943 lines), `page-crud.spec.ts` (998 lines) could be split.
- **Missing e2e helpers** — `waitForSidebar`, `waitForEditorReady`, `clickTableHeader` are repeated patterns that should be in `helpers.ts`.
- **Imported table icons and covers hidden** — Only the Notion manifest records them, though their assets are stored and charged.
