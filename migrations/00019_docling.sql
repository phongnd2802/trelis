-- Records which parser turned a Document's Source File into Markdown, and
-- which pages of a Docling-converted Source File each Chunk covers.
-- +goose Up
ALTER TABLE documents ADD COLUMN parser text
    CHECK (parser IN ('plaintext', 'anydoc', 'docling'));
COMMENT ON COLUMN documents.parser IS
    'Parser that produced the Document''s parsed Markdown; NULL for Documents ingested before it was recorded';

ALTER TABLE chunks ADD COLUMN pages int[];
COMMENT ON COLUMN chunks.pages IS
    '1-based Source File pages the Chunk covers, from a Docling layout; NULL for Chunks not parsed by Docling';

-- +goose Down
ALTER TABLE chunks DROP COLUMN pages;
ALTER TABLE documents DROP COLUMN parser;