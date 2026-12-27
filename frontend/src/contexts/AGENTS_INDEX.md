# Context providers: auth, editor drafts and merges, workspace data and tree, events, records, notifications

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `AuthContext.test.tsx`: Tests in-place identity re-reads and the logout-recovery fallbacks when revoking the browser session fails.
- `AuthContext.tsx`: Owns cookie account state, page-bound frontend preparation, and in-place session transitions.
- `EditorContext.test.tsx`: Tests serialized saves, bounded conflict recovery ownership, preserved drafts, and gated editor departure.
- `EditorContext.tsx`: Owns document drafts, derived dirtiness, save admission, and asynchronous edits through recovery and departure.
- `EventSourceContext.test.tsx`: Tests workspace event delivery, SSE connection recovery, and identity refresh after access changes.
- `EventSourceContext.tsx`: Owns workspace event streams, the page's server revision, resumption, route recovery, heartbeat liveness, access-change identity refresh, and retired callback isolation.
- `NotificationContext.tsx`: Provides session-owned notifications and browser push registration.
- `RecordDraftContext.test.tsx`: Tests that a rejected record draft remembers which recovery step failed.
- `RecordDraftContext.tsx`: Retains rejected record edits across workspace routes and owns revision-bound recovery.
- `RecordsContext.tsx`: Records context providing table records CRUD and pagination.
- `WorkspaceContext.test.tsx`: Tests selected-node and metadata ownership, root snapshots, local patches, and retired transports.
- `WorkspaceContext.tsx`: Owns route-selected documents, subscription snapshots and guarded refreshes; commands distinguish failure from retirement.
- `WorkspaceDataContext.test.tsx`: Tests shared workspace preparation, canonical readiness, request retirement, and stage-aware retry.
- `WorkspaceDataContext.tsx`: Owns workspace preparation, resumable startup requests, and canonical root snapshots across routes.
- `WorkspaceNavigationContext.tsx`: Gates navigation on saved drafts and cancels retired voice lookups at their HTTP transport.
- `editorMerge.bench.ts`: Measures bounded conflict comparison work for ordinary, maximal, and oversized document edits.
- `editorMerge.test.ts`: Tests conservative three-way merging, overlapping changes, and bounded manual recovery.
- `editorMerge.ts`: Partitions bounded three-way comparisons into shared source regions and explicit overlapping alternatives.
- `editorSync.test.ts`: Tests for classifying workspace SSE events against the editor's own revision.
- `editorSync.ts`: Classifies canonical page revisions and metadata timestamps without discarding local drafts.
- `firstLogin.test.ts`: Tests first-login provisioning decisions against a stateful API boundary.
- `firstLogin.ts`: Provisions the first workspace through server-side idempotent create requests.
- `index.ts`: Context providers for global application state.
- `recordEdit.test.ts`: Tests field-level record edit rebasing, including empty and removed values.
- `recordEdit.ts`: Preserves field-level record edit intent across acknowledged local changes.
- `workspaceTree.bench.ts`: Benchmarks workspace tree reconciliation against a large lazy tree.
- `workspaceTree.test.ts`: Tests for workspace move reconciliation, selected-node metadata, and lazy child lists.
- `workspaceTree.ts`: Tree reconciliation helpers for workspace moves, lazy children, and breadcrumb paths.
