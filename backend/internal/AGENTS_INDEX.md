# Storage, server, JSONL DB, Notion import, git sync, SMTP email, GitHub App, contract generator, security

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `cmd/gen-contracts/main.go`: Generator CLI: apisdkgen TypeScript SDK, API reference, storage schema.json files, -check mode
- `email/email.go`: Email: localized verification and invitation messages sent through a Sender such as SMTP with STARTTLS
- `email/templates.go`: Provides localized email templates.
- `githubapp/client.go`: Manages GitHub App JWT generation and installation token caching.
- `githubapp/client_test.go`: Tests for the GitHub App client.
- `jsonldb/AGENTS_INDEX.md`: JSONL table store: typed tables, secondary indexes, content-addressed blobs, header schema
- `notion/AGENTS_INDEX.md`: Notion import: API client, extraction, type mapping, Markdown conversion, assets, view manifests, state
- `server/AGENTS_INDEX.md`: HTTP server: router, middleware, browser auth, device login, Go Mode MCP, SSE, voice gateway, bandwidth
- `storage/AGENTS_INDEX.md`: Storage: server settings, quotas, atomic file publication, static workspace files, content, git, identity
- `syncsvc/sync.go`: Provides background sync operations (push/pull) between workspace git repos and remotes.
- `syncsvc/sync_test.go`: Tests for sync service: acquire/release locking, getAuthURL, push/pull error paths, and pulls refused before they start.
- `testlog/testlog.go`: test helpers: per-test slog logger
- `utils/file.go`: Replaces, moves and removes files that another process or request may be reading.
- `utils/file_test.go`: Tests changes to files that a reader holds open, which Windows refuses meanwhile.
- `utils/security.go`: Provides cryptographic utilities for token generation and hashing.
- `utils/security_test.go`: Tests for security utilities.
