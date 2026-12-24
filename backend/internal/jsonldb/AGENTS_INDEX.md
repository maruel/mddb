# JSONL table store: typed tables, secondary indexes, content-addressed blobs, header schema

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `blob.go`: Defines the Blob type and content-addressed reference format.
- `blob_test.go`: Tests for the JSONLDB blob type.
- `blobstore.go`: Manages the on-disk storage layout for content-addressed blobs.
- `blobstore_test.go`: Tests for the JSONLDB blob store.
- `columns.go`: Derives table header columns from Go types through JSON Schema reflection.
- `columns_test.go`: Tests for JSONLDB column serialization.
- `data/v1/header.go`: Persisted JSONL table header: format version, columns, and application properties.
- `data/v1/schema.go`: Storage schema specification for the JSONL table header.
- `data/v1/schema_test.go`: Tests that encoding/json/v2 reads the table headers released binaries wrote and rewrites their bytes.
- `doc.go`: JSONL table store: pessimistic locking, secondary indexes, content-addressed blobs, file format
- `index.go`: Provides concurrent-safe, in-memory secondary indexes for tables.
- `index_test.go`: Tests for JSONLDB index operations.
- `table.go`: Implements the concurrent-safe Table[T] for JSONL storage.
- `table_other_test.go`: Skips the partial-write tests on platforms without POSIX resource limits.
- `table_test.go`: Tests for JSONLDB table CRUD.
- `table_unix_test.go`: Limits file sizes for the partial-write tests on platforms with POSIX resource limits.
