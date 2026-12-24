# Settings panels: profile, sessions, password, linked accounts, members, invitations, notifications, quotas, admin

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `AdminDashboard.module.css`: Admin dashboard styles.
- `AdminDashboard.test.tsx`: Tests the admin dashboard's pooled and raw storage.
- `AdminDashboard.tsx`: Admin dashboard showing server-wide stats, pooled and raw storage, org/workspace breakdown, and request metrics.
- `InviteForm.module.css`: Responsive forms and pending links for recipient-bound and bearer invitations.
- `InviteForm.test.tsx`: Tests recipient link forms, expiry timestamps, and clipboard recovery.
- `InviteForm.tsx`: Creates recipient-bound or bearer invitation links and provides copying and revocation.
- `LinkedAccountsSection.module.css`: Linked accounts section styles.
- `LinkedAccountsSection.tsx`: Manages explicit OAuth links and preserves validated invitation recovery destinations.
- `MembersTable.module.css`: Member tables reflow into labeled rows within narrow settings panes.
- `MembersTable.test.tsx`: Tests that member rows offer only the changes the viewer may make.
- `MembersTable.tsx`: Responsive member rows with role editing and removal for workspace and organization settings.
- `NotificationSettings.module.css`: Notification preferences panel styles.
- `NotificationSettings.test.tsx`: Tests browser push controls are unavailable in the Go Mode Android shell.
- `NotificationSettings.tsx`: Notification preferences panel for managing per-type channel preferences and push subscription.
- `OrgSettingsPanel.module.css`: Organization settings panel styles.
- `OrgSettingsPanel.tsx`: Organization settings panel for managing organization members and preferences.
- `PasswordSection.module.css`: Password section styles.
- `PasswordSection.tsx`: Password management section for adding or changing password.
- `ProfileSettings.module.css`: Profile settings panel styles.
- `ProfileSettings.tsx`: User profile settings panel for personal preferences, linked accounts, and revocable sessions.
- `ResourceQuotaForm.module.css`: Styles for the shared ResourceQuotaForm component.
- `ResourceQuotaForm.tsx`: Shared resource quota form rendering the 6 ResourceQuotas fields for server, org, and workspace panels.
- `ServerSettingsPanel.module.css`: Server settings panel styles.
- `ServerSettingsPanel.tsx`: Server settings panel for global admins: dashboard, SMTP configuration, and quotas/rate limits.
- `SessionsSection.module.css`: Session management layout and touchscreen actions.
- `SessionsSection.test.tsx`: Tests session-list ownership when revocation completes after an account-session change.
- `SessionsSection.tsx`: Shows account sessions, expiry, and individual sign-out actions.
- `SettingsNavItem.module.css`: Settings navigation item styles.
- `SettingsNavItem.tsx`: Expandable navigation item for settings sidebar.
- `SettingsSidebar.module.css`: Settings sidebar navigation styles.
- `SettingsSidebar.tsx`: Settings sidebar navigation with expandable workspace and organization items.
- `WorkspaceSettingsPanel.module.css`: Workspace settings panel styles.
- `WorkspaceSettingsPanel.test.tsx`: Tests that invitations and quotas belong to the selected workspace, and workspace-admin-only management.
- `WorkspaceSettingsPanel.tsx`: Workspace settings panel for managing workspace members, settings, and git sync.
- `index.ts`: Settings components barrel export.
- `settingsTabs.ts`: Tab definitions shared between settings panels and the sidebar navigation.
