# System at a glance

Part of the [feature map](../feature-map.md), which holds the status legend and the other areas.

- **One Go process**, `cmd/server`, serves the HTTP API and runs the admin CLI (`trelis admin ...`). The binary is `trelis` (`bin/trelis` from `make build`, `/trelis` in the image); in development `go run ./cmd/server` runs it. Ingest runs as a Temporal workflow (ADR-0005), served by two workers inside the same process: the ingest work, and model calls on their own rate-limited queue.
- **Stores** (`compose.yaml`, `compose.dev.yaml`):
  - Postgres (ParadeDB image, `pgvector` and `pg_search`): the source of truth (ADR-0002). Schema in `migrations/`, applied by goose on every start.
  - S3-compatible object storage (silo in dev): Source Files and Figures (ADR-0006).
  - Neo4j: a rebuildable graph projection (ADR-0002). Only probed by `/readyz` today.
  - Temporal: runs the ingest workflow (ADR-0005); also probed by `/readyz`.
- **Layers** (ADR-0007): `internal/router` (chi, middleware) → `internal/handler` (HTTP ↔ service) → `internal/application/service` (use cases, transactions) → `internal/application/repository` (Postgres through `db.Store`) → `internal/db` (sqlc queries, `ExecTx`). Contracts between layers are in `internal/types/interfaces`; domain types in `internal/types`.
- **A request's path**: `requestID` → `accessLog` → `recoverer` (`internal/router/logging.go`) → `authenticate` (`internal/router/authn.go`, puts the Principal in the context) → handler → service (checks the Access List) → repository.
