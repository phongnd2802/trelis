-- name: DeleteChunksByDocument :exec
DELETE FROM chunks WHERE document_id = $1;

-- name: DeleteParentChunksByDocument :exec
DELETE FROM parent_chunks WHERE document_id = $1;

-- name: InsertParentChunk :one
INSERT INTO parent_chunks (document_id, seq, content, context_header, start_offset, end_offset)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id;

-- parent_id is NULL when the Document was ingested without parent-child
-- mode, or before it was enabled, and the ID of the Parent Chunk the Chunk
-- belongs to otherwise. A NULL means a reader falls back to the Chunk itself.
-- pages is set only for a Chunk parsed from a Docling conversion, where the
-- layout maps its rune range onto Source File pages.
-- name: InsertChunk :exec
INSERT INTO chunks (document_id, seq, content, context_header, start_offset, end_offset, parent_id, pages)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.narg(parent_id), sqlc.narg(pages)::int[]);

-- One batch of embedding work: the Chunks of a seq range that the embed
-- activity has not written a vector for yet. Re-running a range, as a retry
-- does, skips the Chunks already done.
-- name: ListUnembeddedChunksByDocument :many
SELECT id, seq, content, context_header, start_offset, end_offset
FROM chunks
WHERE document_id = sqlc.arg(document_id)
  AND seq >= sqlc.arg(from_seq)
  AND seq < sqlc.arg(to_seq)
  AND embedding IS NULL
ORDER BY seq;

-- The vector goes in as its text form and is cast here, which is also what
-- keeps sqlc from having to map the vector type. execrows lets the caller
-- notice a Chunk that disappeared between listing and updating.
-- name: SetChunkEmbedding :execrows
UPDATE chunks
SET embedding = sqlc.arg(embedding)::text::vector,
    embedding_model = sqlc.arg(embedding_model)::text
WHERE id = sqlc.arg(id);

-- name: CountChunksWithoutEmbedding :one
SELECT count(*) FROM chunks WHERE document_id = $1 AND embedding IS NULL;

-- One Chunk by ID, only when the caller can read its Document. A Chunk of a
-- Document the caller cannot read, and one that does not exist, answer the
-- same no-row result, so the caller cannot tell them apart (ADR-0004). The
-- embedding is left out: no read path serves it.
-- name: GetReadableChunk :one
SELECT c.id, c.document_id, c.seq, c.content, c.context_header,
       c.start_offset, c.end_offset, c.created_at, c.pages
FROM chunks c
JOIN documents d ON d.id = c.document_id
WHERE c.id = @id AND can_read_document(d.id, @principal_id::uuid);

-- A Document's Chunks from from_seq on, in seq order, only when the caller
-- can read the Document (ADR-0004). document_read reads a Document a
-- chunk_search result named, so the query is ordered by seq and cut to the
-- caller's limit. The readable check is part of the query, so a Chunk of a
-- Document the caller cannot read can never be returned.
-- name: ListReadableDocumentChunks :many
SELECT c.id, c.document_id, c.seq, c.content, c.context_header,
       c.start_offset, c.end_offset, c.created_at, c.pages
FROM chunks c
JOIN documents d ON d.id = c.document_id
WHERE c.document_id = @document_id
  AND c.seq >= @from_seq
  AND can_read_document(d.id, @principal_id::uuid)
ORDER BY c.seq
LIMIT @chunk_limit;

