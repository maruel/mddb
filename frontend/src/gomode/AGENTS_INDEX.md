# Go Mode integration: device login, voice panel, conversation focus, workspace resource events

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `DeviceLogin.module.css`: Maps mddb's semantic theme roles onto device login at touchscreen and narrow widths.
- `DeviceLogin.tsx`: Hosts shared device login with Go Mode's catalog for the account's language and in-place cookie-backed browser sessions.
- `FrontendPreparation.test.tsx`: Tests cookie-session ownership of native preparation across pending auth, session changes, and disposal.
- `GoMode.module.css`: Maps mddb's semantic theme roles onto the reusable Go Mode voice panel.
- `GoMode.tsx`: Adapts authenticated workspace selection and focus policy to shared conversation preparation.
- `voiceFocus.test.ts`: Tests host focus CAS claims and version-bound lease cleanup after shared-owner cancellation.
- `voiceFocus.ts`: Applies host focus CAS versions and releases only the lease committed by its bound conversation.
- `workspaceResourceEvents.test.ts`: Tests screen-feed routing for records, bounded listing summaries, own moves, removal, and scoped gap recovery.
- `workspaceResourceEvents.ts`: Projects authenticated workspace effects onto resource identities for the existing conversation monitor.
