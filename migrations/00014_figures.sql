-- Figures: the images taken out of a Document when it is parsed (ADR-0006).
-- The bytes live in the bucket under object_key; this table is the source of
-- truth for which Figures exist, and the ID is deterministic per upload and
-- seq so a retried parse writes the same Figures.
-- +goose Up
CREATE TABLE figures (
    id           uuid        PRIMARY KEY,
    document_id  uuid        NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    -- The upload the Figure was taken out of. A Figure of an upload that is
    -- no longer current is never served.
    upload_id    uuid        NOT NULL,
    -- Position in the Document's Markdown among the kept Figures, from 1.
    seq          int         NOT NULL CHECK (seq > 0),
    -- The media type served back: the sniffed raster type when the bytes are
    -- one, else the type the container declared.
    media_type   text        NOT NULL,
    object_key   text        NOT NULL,
    alt          text        NOT NULL DEFAULT '',
    section      text        NOT NULL DEFAULT '',
    size_bytes   bigint      NOT NULL CHECK (size_bytes >= 0),
    -- NULL when no decoder could read the dimensions, such as EMF or SVG.
    width        int,
    height       int,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (document_id, upload_id, seq)
);
COMMENT ON COLUMN figures.seq IS 'Position of the Figure in its Document, from 1';
COMMENT ON COLUMN figures.object_key IS 'Key of the Figure bytes in the object store';
CREATE INDEX figures_document_id_idx ON figures (document_id);

-- +goose Down
DROP TABLE figures;
