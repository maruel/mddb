# Build, verify, test, and development commands.

.DEFAULT_GOAL := help
.PHONY: help build coverage fix git-hooks frontend-build lint-variants screenshots-update test test-smoke test-e2e test-e2e-go types verify custom-gcl benchmark

FRONTEND_STAMP=node_modules/.modules.yaml

FRONTEND_TEST = pnpm exec node --test scripts/css_module_types.test.mjs scripts/frontend_dist.test.mjs scripts/startup_budget.test.mjs scripts/vite_proxy.test.mjs && NODE_OPTIONS=--no-experimental-webstorage pnpm exec tsx --test --test-isolation=none --conditions=browser --test-force-exit --test-reporter=./scripts/quiet-test-reporter.mjs --import ./frontend/tests/setup-dom.ts
FRONTEND_TEST_FILES = "frontend/src/**/*.test.ts" "frontend/src/**/*.test.tsx"

# The custom-gcl binary is not byte-reproducible (golangci-lint custom builds
# in a random temp directory and stamps VCS metadata), so staleness is tracked
# by hashing the build inputs instead of comparing mtimes: the plugin config
# plus the pinned golangci-lint version and the Go toolchain. A branch switch
# that recreates .custom-gcl.yml with a fresh timestamp must not trigger a
# rebuild; a version or config change must.
.PHONY: custom-gcl
custom-gcl:
	@version=$$(go list -m -f '{{.Version}}' github.com/golangci/golangci-lint/v2) || exit 1; \
	want=$$({ sha256sum .custom-gcl.yml | cut -d" " -f1; echo "$$version"; go env GOVERSION; } | sha256sum | cut -d" " -f1); \
	if [ -x custom-gcl ] && [ "$$want" = "$$(cat .custom-gcl.sha 2>/dev/null)" ]; then exit 0; fi; \
	echo 'Building custom-gcl with the module plugins (one-off; runs when the config, golangci-lint version, or Go toolchain changes)...'; \
	go tool golangci-lint custom --version "$$version" && echo "$$want" > .custom-gcl.sha

help:
	@echo 'mddb - Markdown Document & Table System'
	@echo ''
	@echo 'Available targets:'
	@printf '  %-24s - %s\n' 'make fix' 'Apply every autofix and regenerate the SDK, storage schemas, and file index'
	@printf '  %-24s - %s\n' 'make verify' 'Fast static gate: lint, formatting, generated docs (pre-push gate)'
	@printf '  %-24s - %s\n' 'make lint-variants' 'Lint the e2e, smoke, and Windows Go variants that verify skips (CI runs it)'
	@printf '  %-24s - %s\n' 'make test' 'Run unit tests'
	@printf '  %-24s - %s\n' 'make test-e2e' 'Run Playwright e2e tests (slow, parallel); FILES=e2e/x.spec.ts[:LINE] runs only those'
	@printf '  %-24s - %s\n' 'make test-smoke' 'Run the live Gemini voice gateway smoke test (slow, needs GEMINI_API_KEY)'
	@printf '  %-24s - %s\n' 'make benchmark' 'Run frontend micro-benchmarks (tinybench)'
	@printf '  %-24s - %s\n' 'make build' 'Build the Go server (generates types and frontend)'
	@printf '  %-24s - %s\n' 'make screenshots-update' 'Capture light and dark documentation scenes twice (slow)'
	@printf '  %-24s - %s\n' 'make git-hooks' 'Install git pre-commit hooks'

# Install frontend dependencies (only when the lockfile or pnpm settings change)
$(FRONTEND_STAMP): pnpm-lock.yaml pnpm-workspace.yaml
	@echo 'Installing frontend dependencies (one-off after a lockfile or pnpm settings change)...'
	@pnpm install --frozen-lockfile --silent
	@touch $@

types:
	@go generate ./backend/internal/server

