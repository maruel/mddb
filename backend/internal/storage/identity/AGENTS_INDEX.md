# Identity: users, sessions, organizations, workspaces, memberships, invitations, notifications, email verification

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `data/v1/email_verification.go`: Persisted email verification rows.
- `data/v1/errors.go`: Validation errors returned by persisted identity rows.
- `data/v1/notification.go`: Persisted notification rows, notification types, and channel overrides.
- `data/v1/org_invitation.go`: Persisted organization invitation rows.
- `data/v1/org_membership.go`: Persisted organization membership rows and organization roles.
- `data/v1/organization.go`: Persisted organization rows, quotas, and the workspace git remote.
- `data/v1/push_subscription.go`: Persisted Web Push subscription rows.
- `data/v1/schema.go`: Storage schema specification for the identity JSONL tables.
- `data/v1/schema_test.go`: Tests that encoding/json/v2 reads the identity rows released binaries wrote and rewrites their bytes.
- `data/v1/session.go`: Persisted host session rows.
- `data/v1/user.go`: Persisted user rows, linked OAuth identities, and user preferences.
- `data/v1/workspace.go`: Persisted workspace rows and settings.
- `data/v1/workspace_invitation.go`: Persisted workspace invitation rows.
- `data/v1/workspace_membership.go`: Persisted workspace membership rows and workspace roles.
- `email_verification.go`: Manages email verification tokens for magic link authentication.
- `email_verification_test.go`: Tests for email verification.
- `errors.go`: Defines sentinel errors and count-limit rejections for identity operations.
- `errors_test.go`: Shares count-limit fixtures: reopenable identity tables and quota error matching.
- `invitation_test.go`: Tests recipient and bearer invitation claims, persistence failures, restart, and revocation.
- `membership_test.go`: Tests for workspace membership.
- `notification.go`: Manages notification entities and delivery preferences.
- `notification_test.go`: Tests for user notifications.
- `org_invitation.go`: Manages recipient-bound and bearer organization invitations with durable single-account claims.
- `org_membership.go`: Manages user memberships within organizations, checking organization member and per-user organization limits.
- `organization.go`: Manages organization entities and their settings, checking the server organization limit.
- `organization_test.go`: Tests for organization management.
- `push_subscription.go`: Manages push subscription entities for web push notifications.
- `push_subscription_test.go`: Tests for push notification subscriptions.
- `session.go`: Persists host sessions and cancels bound request lifetimes on expiry or revocation.
- `session_test.go`: Tests session quotas, partial creation, and race-free request lifetime cancellation.
- `user.go`: Manages user accounts, authentication, and profiles, checking the server user limit.
- `user_test.go`: Tests for user account management.
- `workspace.go`: Manages workspace entities, quotas, and settings, checking server and organization workspace limits.
- `workspace_invitation.go`: Manages recipient-bound and bearer workspace invitations with durable single-account claims.
- `workspace_membership.go`: Manages user memberships within workspaces, checking the per-workspace member limit.
- `workspace_test.go`: Tests workspace count limits at server and organization scope across deletion, restart, and limit changes.
