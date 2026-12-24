# Route sections: workspace layout and root, node view, onboarding, settings layout

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `NodeView.tsx`: Owns live editing, conflict recovery, and historical previews under their departure intent.
- `Onboarding.module.css`: Styles for shared workspace preparation, access requirements, and retry.
- `Onboarding.tsx`: Presents shared workspace preparation, retry, access requirements, and the resulting workspace redirect.
- `SettingsLayout.tsx`: Settings layout with sidebar navigation and content outlet.
- `SettingsSection.module.css`: Settings section layout styles.
- `SettingsSection.tsx`: Settings section with nested routes for user, workspace, org, and server settings.
- `WorkspaceLayout.tsx`: Workspace layout with persistent preparation recovery, draft-gated navigation, and route-owned sidebar History.
- `WorkspaceRoot.tsx`: Workspace root component that redirects to the first node.
- `WorkspaceSection.module.css`: Styles for the workspace layout, preparation recovery, and document components.
- `WorkspaceSection.tsx`: Workspace section module wrapping providers and nested routes.
