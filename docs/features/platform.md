# Platform

Part of the [feature map](../feature-map.md), which holds the status legend and the other areas.

| Feature | Status | Where | Entry points | Tests | Decisions / issues |
|---|---|---|---|---|---|
| Config from YAML plus `TRELIS_*` env overrides, validated at load | done | `internal/config/`, `internal/config/chunking.go`, `internal/secrets/` | `config/trelis.yaml` (`chunking.*` and `server.public_url` included); `-config` flag; `TRELIS_SECRET_KEY` (base64 of 32 bytes) is read from the environment only and never from the file | `internal/config/config_test.go`, `internal/secrets/secrets_test.go` | #12, #31, #244 |
| Logging: zap, `env`-based defaults, stdout plus rotated JSON file, `logger.Ctx(ctx)` | done | `internal/logger/`, `internal/config/logging.go` | `env`, `log.*`; `TRELIS_ENV` | `internal/logger/logger_test.go`, `internal/config/config_test.go` | ADR-0008, #119 |
| Postgres connection, migrations, `db.Store` with context-carried transactions | done | `internal/db/`, `internal/db/queries/`, `internal/db/sqlc/` (generated), `migrations/` | `make sqlc` | `internal/db/store_test.go`, `internal/db/migrate_test.go` | ADR-0007, #13, #109 |
| Local stack | done | `compose.dev.yaml` (dependencies), `compose.yaml` (full stack), `scripts/stack-up.sh`, `scripts/smoke-env.sh`, `deploy/temporal/` | `make dev-up`, `make dev`, `make stack-up`, `make dev-down`; `scripts/smoke-env.sh up|down <name>` for a throwaway Trelis with its own database, task queues and port | CI `compose-smoke` job | #13, #97 |
| CI: lint (golangci-lint, depguard, gofmt, NOTICE, this map), vet, unit, linked, integration, compose smoke, the replay smoke eval with its regression gate, Swagger spec freshness | done | `.github/workflows/ci.yml`, `.golangci.yml`, `scripts/check-notice.sh`, `scripts/check-feature-map.sh`, `scripts/red-check.sh`, `scripts/test-db-env.sh`, `scripts/eval-smoke.sh` | `make lint vet test` (the Postgres tests run when the dev database is up), `scripts/ci-wait.sh <branch>`, `scripts/eval-smoke.sh replay` | — | #11, #53 |
| Integration tests: Trelis binary against Postgres, Neo4j, S3 and a Temporal dev server, fake model provider | done | `internal/integration/` | `make test-integration`, `make test-integration-linked` | `internal/integration/documents_test.go`, `internal/integration/me_test.go`, `internal/integration/ingest_test.go`, `internal/integration/ingest_anydoc_test.go` | #15, #21 |
| Tracing (OpenTelemetry to Langfuse) | planned | — | — | — | #74 |
