# Trelis

Trelis answers questions over a document collection and shows, with numbers, which retrieval techniques actually help.

## Language

### Documents and access

**Document**:
One ingested file, the unit that access is granted on.
_Avoid_: Knowledge, file (when meaning the ingested unit)

**Source File**:
The bytes a Principal uploaded for a Document, kept exactly as uploaded.
_Avoid_: Original, raw file, attachment

**Upload**:
One copy of a Document's Source File, written under its own upload ID; re-uploading replaces the Document's previous Upload.
_Avoid_: Version (when meaning the upload), revision

**Figure**:
An image inside a Document (a photo, chart or scanned table), taken out when the Document is parsed; readable only by a Principal who can read that Document.
_Avoid_: Media, image (in prose), picture, asset

**Chunk**:
A contiguous piece of a Document's text that is retrieved and cited on its own.
_Avoid_: Passage, segment

**Converter**:
A service outside Trelis that turns a Source File the parser cannot index (a scan, or a format anydoc rejects) into Markdown and a page layout, which ingest then chunks and indexes. A Document records the name of whatever produced its Markdown as its `parser` (`plaintext`, `anydoc` or `docling`), so Docling is a Converter whose recorded parser name is `docling`; the conversion step and the service stay a Converter.
_Avoid_: OCR engine (when meaning the whole converter)

**Ingest Event**:
One step of a Document's ingest, recorded in order with a sequence number per Document, so a client can follow the progress as a Server-Sent Events stream and resume from the last event it saw.
_Avoid_: Ingest log, progress message, progress event

**Parent Chunk**:
A wider window of a Document's text around consecutive Chunks, stored to give an answer more context; it is never embedded or searched itself.
_Avoid_: Parent document, context chunk

**Principal**:
The identity a question is asked as; it belongs to zero or more Groups.
_Avoid_: User (when meaning the asking identity), account, tenant

**Operator**:
A Principal flagged by the admin CLI to manage Group membership through the HTTP API; it is how the person who runs Trelis acts through the API.
_Avoid_: Superuser

**Group**:
A named set of Principals that access can be granted to at once.
_Avoid_: Role, team

**Access List**:
The Principals and Groups allowed to read a Document, or everyone including Principals created later; anything derived from that Document is readable only by them. It grants reading, and only the uploader can delete the Document.
_Avoid_: Permission, ACL (in prose), RBAC

**Restricted Document**:
A Document whose Access List does not include everyone.
_Avoid_: Private document, confidential document

**Leakage**:
Any part of a Document that a Principal cannot read showing up in what Trelis returns to that Principal.
_Avoid_: Data leak, permission bug

### Knowledge graph and wiki

**Extraction**:
The entities and relations an LLM read out of one Chunk, kept as the raw record everything graph-shaped is rebuilt from.
_Avoid_: Graph data, triples

**Entity**:
One real-world thing or concept, the same across all Documents that mention it (e.g. "Bộ Tài chính" is one Entity, however many Documents name it).
_Avoid_: Node, canonical entity (in prose), concept (as a separate kind)

**Mention**:
One appearance of an Entity in one Chunk, which is the evidence that Entity is known through.
_Avoid_: Occurrence, reference

**Relation**:
A stated link between two Entities, backed by the Chunks it was read from.
_Avoid_: Edge, relationship, triple

**Entity Resolution**:
Deciding which Mentions, across Documents, are the same Entity.
_Avoid_: Dedup, merging, linking

**Wiki Page**:
A read-only page Trelis writes from its sources, cited back to Chunks; readable only by a Principal who can read every Document it was written from.
_Avoid_: Article, note

**Summary Page**:
The Wiki Page for one Document.
_Avoid_: Document summary

**Entity Page**:
The Wiki Page for one Entity, written from all of that Entity's Mentions.
_Avoid_: Concept page, topic page

**Index Page**:
The Wiki Page that introduces the whole Corpus and points into the other Wiki Pages.
_Avoid_: Home page, table of contents

### Conversations

**Conversation**:
An ordered set of question and answer turns owned by one Principal, whose earlier turns a follow-up question carries into retrieval.
_Avoid_: Chat, session, thread

**Conversation History**:
The turns of the current conversation, carried forward (and compacted) so follow-up questions make sense.
_Avoid_: Short-term memory, context

**Memory**:
A fact or preference about one Principal, kept across conversations and recalled when relevant; never visible to another Principal.
_Avoid_: Long-term memory, profile

### Answering

**Pipeline Answer**:
An answer produced by a fixed sequence of retrieval and generation steps.
_Avoid_: RAG mode, simple mode

**Answer Event**:
One event of a streamed answer, pipeline or agent, numbered in order with a sequence number per answer, so a client can follow the answer as a Server-Sent Events stream and resume from the last event it saw.
_Avoid_: Token message, SSE message

