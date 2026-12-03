.PHONY: help tools sqlc swagger anydoc-lib tokenizer build build-lite dev test test-linked test-integration test-integration-linked vet vet-lite vet-linked lint lint-linked eval-lint eval-test eval-smoke web-lint web-test web-dev docling-manual stack-up dev-up dev-down langfuse-up langfuse-down mcp-mocks mcp-mocks-up clean

BIN_DIR := bin
BINARY  := $(BIN_DIR)/trelis
PKG     := ./cmd/server

# The revision every binary links in; scripts/revision.sh appends -dirty for a
# modified tracked file and prints unknown outside a git checkout.
REVISION ?= $(shell scripts/revision.sh)
LDFLAGS  := -X github.com/phongnd2802/trelis/internal/buildinfo.Revision=$(REVISION)

# The cgo build links the anydoc engine and the embedding model's tokenizer.
# The tokenizer library lives under third_party/tokenizers/lib/<platform>/;
# scripts/fetch-tokenizer.sh downloads it and prints that directory. Both
# variables expand lazily, so `make test` and `make help` never need the
# tokenizer files or a supported platform.
LINKED_TAGS   := anydoc,hftokenizers
TOKENIZER_LIB = $(shell scripts/fetch-tokenizer.sh --print-lib-dir)
CGO_LDFLAGS   = -L$(TOKENIZER_LIB)

help:
	@echo "Targets:"
	@echo "  tools        install pinned dev tools (golangci-lint) into GOPATH/bin"
	@echo "  sqlc         regenerate internal/db/sqlc from migrations/ and internal/db/queries/"
	@echo "  swagger      regenerate internal/apidocs from the handlers' swag annotations"
	@echo "  anydoc-lib   build the anydoc Rust static archive (needs cargo)"
	@echo "  tokenizer    download the pinned tokenizer.json and libtokenizers.a"
	@echo "  build        build trelis with anydoc and the real tokenizer linked"
	@echo "  build-lite   build trelis without anydoc or cgo (estimate tokenizer)"
	@echo "  dev          go run ./cmd/server with anydoc and the tokenizer linked (ARGS=... passes flags)"
	@echo "  test         unit tests; the Postgres tests too when the dev database is up"
	@echo "  test-linked  full tests against the linked anydoc archive and tokenizer"
	@echo "  eval-lint    ruff lint and format check of the eval harness (needs uv)"
	@echo "  eval-test    eval harness tests (cd eval && uv run pytest; needs uv)"
	@echo "  eval-smoke   replay the 50-question CI smoke eval (needs make dev-up)"
	@echo "  web-lint     install, eslint and tsc in web/ (needs pnpm)"
	@echo "  web-test     vitest run in web/ (needs pnpm)"
	@echo "  web-dev      Vite dev server on http://localhost:5173 (needs \`make dev\`)"
	@echo "  mcp-mocks    build the mock MCP servers in mcp_servers/ into bin/"
	@echo "  mcp-mocks-up run the HTTP mock MCP servers (notify :8091, web :8092, calendar :8093) until Ctrl-C"
	@echo "  test-integration  HTTP API tests against Postgres, Neo4j, silo (S3) and Temporal in testcontainers (needs Docker)"
	@echo "  test-integration-linked  the same with anydoc and the tokenizer linked"
	@echo "  vet          go vet both build variants (vet-lite / vet-linked for one)"
	@echo "  lint         golangci-lint incl. gofmt, no archive (lint-linked: linked tags); NOTICE and feature-map checks"
	@echo "  dev-up       start only the dependencies (compose.dev.yaml) for \`make dev\`, and wait"
	@echo "  dev-down     stop the local stack (dev or full), keeping its volumes"
	@echo "  stack-up     full stack (compose.yaml, builds trelis) and wait; on failure print the broken services' logs"
	@echo "  langfuse-up  self-hosted Langfuse on http://localhost:3300 (compose.langfuse.yaml); \`make dev\` then exports traces to it"
	@echo "  langfuse-down  stop the self-hosted Langfuse, keeping its volumes"
	@echo "  clean        remove bin/ and Rust build output"

# The archive is a ~30 MB build artifact and is git-ignored, see
# third_party/anydoc-go/README.md.
anydoc-lib:
	./scripts/build-anydoc-lib.sh

tokenizer:
	./scripts/fetch-tokenizer.sh

build: tokenizer
	CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" go build -tags $(LINKED_TAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

build-lite:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

# Runs the service from the repo root, so the default -config path
# (config/trelis.yaml) resolves. Builds the anydoc archive first if missing
# and fetches the tokenizer files. Exports .local/models.env (gitignored) when
# it exists, so model roles and their keys (TRELIS_MODELS_*) stay out of the
# tracked config file, and .local/tracing.env (written by `make langfuse-up`)
# when it exists, so traces go to the self-hosted Langfuse.
ANYDOC_ARCHIVE := third_party/anydoc-go/lib/linux_amd64_gnu/libanydoc_go.a

dev: tokenizer
	@test -f $(ANYDOC_ARCHIVE) || $(MAKE) anydoc-lib
	@if [ -f .local/models.env ]; then set -a; . ./.local/models.env; set +a; fi; \
	if [ -f .local/tracing.env ]; then set -a; . ./.local/tracing.env; set +a; fi; \
	CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" go run -tags $(LINKED_TAGS) -ldflags "$(LDFLAGS)" ./cmd/server $(ARGS)