# Rebuild backend/frontend/dist when stale so a server compiled afterwards embeds
# the current frontend sources instead of a superseded dist snapshot.
frontend-build: $(FRONTEND_STAMP) types
	@pnpm --silent build

# CI's build gates the startup JavaScript/CSS files and size after compression.
# Recheck or measure a local build without rebuilding; it reads the untracked
# Vite manifest, so a fresh checkout needs a build first:
#   node scripts/startup_budget.mjs --dist backend/frontend/dist --report
build: $(FRONTEND_STAMP) types
	@go generate ./...
	@node scripts/startup_budget.mjs --dist backend/frontend/dist
	@go install -trimpath -ldflags="-s -w -buildid=" ./backend/cmd/...

test: $(FRONTEND_STAMP)
	@./scripts/run-concurrently.sh go,frontend \
		'go test -cover ./...' \
		'$(FRONTEND_TEST) $(FRONTEND_TEST_FILES)'

# Slow and opt-in: needs GEMINI_API_KEY and reachable WebRTC UDP. Runs one live
# Gemini voice turn through the embedded gateway, executes the workspace MCP
# nodes_list tool, and checks that hang-up releases session capacity.
test-smoke:
	@go test -tags=smoke -run TestSmokeVoiceGatewayGemini -v -timeout 5m ./backend/internal/server/

# Frontend micro-benchmarks (tinybench) over frontend/src/**/*.bench.ts. Fast;
# use --save/--compare for JSON baselines when reporting deltas.
benchmark:
	@pnpm exec tsx scripts/bench.ts 'frontend/src/**/*.bench.ts'

# Run the complete browser suite and verify its saved data with normal pairing limits.
# FILES=e2e/file.spec.ts[:LINE] runs only the named specs and skips the tagged
# Go tests and the saved-data verification, which expects the whole suite's
# pages. Both rebuild the embedded frontend first, so a stale dist never serves
# superseded browser code.
test-e2e: $(FRONTEND_STAMP) $(if $(FILES),frontend-build,test-e2e-go)
	@pnpm exec playwright install --no-shell chromium
	@uv run --locked python scripts/clean_data_e2e.py
	@pnpm exec playwright test $(FILES) $(PLAYWRIGHT_ARGS); \
	e2e_exit=$$?; \
	cp -f ./data-e2e/server.log playwright-report/server.log 2>/dev/null || true; \
	if [ $$e2e_exit -ne 0 ]; then echo 'Server Log: ./data-e2e/server.log'; exit $$e2e_exit; fi
	@[ -n "$(FILES)" ] || uv run --locked python scripts/verify_e2e_data.py
	@pnpm exec node e2e/inject-tag-colors.cjs

# Documentation captures for the websites. Rebuilds the embedded frontend and
# starts its own e2e servers, so it cannot run beside test-e2e.
screenshots-update: $(FRONTEND_STAMP) frontend-build
	@pnpm exec playwright install --no-shell chromium
	@uv run --locked python scripts/docs_screenshots.py

# The e2e build tag switches on the cmd/mddb tests that only exist in that build,
# which assert what a production binary must not do. Building and testing cmd/mddb
# compiles the server dependency graph under the tag without re-running the
# untagged backend packages already covered by make test / make coverage.
test-e2e-go: frontend-build
	@go test -tags e2e ./backend/cmd/mddb/...

coverage: $(FRONTEND_STAMP)
	@./scripts/run-concurrently.sh go,frontend \
		'go test -coverprofile=coverage.out ./...' \
		'$(FRONTEND_TEST) --experimental-test-coverage $(FRONTEND_TEST_FILES)'

