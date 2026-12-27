# Workspace content: pages, tables, records, views, queries, search, links, quotas, projections

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `coercion.go`: Implements type coercion rules for SQLite compatibility.
- `coercion_test.go`: Tests for content type coercion.
- `data/v1/errors.go`: Validation errors returned by persisted table rows and views.
- `data/v1/property.go`: Persisted table properties stored in metadata.json.
- `data/v1/record.go`: Persisted table rows stored in data.jsonl.
- `data/v1/schema.go`: Storage schema specification for table metadata.json files and data.jsonl rows.
- `data/v1/schema_test.go`: Tests that encoding/json/v2 reads the table metadata and rows released binaries wrote and rewrites their bytes.
- `data/v1/table.go`: Persisted table definitions stored in metadata.json.
- `data/v1/view.go`: Persisted saved table views stored in metadata.json.
- `data/v1/view_test.go`: Tests for view types.
- `errors.go`: Defines content errors and the verified revision available after a rejected mutation.
- `filestore_service.go`: Manages workspace storage, pooled usage, and effective quota caches from published settings.
- `link_cache.go`: In-memory bidirectional link index for backlink queries.
- `pooled_usage.go`: Sums the last measured usage of workspaces for their organization and server storage ceilings.
- `pooled_usage_test.go`: Tests pooled organization and server storage ceilings, release, restart, limit changes, and shutdown on unreadable storage.
- `query.go`: Provides filtering and sorting logic for records.
- `query_test.go`: Tests for filtering and sorting logic.
- `search_service.go`: Implements full-text search across content nodes.
- `types.go`: Defines runtime content models (Node, Asset, search results) and record canonicalization.
- `types_test.go`: Tests for content type helpers.
- `values.go`: Provides typed access to record data values based on property schema.
- `workspace_projection.go`: Builds bounded discovery indexes, streaming revisions, and verified canonical document layouts.
- `workspace_projection_test.go`: Tests and benchmarks workspace discovery, canonical snapshots, complete reads, and competing writes.
- `workspace_quota.go`: Defines workspace quota refusals, hosted-import node units, and the content that usage scans count.
- `workspace_store.go`: Owns quota-checked page, record, hosted-import, and sync-pull mutations, conditional writes, discovery, and canonical snapshots.
- `workspace_store_test.go`: Tests and benchmarks workspace storage, sync pulls, canonical snapshots, and concurrent conditional writes.
