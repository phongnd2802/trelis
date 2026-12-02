# Trelis

Trelis answers questions over a document collection and shows, with numbers,
which retrieval techniques actually help. The domain language is in
[GLOSSARY.md](GLOSSARY.md) and the design decisions in [docs/adr/](docs/adr/).

## Running it

```sh
make dev-up   # Postgres, Neo4j and Temporal in Docker (compose.dev.yaml)
make dev      # Trelis on the host, with the anydoc engine and the pinned tokenizer linked
```

`make stack-up` runs the whole stack, Trelis included, in Docker instead.
Run `make help` for every target.

With `server.swagger: true` (the default in `config/trelis.yaml`), the
Swagger UI at http://localhost:8080/swagger/index.html calls every route from
the browser: create a key with `go run ./cmd/server admin key create <principal>` (the
`trelis` binary: `trelis admin key create <principal>`) and paste
`Bearer <key>` into Authorize.

## Tracing

`tracing.enabled` is off by default; `make langfuse-up` runs a local Langfuse
and `make dev` exports traces to it once it is up (ADR-0014). With
`tracing.capture_content` on, the default, a trace also carries the prompts,
completions and tool input/output of each answer (ADR-0017). **Whoever can
read the tracing backend can then read every Document, Restricted ones
included**: Langfuse access is operator-level access, so never expose it
publicly. A public demo either turns `tracing.capture_content` off or uses its
own Langfuse.

## Tests

```sh
make test              # unit tests; no Docker, no Rust
make test-integration  # the HTTP API end to end; needs Docker
```

The integration tests in [internal/integration](internal/integration) build
Trelis, start Postgres (ParadeDB), Neo4j and
[silo](https://github.com/pgsty/silo) (S3-compatible object storage, a MinIO
fork) with [testcontainers](https://golang.testcontainers.org/), and drive
each Trelis process only through its HTTP API. Each test gets its own
database and bucket. Models are never called: every test gets
a fake OpenAI-compatible provider (`modeltest.FakeProvider` in
[internal/models/modeltest](internal/models/modeltest))
that serves Chat Completions, Responses, embeddings and rerank and answers
from what the test scripted. The first run pulls the container images, so it
takes a few minutes; later runs take about half a minute.

They need a Docker daemon the current user can reach. With Podman or a
non-default socket, set `DOCKER_HOST` (and, for rootless Podman,
`TESTCONTAINERS_RYUK_DISABLED=true`). To run one test:

```sh
go test -tags integration -count=1 -run TestMe ./internal/integration/
```