# The Postgres-backed tests skip themselves when TRELIS_TEST_POSTGRES_DSN is
# unset. The script prints an explicit DSN, else the dev Postgres
# (compose.dev.yaml) when it is up, and the skip hint when it finds no server.
TEST_DB_ENV = export TRELIS_TEST_POSTGRES_DSN="$$(scripts/test-db-env.sh)";

test:
	@$(TEST_DB_ENV) go test ./...

test-linked: tokenizer
	@$(TEST_DB_ENV) CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" go test -tags $(LINKED_TAGS) ./...

# The external Python eval harness (eval/, ADR-0001); no Go build needed.
# Kept out of lint/test so the Go jobs need no uv; CI runs both in its eval job.
eval-lint:
	cd eval && uv run ruff check . && uv run ruff format --check .

eval-test:
	cd eval && uv run pytest

eval-smoke:
	scripts/eval-smoke.sh replay

# The Vite app (web/); kept out of lint/test so the Go jobs need no pnpm.
web-lint:
	cd web && pnpm install --frozen-lockfile && pnpm lint && pnpm typecheck

web-test:
	cd web && pnpm install --frozen-lockfile && pnpm test

web-dev:
	cd web && pnpm dev

# The manual Docling test (#76): starts only the docling service, runs the
# build-tagged test against it and leaves the service running. The trelis
# image is not built and CI never pulls docling.
docling-manual:
	docker compose -f compose.dev.yaml up -d --wait docling
	go test -tags docling -count=1 -v ./internal/parser/docling/

# Behind the integration build tag so `make test` needs no Docker; see
# internal/integration. -count=1 because the cache cannot see the containers.
test-integration:
	go test -tags integration -count=1 ./internal/integration/...

# The same tests with the anydoc engine linked, so the docx happy path runs.
test-integration-linked: tokenizer
	CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" go test -tags integration,$(LINKED_TAGS) -count=1 ./internal/integration/...

vet: vet-lite vet-linked

# The integration tag only adds test files, so vetting and linting with it
# also covers the plain build.
vet-lite:
	go vet -tags integration ./...

vet-linked: tokenizer
	CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" go vet -tags $(LINKED_TAGS),integration ./...

# Config in .golangci.yml. Resolved from GOPATH/bin so it works without
# GOPATH/bin on PATH; `make tools` installs the pinned version there.
GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT ?= $(shell go env GOPATH)/bin/golangci-lint
SQLC_VERSION  := v1.30.0
SWAG_VERSION  := v1.16.6

tools:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# Config in sqlc.yaml. The generated code is committed, so building needs no
# sqlc; `go run` with a pinned version keeps it out of `make tools` and CI.
sqlc:
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate

# The generated spec is committed, so building needs no swag; `go run` with a
# pinned version keeps it out of `make tools` and CI. The general API Info
# lives in internal/router, so -g is read relative to that first -d directory.
swagger:
	go run github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION) init -g router.go -d ./internal/router,./internal/handler,./internal/types,./internal/errors -o internal/apidocs --outputTypes go,json,yaml --packageName apidocs

lint:
	$(GOLANGCI_LINT) run --build-tags integration ./...
	scripts/check-notice.sh
	scripts/check-feature-map.sh

lint-linked: tokenizer
	CGO_ENABLED=1 CGO_LDFLAGS="$(CGO_LDFLAGS)" $(GOLANGCI_LINT) run --build-tags $(LINKED_TAGS),integration ./...

stack-up:
	./scripts/stack-up.sh

# The dependencies `make dev` needs, without building the trelis image.
# docker compose reads COMPOSE_FILE, so stack-up.sh needs no flag for it.
dev-up:
	COMPOSE_FILE=compose.dev.yaml ./scripts/stack-up.sh

# Through compose.yaml, which includes every service, so it also stops a
# trelis container left by `make stack-up` instead of orphaning it.
dev-down:
	docker compose down

# The mock MCP servers (mcp_servers/README.md) for trying External Tools by
# hand. hr speaks stdio, so Trelis starts bin/mcp-mock-hr itself.
MCP_MOCKS := hr notify web calendar

mcp-mocks:
	@for m in $(MCP_MOCKS); do go build -o bin/mcp-mock-$$m ./mcp_servers/$$m || exit 1; done

mcp-mocks-up: mcp-mocks
	@trap 'kill 0' INT TERM; \
	bin/mcp-mock-notify & bin/mcp-mock-web & bin/mcp-mock-calendar & \
	wait

# Its own compose project, so dev-down leaves it running. The script writes
# .local/langfuse.env and .local/tracing.env on first run (ADR-0014).
langfuse-up:
	./scripts/langfuse-up.sh

langfuse-down:
	@if [ -f .local/langfuse.env ]; then \
		docker compose -f compose.langfuse.yaml --env-file .local/langfuse.env down; \
	else echo "langfuse-down: no .local/langfuse.env, nothing was started"; fi

clean:
	rm -rf $(BIN_DIR) third_party/anydoc-go/target third_party/anydoc-go/patched-anydoc
