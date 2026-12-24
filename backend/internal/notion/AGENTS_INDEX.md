# Notion import: API client, extraction, type mapping, Markdown conversion, assets, view manifests, state

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `assets.go`: Downloads and stores assets from Notion (images, files, etc).
- `assets_test.go`: Tests for asset downloading and path generation.
- `client.go`: Implements the Notion API client with rate limiting.
- `data/v1/data.go`: Persisted Notion import state: the ID mapping, node manifest, and table views.
- `data/v1/schema.go`: Storage schema specification for the Notion import state.
- `data/v1/schema_test.go`: Tests that encoding/json/v2 reads the Notion import state released binaries wrote and rewrites its bytes.
- `doc.go`: Notion API client: rate limiting, page and database extraction, property mapping
- `extractor.go`: Orchestrates extraction of Notion workspace data.
- `extractor_test.go`: Tests hosted Notion import admission, discoverable retained progress, and parity with standalone exports.
- `manifest.go`: Parses view manifest YAML files for import.
- `manifest_test.go`: Tests for view manifest parsing.
- `mapper.go`: Maps Notion types to mddb types.
- `mapper_test.go`: Tests for the Notion to mddb type mapper.
- `markdown.go`: Converts Notion blocks to Markdown.
- `markdown_test.go`: Tests for the Notion block to Markdown converter.
- `progress.go`: Defines progress reporting interfaces and implementations.
- `types.go`: Defines Notion API response types.
- `writer.go`: Writes extracted Notion nodes and their assets through hosted workspace admission or standalone exports.
- `writer_test.go`: Tests Notion ID mapping persistence and its version check.
