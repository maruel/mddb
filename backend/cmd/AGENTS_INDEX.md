# Server and Notion import commands: config.toml schema, e2e build selection, auto-update, onboarding

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `mddb/config.go`: Loads mddb's config.toml instance configuration.
- `mddb/config_test.go`: Tests for TOML config loading, validation, and path resolution.
- `mddb/data/v1/config.go`: config.toml schema v1: server, OAuth, GitHub App, voice gateway, debug settings
- `mddb/data/v1/schema.go`: Storage schema specification for config.toml.
- `mddb/e2e_disabled.go`: Keeps the e2e behavior out of a production binary and sends email over SMTP.
- `mddb/e2e_disabled_test.go`: Verifies a production build keeps production limits, SMTP email, no fakes, and the quota.
- `mddb/e2e_enabled.go`: Selects the e2e behavior: the fake providers, the email outbox, and the raised limits.
- `mddb/e2e_enabled_test.go`: Verifies the e2e build selects the fakes, the email outbox, the raised quota, and the limits.
- `mddb/main.go`: mddb server entry point: config.toml, onboarding prompts, auto-update, session and notification maintenance
- `mddb/main_test.go`: Tests update shutdown decisions, HTTP draining, and disabled notification cleanup.
- `notion-import/main.go`: notion-import CLI: Notion workspace export to mddb files, view manifest, rate limiting
