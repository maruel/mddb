# MCP wire types: nodes, records, resources, cursors, conversation context, workspace focus

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `context.go`: Defines mddb conversation selection and watched-resource freshness independently of client transport.
- `cursor.go`: Defines versioned, scope-bound MCP list, content, and glasses continuation payloads.
- `focus.go`: MCP wire types: workspace list and select, service item summaries
- `nodes.go`: Defines MCP node discovery, content, and mutation wire contracts.
- `records.go`: Defines bounded record/query snapshots shared by MCP tools and data resources.
- `resource.go`: Defines nested canonical MCP node schema and view contracts separately from storage runtime state.