verify: custom-gcl $(FRONTEND_STAMP)
	@./scripts/run-concurrently.sh contracts,workflows,release-notes,go,deadcode,js,ts,eslint,python,shell,misc \
		'cd ./backend/internal/server && go run ../cmd/gen-contracts -check' \
		'go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12' \
		'go tool release check' \
		'./custom-gcl run --show-stats=false ./... && go mod tidy -diff' \
		'dead=$$(go tool deadcode ./backend/cmd/... ./backend/internal/cmd/...) && { [ -z "$$dead" ] || { echo "$$dead"; exit 1; }; }' \
		'pnpm exec prettier --check --log-level warn --cache --cache-location node_modules/.cache/prettier/.prettier-cache --cache-strategy content . && pnpm exec stylelint "frontend/src/**/*.css" && pnpm exec node scripts/lint_frontend_styles.mjs' \
		'pnpm exec node scripts/css_module_types.mjs --source-path frontend/src && pnpm exec tsc --noEmit --incremental --tsBuildInfoFile node_modules/.cache/tsc/root.tsbuildinfo && pnpm exec tsc --noEmit --incremental --tsBuildInfoFile node_modules/.cache/tsc/e2e.tsbuildinfo -p tsconfig.e2e.json' \
		'pnpm --silent exec eslint --cache --cache-location node_modules/.cache/eslint/ --cache-strategy content frontend/src e2e playwright.config.ts scripts/css_module_types.mjs scripts/css_module_types.test.mjs scripts/frontend_dist.test.mjs scripts/frontend_bundle.ts scripts/startup_budget.mjs scripts/startup_budget.test.mjs scripts/vite_proxy.test.mjs' \
		'uv run --locked ruff format --check --quiet . && uv run --locked ruff check --quiet .' \
		'files=$$(git ls-files "*.sh" "scripts/hooks/*"); [ -z "$$files" ] || go tool shfmt -d $$files' \
		'uv run --locked python scripts/lint_binaries.py && uv run --locked python scripts/update_agents_file_index.py --check'

# verify and fix lint the default build, which selects the !e2e files. These
# passes lint the other variants: the e2e, smoke, and Windows (!unix) files.
# They stay out of verify to keep it fast; CI runs them after verify.
lint-variants: custom-gcl
	@./custom-gcl run --show-stats=false --build-tags e2e ./...
	@./custom-gcl run --show-stats=false --build-tags smoke ./...
	@GOOS=windows ./custom-gcl run --show-stats=false ./...

# Regenerate the SDK and storage schemas, apply every autofix, then refresh the
# generated file index. Order matters:
# the stylelint fixer runs last because its cascade-sensitive rewrites must not
# be undone by another formatter, and the index refresh runs after fixes so the
# index matches the fixed tree. Does not re-check; run verify for that.
fix: custom-gcl $(FRONTEND_STAMP) types
	@go mod tidy
	@# The plugin fixes only within a file; the standalone fixer also moves code
	@# across files. It runs the version .custom-gcl.yml pins.
	@go run github.com/maruel/methodfilecheck/cmd/methodfilecheck@$$(awk '/maruel\/methodfilecheck$$/ {getline; print $$2}' .custom-gcl.yml) -fix ./...
	@./custom-gcl run --show-stats=false ./... --fix
	@go tool golangci-lint fmt
	@# Type-aware ESLint reads the CSS Module declarations, so regenerate them
	@# from the stylelint-fixed CSS first.
	@pnpm exec stylelint --fix "frontend/src/**/*.css"
	@pnpm exec node scripts/css_module_types.mjs --source-path frontend/src --write
	@pnpm exec eslint frontend/src e2e playwright.config.ts scripts/css_module_types.mjs scripts/css_module_types.test.mjs scripts/frontend_dist.test.mjs scripts/frontend_bundle.ts scripts/startup_budget.mjs scripts/startup_budget.test.mjs scripts/vite_proxy.test.mjs --fix
	@pnpm exec prettier --write --log-level warn .
	@uv run --locked ruff check --quiet --fix .
	@uv run --locked ruff format . >/dev/null
	@files=$$(git ls-files '*.sh' 'scripts/hooks/*'); [ -z "$$files" ] || go tool shfmt -w $$files
	@uv run --locked python scripts/update_agents_file_index.py

git-hooks:
	@./scripts/install-git-hooks.sh
