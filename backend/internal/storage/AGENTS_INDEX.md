# Storage: server settings, quotas, atomic file publication, static workspace files, content, git, identity

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `atomic.go`: Atomically publishes complete workspace files from private staging without exposing partial writes to readers.
- `atomic_test.go`: Tests complete atomic workspace file replacement and permission/error preservation.
- `config.go`: Validates and atomically persists server settings in the instance config directory.
- `config_test.go`: Tests server settings persistence and quota/rate value contracts.
- `content/AGENTS_INDEX.md`: Workspace content: pages, tables, records, views, queries, search, links, quotas, projections
- `data/v1/quotas.go`: Defines resource quotas persisted at server, organization, and workspace levels.
- `data/v1/schema.go`: Storage schema specification for settings.json and the ksid.ID schema shared by persisted formats.
- `data/v1/settings.go`: Defines settings.json: server secrets, SMTP, Web Push keys, quotas, and rate limits.
- `git/AGENTS_INDEX.md`: Git repositories: exec and go-git backends, root repo submodules, workspace history and recovery
- `identity/AGENTS_INDEX.md`: Identity: users, sessions, organizations, workspaces, memberships, invitations, notifications, email verification
- `quotas.go`: Resource quota defaults and the effective quota across server, organization, and workspace levels.
- `quotas_test.go`: Tests for quota enforcement.
- `settings.go`: Publishes immutable server settings after validated, serialized persistence.
- `settings_test.go`: Tests serialized settings publication, failed updates, and complete restart snapshots.
- `static.go`: Embeds static files for the root data directory and workspace directories.
- `static/workspace/AGENTS.md`: Workspace Data Format
