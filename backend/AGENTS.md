# Backend Development Guidelines

## Tests

Target 95% coverage.

## HTTP API

- `internal/server/dto/v1/` holds every request, response, and error type of the `/api/mddb/v1` routes; its package
  name stays `dto`. Handlers return a `*dto.Error` to choose the HTTP status, code, and details; the `dto`
  constructors, such as `dto.NotFound`, build the common ones. Handlers wrapped with `Wrap` have the signature
  `func(context.Context, *Request) (*Response, error)`.
- Use GET for reads and POST for writes. Destructive actions end in `/delete`. Responses are JSON.
- `internal/server/dto/v1/sdk.go` specifies the routes. When you add or change an endpoint, update it beside
  `router.go` and run `make fix`, which uses `github.com/maruel/apisdkgen` to regenerate the versioned
  TypeScript package in `sdk/mddb/ts/` and `sdk/mddb/API.v1.md`. `TestSDKRoutesMatchRouter` fails when the specification and
  router registrations diverge; a `WrapAuthRaw` handler, such as a stream or an upload, may stay out of the
  specification.
- Types in `internal/storage/` and `internal/server/handlers/` never reach the SDK.

## Storage

[internal/storage/static/workspace/AGENTS.md](internal/storage/static/workspace/AGENTS.md) specifies the
workspace layout, JSONL tables, and blobs; it ships inside every workspace. `workspace_store.go` owns page
front matter. The `jsonldb` package documentation covers its API, locking, indexes, and blobs.
