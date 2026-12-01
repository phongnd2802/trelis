# HTTP API and developer surface

Part of the [feature map](../feature-map.md), which holds the status legend and the other areas.

| Feature | Status | Where | Entry points | Tests | Decisions / issues |
|---|---|---|---|---|---|
| Liveness and readiness probes (Postgres, storage, Neo4j, Temporal) | done | `internal/router/router.go`, `internal/router/ready.go` | `GET /healthz`, `GET /readyz` | `internal/router/ready_test.go` | #12, #13 |
| Graceful shutdown | done | `internal/router/serve.go` | SIGINT/SIGTERM; `server.shutdown_timeout` | `internal/router/serve_test.go` | #12 |
| Response envelope and application errors | done | `internal/handler/response.go`, `internal/errors/` | — | `internal/handler/document_test.go` | — |
| Swagger UI and generated spec | done | `internal/apidocs/` (generated), swag annotations on handlers | `/swagger/index.html`, `/swagger/doc.json`; `server.swagger`; `make swagger` | `internal/router/swagger_test.go` | #117 |
| Request ID, access log, panic recoverer | done | `internal/router/logging.go` | `X-Request-Id` response header | `internal/router/logging_test.go` | ADR-0008, #119 |
| Build version: the linked git revision, the Prompt Set Version, every Prompt Version, each configured model role and the effective chunking configuration (strategy, chunk size and overlap, parent-child and parent chunk size) | done | `internal/buildinfo/`, `internal/handler/version.go`, `internal/types/version.go`, `scripts/revision.sh` | `GET /version` | `internal/buildinfo/buildinfo_test.go`, `internal/router/version_test.go`, `internal/integration/version_test.go` | #264, #272 |