**Agent Answer**:
An answer produced by a model that decides, step by step, which tools to call before answering.
_Avoid_: Agentic mode, deep mode

**External Tool**:
A tool offered by an MCP server outside Trelis that an agent is allowed to call.
_Avoid_: Plugin, integration, MCP tool (when meaning only outside ones)

**Tool Approval**:
A Principal's yes or no to one External Tool call, given before the call runs.
_Avoid_: Confirmation, consent

### Prompts

**Prompt Version**:
The first 8 hex characters of the sha256 over one prompt's parsed name, system, user and variables, so a comment or formatting edit leaves it unchanged and a text edit changes it.
_Avoid_: Prompt revision, prompt hash

**Prompt Set Version**:
The hash over the sorted (prompt, Prompt Version) pairs of every prompt in the build, logged once at startup.
_Avoid_: Model version, prompt revision

### Corpora and evaluation

**Corpus**:
A set of documents ingested together so they can be searched and questioned as one body of knowledge.
_Avoid_: Dataset (when meaning the documents), collection

**Benchmark Corpus**:
A public Corpus with published questions and labeled evidence (MultiHop-RAG), used to produce numbers that others can compare against.
_Avoid_: Test data

**Demo Corpus**:
The Vietnamese legal documents (laws, decrees, circulars and the references between them) used to show Trelis on a real domain.
_Avoid_: Sample data

**Golden Set**:
A fixed list of questions, each with its expected answer and the evidence that supports it, against which Trelis is scored.
_Avoid_: Test set, QA pairs

**Retrieval Technique**:
One way of finding evidence (e.g. BM25, dense, hybrid fusion, rerank, query rewrite, query decomposition, HyDE, graph search, agentic search) that can be switched on or off on its own.
_Avoid_: Strategy, mode, feature

**Retrieval Config**:
A named combination of Retrieval Techniques that is switched on together.
_Avoid_: Pipeline, preset

**Sub-question**:
One self-contained question that query decomposition splits a multi-hop question into, retrieved for on its own.
_Avoid_: Sub-query, decomposed query

**Hypothetical Answer**:
The passage the chat role writes as if it appeared in a document answering the question, which dense retrieval embeds in place of the query when the `hyde` stage is on.
_Avoid_: Fake answer, synthetic document

**Reciprocal Rank Fusion (RRF)**:
The way several Retrieval Techniques' ranked lists become one: a Chunk scores the sum of 1/(k + rank) over the lists that carry it, with 1-based ranks and k a per-request constant (default 60).
_Avoid_: Score blending, rank merge

**Ablation Run**:
One scoring of a Golden Set under one Retrieval Config, recording quality, latency and cost.
_Avoid_: Eval job, experiment

**Chunking Variant**:
One named chunking configuration (strategy, Chunk size and overlap, parent-child settings) that a chunking ablation ingests the whole Benchmark Corpus under, in its own throwaway Trelis.
_Avoid_: Chunk preset, chunking profile

**Ablation Matrix**:
The table of Ablation Runs across Retrieval Configs that shows what each Retrieval Technique adds.
_Avoid_: Leaderboard, benchmark results

**Grader**:
One check that scores an answer on one aspect, either by rule or by a judge model, and says when it could not score or had nothing to score. A Grader's version is the `major` of its Judge Spec.
_Avoid_: Metric (when meaning the check itself), evaluator, scorer

**Judge Spec**:
The versioned YAML file in `eval/judges/` that holds one judge-based Grader's prompt, model, request params, parser id and `major`.
_Avoid_: Judge config, prompt file, grader definition

**Judge Fingerprint**:
The first 12 hex characters of the canonical digest over a Judge Spec's parsed fields, naming one exact judge and distinct from its Grader's `major`.
_Avoid_: Spec hash, prompt hash, version (when meaning the exact identity)

**Calibration**:
Measuring a judge-based Grader's Grades against a person's labels, stored per Judge Fingerprint and reported as agreement and Cohen's kappa.
_Avoid_: Validation, benchmark, evaluation score

**Slice**:
A named subset of a Golden Set (e.g. comparison questions, three-hop questions, adversarial access questions) reported on its own.
_Avoid_: Segment, bucket, category

**Failure Attribution**:
Labeling each wrong answer by the stage that failed: retrieval miss (the evidence was never retrieved), generation error (evidence retrieved, answer wrong) or citation error (answer right, cited wrongly).
_Avoid_: Error analysis, root cause

**Cost per Correct Answer**:
What a Retrieval Config spends per question, divided by the share of questions it answers correctly.
_Avoid_: Cost efficiency, ROI
