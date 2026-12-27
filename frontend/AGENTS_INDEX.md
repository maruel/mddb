# Frontend Development Guidelines

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `AGENTS.md`: Frontend Development Guidelines
- `README.md`: mddb Frontend Architecture and Setup
- `docs/PLAN_FRONTEND.md`: mddb frontend handles compound queries and Markdown tables
- `docs/REQUIREMENTS.md`: Frontend Requirements
- `scripts/gen-emoji-groups.mjs`: Script to generate a classified emoji list from unicode-emoji-json.
- `scripts/gen-material-icons.mjs`: Script to generate a JSON list of all Material Symbols Outlined icon names.
- `scripts/generate-icons.mjs`: Generate favicon and PWA icon assets from SVG.
- `src/App.module.css`: Styles for the App route fallbacks.
- `src/App.test.tsx`: Tests the real App composition tree in jsdom: auth flow, sidebar node loading, workspace
- `src/App.tsx`: Main application component with router setup.
- `src/Mermaid.module.css`: Maps Pele's public color hooks for both editor and preview diagrams.
- `src/components/AGENTS_INDEX.md`: UI components: auth, invitations, sidebar, table views, Markdown preview, notifications, modals, Notion import
- `src/composables/useClickOutside.ts`: Composable for detecting clicks outside an element.
- `src/contexts/AGENTS_INDEX.md`: Context providers: auth, editor drafts and merges, workspace data and tree, events, records, notifications
- `src/global.css`: Shared mddb appearance, including the semantic palette used by the editor and hosted controls.
- `src/gomode/AGENTS_INDEX.md`: Go Mode integration: device login, voice panel, conversation focus, workspace resource events
- `src/hooks/useNavigationError.test.tsx`: Tests that the navigation error hook reads the redirect's error code once and strips it from the URL.
- `src/hooks/useNavigationError.ts`: Reads the error code that a server redirect puts in the error query parameter, and strips it from the URL.
- `src/hooks/useUndo.test.ts`: Unit tests for the useUndo hook.
- `src/hooks/useUndo.ts`: Generic undo/redo stack hook with a maximum depth of 50 actions.
- `src/i18n/AGENTS_INDEX.md`: Internationalization: provider, types, English, German, Spanish, French dictionaries
- `src/index.tsx`: Application entry point rendering the root component.
- `src/mermaid.test.ts`: Tests Pele diagram compatibility, security limits, caching, and accessible insertion.
- `src/mermaid.ts`: Lazy-loaded Pele renderer for Mermaid syntax: bounded caching and safe, accessible SVG insertion.
- `src/notifications/push-manager.ts`: Manages web push subscription lifecycle.
- `src/notifications/sw-register.ts`: Returns the active service worker registration (managed by VitePWA).
- `src/sections/AGENTS_INDEX.md`: Route sections: workspace layout and root, node view, onboarding, settings layout
- `src/sw.ts`: Service worker: Workbox asset precaching, network-first documents, and web push handlers.
- `src/theme.ts`: Resolves saved account appearance preferences while keeping the browser preference as the default.
- `src/useApi.test.ts`: Tests transport retry timing, cancellation, and UI write correlation across retries and independent MCP calls.
- `src/useApi.ts`: Creates authenticated API clients with cancellable transport retries and UI write correlation.
- `src/utils/AGENTS_INDEX.md`: Utilities: byte formatting, debounce, Markdown links, OAuth errors, URLs
- `tests/AGENTS_INDEX.md`: Frontend test support: DOM setup, expect facade, bench collector, session probe, wire encoding
