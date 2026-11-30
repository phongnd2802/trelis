# Planned areas

Part of the [feature map](../feature-map.md), which holds the status legend and the other areas.

One line per roadmap milestone (#1); the issues hold the detail.

- **Retrieval** (BM25 + vector hybrid, RRF fusion, rerank, query techniques): dense retrieval-only, BM25 alone, hybrid RRF fusion, the rerank stage, parent-child expansion, query rewrite, query decomposition and HyDE are [done](retrieval.md) (#32, #33, #34, #35, #36, #44, #46, #47); the remaining query techniques are Week 3 (#4).
- **Pipeline Answer** with citations, generation graders: the Pipeline Answer itself is [done](answering.md) (#42), streamed answers and conversation history with query rewrite are [done](answering.md) (#43, #44) and the correctness, faithfulness and citation-precision Graders are [done](eval-harness.md) (#48, #49); Memory is Week 3 (#4).
- **GraphRAG**: Extractions, cross-document Entity Resolution, Neo4j projection, graph read API: Week 4 (#5), ADR-0003, #56, #60, #61.
- **Agent Answer, tools, MCP server**: the Agent Answer loop with `chunk_search` and `document_read` is [done](answering.md) (#66), External Tools with their allow-list are [done](answering.md) (#71), Tool Approval is [done](answering.md) (#72), and blocking External Tools after a Restricted Document is [done](answering.md) (#73); the graph and wiki tools and the MCP server are Week 5–6 (#6), #67, #69, #70.
- **Wiki** (Summary, Entity and Index Pages), **MCP client**: the client with its allow-list, untrusted results, Tool Approval and the Restricted Document block is [done](answering.md) (#71–#73); Week 6 (#7), #62–#65.
- **Eval harness** (external Python, Golden Set, Ablation Matrix): the skeleton is in [Eval harness](eval-harness.md) (#38), Retrieval Ablation Runs are done (#39), the record/replay proxy is done (#41), the Ablation Matrix report with its Slices, Failure Attribution, Tokens and Cost per Correct Answer sections is done (#40, #50, #51) and the Grader registry with answer correctness, faithfulness, citation precision and answer Ablation Runs is done (#48, #49), Ablation Runs under an `agent:` config with their matrix row are done (#68) and judge Calibration is done (#52), the Leakage rate and the versioned adversarial access set are done (#55) and the CI smoke eval with its regression gate is done (#53), with #81, #82 and #88 remaining.
- **Frontend, demo**: the Ask screen with streamed Pipeline Answers, clickable citations and each cited Chunk's Figures is [done](frontend.md) (#83, #106); the remaining demo work is Week 8 (#9), #84, #86, #87 and #89.
