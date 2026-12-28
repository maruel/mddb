# Frontend test support: DOM setup, expect facade, bench collector, session probe, wire encoding

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `bench.ts`: Bench case collector for scripts/bench.ts. Bench files import `bench` and register
- `expect.ts`: Shared test facade: vitest's standalone expect/spy packages plus node:test fake timers,
- `fetchRoutes.ts`: Test fetch stub that serves routes, records requests, and fails a test whose requests and routes disagree.
- `responses.ts`: Test support that builds API responses holding every field the generated clients validate.
- `session.ts`: Test support that answers the startup session probe from an /auth/me response.
- `setup-dom.ts`: Installs shared Solid/router runtimes, jsdom globals, the Solid TSX transform, and asset stubs before tests run.
- `wire.ts`: Test support that encodes API values as the server writes them.
