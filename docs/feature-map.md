# Feature map

What Trelis can do today, where each piece lives, and what is planned, split into one file per area under `docs/features/`. Open the area you are working in before exploring the code. Terms are the ones in `GLOSSARY.md`; decisions are in `docs/adr/`. Paths in backticks in these files are checked by `scripts/check-feature-map.sh` (run by `make lint`), so a renamed or deleted file fails the build until its area file is updated.

Status: **done** (built, tested, reachable), **partial** (code exists but nothing in the running service calls it yet), **planned** (only an issue).

- [System at a glance](features/system.md): the one Go process, the stores, the layers and a request's path through the middleware.
- [Documents and access](features/documents-and-access.md): Principals, Groups, API keys, authentication, upload, Access Lists (including everyone), re-upload, delete, Chunks, Figures, Source Files, parsed Markdown, Leakage.
- [Retrieval](features/retrieval.md): the Retrieval Techniques (dense, BM25, hybrid RRF, rerank, parent-child, query rewrite, query decomposition, HyDE) and `POST /retrieve`.
- [Answering](features/answering.md): Pipeline Answers, streamed answers, Agent Answers and their tools, External Tools over MCP, Tool Approval, Conversations.
- [Ingest](features/ingest.md): parsing, supported file types, the chunker, the Temporal ingest workflow, embeddings, ingest progress, OCR.
- [Model clients](features/model-clients.md): the chat, embedding and rerank roles, their protocols and the fake provider for tests.
- [HTTP API and developer surface](features/http-api.md): probes, graceful shutdown, the response envelope and errors, Swagger, request logging.
- [Frontend](features/frontend.md): the web app under `web/`.
- [Eval harness](features/eval-harness.md): the Python harness under `eval/`: Benchmark Corpus, Golden Sets, Ablation Runs, the record/replay proxy, the smoke eval and gate, baselines, the Ablation Matrix report, Graders, versioned Judge Specs and their Judge Fingerprints, per-fingerprint Calibration, Leakage.
- [Platform](features/platform.md): config, logging, Postgres and migrations, the local stack, CI, integration tests, tracing.
- [Planned areas](features/planned.md): one line per roadmap milestone and the issues still open in it.
