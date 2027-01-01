# Support scripts

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `bench.ts`: Runs frontend benchmarks on tinybench (the engine vitest bench used) without vitest.
- `check-staged.sh`: Validates the staged snapshot with focused repository checks.
- `clean_data_e2e.py`: Clean up test data after e2e test runs.
- `css_module_types.mjs`: Generates exact CSS Module declarations, checks freshness, and reports watch failures and recovery.
- `css_module_types.test.mjs`: Tests CSS export typing, freshness checks, and live updates through watch failure and recovery.
- `docs_screenshots.py`: Capture paired light and dark documentation scenes as lossless WebP files.
- `frontend_bundle.ts`: Builds the compressed frontend and checks its untracked fingerprint before reusing it.
- `frontend_dist.test.mjs`: Tests that committed dist chunks import each other through the import map, so a changed chunk renames only itself.
- `install-git-hooks.sh`: Configures this checkout to run the repository's versioned Git hooks and aliases.
- `lint_binaries.py`: Lint git-tracked files for unexpected binary data and executable files.
- `lint_frontend_styles.mjs`: Lints frontend CSS tokens, modules, raw colors, and presentation embedded in TSX.
- `package_release.sh`: Build the six checksummed mddb downloads on Linux from the selected commit.
- `precompress_dist.py`: Precompress built assets so a static handler can serve them verbatim.
- `publish_screenshots.py`: Publish the documentation captures a website references into its public/screenshots directory.
- `quiet-test-reporter.mjs`: Reports Node test failures and diagnostics, with compact progress only on CI.
- `rebase-regen.sh`: Rebases while automatically regenerating conflicting or stale frontend dist, CSS module types, and SDK files.
- `roll_gomode.sh`: Pins the Go module and the browser package to one Go Mode version, prints the release notes, and rebuilds dist.
- `run-concurrently.sh`: Runs independent commands concurrently, or sequentially in serial mode.
- `run-dev.py`: Run the mddb development server with a temporary config directory.
- `startup_budget.mjs`: Silently checks initial JS/CSS budgets and reports measurements on request or failure.
- `startup_budget.test.mjs`: Tests initial bundle accounting, lazy exclusions, missing-build failures, and CLI budget enforcement.
- `tour_video.py`: Render the product tour from the interface into a directory, in landscape and portrait, each in light and dark.
- `update_agents_file_index.py`: AGENTS_INDEX.md generation, first-line topic validation
- `verify_e2e_data.py`: Verify e2e test data integrity after tests run.
- `vite_proxy.test.mjs`: Tests Vite API proxy Origin normalization through real HTTP forwarding.
