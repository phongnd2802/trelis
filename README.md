# Trelis

**English** · [Tiếng Việt](README.vi.md)

Trelis is a permission-aware RAG service: it answers questions over a document
collection with cited sources, never lets a reader see a document they may not
read, and shows **with numbers** which retrieval techniques actually help.

Every technique in Trelis is measured on a public multi-hop benchmark
([MultiHop-RAG](https://github.com/yixuantt/MultiHop-RAG)) by an external eval
harness before it earns its place.

![Ask screen: a multi-hop question answered with inline citations](docs/images/ask-pipeline.png)

## Highlights

- **Hybrid retrieval with measured gains.** Dense (pgvector), BM25
  (pg_search), Reciprocal Rank Fusion, reranking, parent-child expansion,
  query rewrite, query decomposition and HyDE. Each one is a switch in a
  Retrieval Config and gets its own row in the Ablation Matrix.
- **Two ways to answer.** A *Pipeline Answer* (retrieve once, then write with
  citations) and an *Agent Answer* (a tool-calling loop over `chunk_search`
  and `document_read` that plans its own searches). Both stream over SSE.
- **Access control end to end.** Every Document has an Access List (Principals,
  Groups or everyone). Retrieval, citations, previews, figures and agent tools
  all filter by it, and the eval harness measures a **Leakage rate** on an
  adversarial access set: currently **0 of 30** probes.
- **MCP client with Tool Approval.** The agent can call External Tools on MCP
  servers (static headers or OAuth), with an allow-list, untrusted-result
  handling, per-call human approval and a block on outbound tools once a
  restricted Document has been read.
- **Robust ingest on Temporal.** Upload PDF, DOCX, XLSX, PPTX, Markdown, CSV or
  images. Parsing (in-process anydoc, with Docling OCR as fallback for scanned
  files), a structure-aware chunker (with a mode for Vietnamese legal
  documents) sized in the embedding model's own tokens,
  embedding in batches, and live progress over SSE. A reconciler repairs
  anything left half-done.
- **Citations you can check.** Click a citation and the exact cited Chunk is
  highlighted in the original file: on its PDF page (Docling layout boxes or a
  text-layer match) or in the parsed text.
- **Observability.** OpenTelemetry traces to Langfuse with prompts,
  completions, tool I/O, Prompt Versions and the model that actually answered.
  Prompts live as versioned YAML with content-hash versions, and
  `GET /version` reports the revision, prompt set and models.

## Results

All numbers come from the eval harness (`eval/`), with 95% bootstrap
confidence intervals in the full report. Retrieval rows use the stratified
500-question MultiHop-RAG Golden Set (441 scored) over all 609 corpus
documents, with `qwen3-embedding-8b` embeddings and `cohere/rerank-5-fast`.

**Retrieval** (Chunks of 512 runes):

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|
| BM25 | 0.621 | 0.744 | 0.780 | 0.659 |
| Dense | 0.630 | 0.779 | 0.797 | 0.678 |
| BM25 + dense (RRF) | 0.666 | 0.811 | 0.828 | 0.714 |
| **BM25 + dense + rerank** | **0.736** | **0.840** | **0.895** | **0.774** |

**Chunk size in embedding-model tokens** (BM25 + dense + rerank):

| Chunk size | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|
| 128 tokens | 0.729 | 0.838 | 0.898 | 0.771 |
| 256 tokens | 0.747 | 0.856 | 0.892 | 0.779 |

**Pipeline vs Agent Answer** (100 questions, BM25 + dense):

| Metric | Pipeline Answer | Agent Answer |
|---|---|---|
| Correctness | 0.690 | **0.859** |
| Faithfulness | 0.911 | 0.917 |
| Citation precision | 0.938 | 0.942 |
| Recall of evidence | 0.817 | 0.966 |
| Cost per Correct Answer | **$0.0024** | $0.0276 |

The agent answers correctly more often because it finds more of the evidence
(retrieval misses fall from 11% to 1%), at about 11 times the cost per correct
answer. Details, methods and every run file are in
[eval/baselines/README.md](eval/baselines/README.md).

## Screenshots

**Agent Answer:** the activity timeline shows each step, tool call, its
arguments and the sources it found.

![Agent Answer with its tool-call timeline](docs/images/ask-agent.png)

**Checkable citations:** clicking a citation opens the source with the cited
Chunk highlighted (here a Vietnamese DOCX).

![A cited Chunk highlighted in its source Document](docs/images/citation-highlight.png)

**Documents:** upload with an Access List, follow ingest live, preview the
original or the parsed Markdown.

![Documents page](docs/images/documents.png)

## Architecture

```mermaid
flowchart LR
    Web["Web app<br/>React · Vite · shadcn/ui"] -->|HTTP + SSE| API
    Eval["Eval harness<br/>Python · record/replay proxy"] -->|public HTTP API only| API
    subgraph Trelis["Trelis (one Go process)"]
        API["HTTP API<br/>chi · auth · Access Lists"] --> Svc["Services<br/>retrieve · answer · agent · MCP client"]
        Workers["Temporal workers<br/>ingest · rate-limited model calls"]
    end
    Svc --> PG[("Postgres (ParadeDB)<br/>pgvector · pg_search")]
    Workers --> PG
    Svc --> S3[("S3-compatible storage<br/>Source Files · Figures")]
    Workers --> S3
    Workers --> Temporal[(Temporal)]
    Workers --> Docling["Docling<br/>OCR fallback"]
    Svc --> Models["Model providers<br/>chat · embedding · rerank · judge"]
    Svc --> MCP["External MCP servers"]
    Svc -. traces .-> Langfuse[(Langfuse)]
```

- **Go backend:** layered (router → handler → service → repository → sqlc),
  Postgres as the single source of truth, migrations with goose, structured
  logging with zap, Swagger for every route.
- **Eval harness:** an external Python program that talks to Trelis only
  through its public API, so measurement cannot cheat. A record/replay model
  proxy makes reruns free and deterministic, and a 50-question smoke eval runs
  in CI as a regression gate.
- **Model roles:** every role (chat, embedding, rerank, judge, extraction)
  points at any OpenAI-compatible provider. The screenshots use
  `deepseek-v4-flash`, `qwen3-embedding-8b` and `cohere/rerank-5-fast`.

## Tech stack

Go · PostgreSQL (ParadeDB: pgvector, pg_search) · Temporal · S3 (silo / MinIO-compatible) ·
Neo4j · Docling · OpenTelemetry + Langfuse · MCP · React + TypeScript + Vite + Tailwind +
shadcn/ui · Python (uv) · Docker Compose · GitHub Actions · testcontainers

## Roadmap

Built so far: ingest, hybrid retrieval and query techniques, Pipeline and Agent
Answers, the MCP client with Tool Approval, per-Document access control, the
eval harness with the Ablation Matrix, and the web app.

In progress:

- **GraphRAG:** entity and relation extraction, cross-document entity
  resolution and a Neo4j projection, then graph search as a Retrieval Technique.
- **MCP server:** expose Trelis search to other agents over stdio and HTTP.
- **Wiki:** generated Summary, Entity and Index Pages, and wiki-first search.
- **OCR:** a VLM OCR engine measured against Docling, and image captions as
  searchable Chunks.
- **Demo:** a Vietnamese personal-income-tax corpus, `make demo`, and the
  Ablation Matrix published on GitHub Pages.

## Running it

Requirements: Docker, Go, [uv](https://docs.astral.sh/uv/) for the eval
harness and pnpm for the web app.

```sh
make dev-up    # Postgres, Neo4j, Temporal, S3 storage and Docling in Docker
make dev       # Trelis on the host, with the anydoc engine and the pinned tokenizer linked
make web-dev   # the web app at http://localhost:5173
```

`make stack-up` runs the whole stack, Trelis and the web app included, in
Docker instead (web app at http://localhost:3000). Run `make help` for every
target.

Point each model role at a provider with `TRELIS_MODELS_<ROLE>_BASE_URL`,
`_MODEL` and `_API_KEY` (for example in `.local/models.env`, which `make dev`
exports). Create an API key with `go run ./cmd/server admin key create
<principal>` and paste it into the web app, or into Swagger UI at
http://localhost:8080/swagger/index.html as `Bearer <key>`.

### Tracing

`tracing.enabled` is off by default; `make langfuse-up` runs a local Langfuse
and `make dev` exports traces to it once it is up. With
`tracing.capture_content` on, the default, a trace also carries the prompts,
completions and tool input/output of each answer. **Whoever can read the
tracing backend can then read every Document, Restricted ones included**:
Langfuse access is operator-level access, so never expose it publicly. A
public demo either turns `tracing.capture_content` off or uses its own
Langfuse.

### Tests

```sh
make test              # Go unit tests; no Docker, no Rust
make test-integration  # the HTTP API end to end; needs Docker
make web-test          # web app tests
make eval-test         # eval harness tests
make eval-smoke        # the 50-question smoke eval, replayed from fixtures
```

The integration tests in [internal/integration](internal/integration) build
Trelis, start Postgres (ParadeDB), Neo4j and
[silo](https://github.com/pgsty/silo) (S3-compatible object storage) with
[testcontainers](https://golang.testcontainers.org/), and drive each Trelis
process only through its HTTP API. Models are never called: every test gets a
fake OpenAI-compatible provider (`modeltest.FakeProvider` in
[internal/models/modeltest](internal/models/modeltest)) that answers from what
the test scripted.

They need a Docker daemon the current user can reach. With Podman or a
non-default socket, set `DOCKER_HOST` (and, for rootless Podman,
`TESTCONTAINERS_RYUK_DISABLED=true`). To run one test:

```sh
go test -tags integration -count=1 -run TestMe ./internal/integration/
```