-- Dense retrieval: rank the Chunks of the readable Documents by cosine
-- similarity to the query vector. Exact scan on purpose: no HNSW index yet,
-- so recall is perfect while the eval baseline is built; add the index when
-- latency, not recall, is the constraint. Only Chunks embedded by the same
-- model are comparable, and NULL embeddings cannot be searched at all.
--
-- #143: the generic plan re-parsed the repeated query-vector ::text::vector
-- cast for every Chunk; query_vec casts it once. The readable-ID filter stays
-- in the scan so the Access List limits the work.
--
-- #139: the distance is guarded by CASE because a plan may evaluate it before
-- the model filter, and a Chunk of another model may have another dimension.
-- The model filter stays in the scan too, so it narrows the rows before any
-- scoring. A NULL score (another model or no embedding) or a NaN score (a
-- zero-norm vector) can never be a match; NaN would also break JSON encoding.
-- name: SearchDenseChunks :many
WITH query_vec AS MATERIALIZED (SELECT sqlc.arg(query_embedding)::text::vector AS embedding)
SELECT id, document_id, seq, content, context_header, parent_id, score
FROM (
    SELECT chunks.id, chunks.document_id, chunks.seq, chunks.content, chunks.context_header, chunks.parent_id,
           (1 - CASE WHEN chunks.embedding_model = sqlc.arg(embedding_model)::text
                     THEN chunks.embedding <=> query_vec.embedding END)::float8 AS score
    FROM chunks, query_vec
    WHERE document_id = ANY(sqlc.arg(document_ids)::uuid[])
      AND embedding_model = sqlc.arg(embedding_model)::text
      AND chunks.embedding IS NOT NULL
) ranked
WHERE score <> 'NaN'::float8
ORDER BY score DESC, id
LIMIT sqlc.arg(top_k);

-- BM25 retrieval: rank the Chunks of the readable Documents by pg_search's
-- BM25 score over the text dense embeds, ContextHeader + "\n\n" + Content.
-- The index has that text twice, exact and ASCII-folded, so a query typed
-- without diacritics ("thue tncn") matches "thuế TNCN" and one typed with
-- diacritics matches the exact field.
--
-- The readable-ID filter is indexed and stays in the scan: pg_search pushes
-- it into the Tantivy query before the top-K, so a Chunk the caller cannot
-- read neither comes back nor takes a readable Chunk's place (ADR-0004).
--
-- ||| is a match-disjunction query, not the Tantivy query-string parser: it
-- tokenizes the query like the field, so punctuation in a caller's query is
-- only a separator and cannot error or change its meaning.
--
-- The text expression below must stay identical to the index's expression in
-- migrations/00008_bm25_chunks.sql: pg_search only uses the index when it
-- matches exactly. Both index and query the stored, untrimmed text
-- ContextHeader || E'\n\n' || Content. Ingest's chunkText embeds the same
-- fields with Content trimmed; that differs only in surrounding whitespace,
-- which the word tokenizer ignores, so the indexed words are the same.
--
-- Ties are ordered by the Chunk text with COLLATE "C", not by its random
-- UUID, so two fresh ingests of the same Documents return the same order: the
-- CI smoke eval's replayed prompts and metrics depend on it (#53). COLLATE
-- "C" keeps the order byte-wise whatever the database's locale is. The ID is
-- the last resort only when the text itself is identical, where either order
-- shows the model the same prompt.
-- name: SearchBM25Chunks :many
SELECT id, document_id, seq, content, context_header, parent_id, score::float8 AS score
FROM (
    SELECT chunks.id, chunks.document_id, chunks.seq, chunks.content, chunks.context_header, chunks.parent_id,
           pdb.score(chunks) AS score
    FROM chunks
    WHERE chunks.document_id = ANY(sqlc.arg(document_ids)::uuid[])
      AND ((chunks.context_header || E'\n\n' || chunks.content)::pdb.alias('chunk_text') ||| sqlc.arg(query)::text
        OR (chunks.context_header || E'\n\n' || chunks.content)::pdb.alias('chunk_text_folded') ||| sqlc.arg(query)::text)
    ORDER BY pdb.score(chunks) DESC, chunks.context_header COLLATE "C", chunks.content COLLATE "C", chunks.id
    LIMIT sqlc.arg(top_k)
) ranked
ORDER BY score DESC, context_header COLLATE "C", content COLLATE "C", id;

-- Parent Chunks of the readable Documents (#36): retrieval matches Chunks,
-- then replaces them with the Parent Chunks they link to. The readable-ID
-- filter is part of the query, so a Parent Chunk of a Document the caller
-- cannot read is never returned even when a stale Chunk still links to it
-- (ADR-0004).
-- name: ListParentChunks :many
SELECT id, document_id, seq, content, context_header, start_offset, end_offset, created_at
FROM parent_chunks
WHERE document_id = ANY(sqlc.arg(document_ids)::uuid[])
  AND id = ANY(sqlc.arg(parent_ids)::uuid[])
ORDER BY document_id, seq;
