-- name: DeleteFiguresByDocument :exec
DELETE FROM figures WHERE document_id = $1;

-- name: InsertFigure :exec
INSERT INTO figures (id, document_id, upload_id, seq, media_type, object_key,
                     alt, section, size_bytes, width, height)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- One Figure by ID, only while its upload is the Document's current upload.
-- A Figure of a replaced upload and one that never existed answer the same
-- no-row result, so a client cannot tell a superseded Figure from a missing
-- one. The Access List check is the service's, before this query runs.
-- name: GetCurrentUploadFigure :one
SELECT f.id, f.document_id, f.upload_id, f.seq, f.media_type, f.object_key,
       f.alt, f.section, f.size_bytes, f.width, f.height, f.created_at
FROM figures f
JOIN documents d ON d.id = f.document_id
WHERE f.id = @id
  AND f.document_id = @document_id
  AND f.upload_id = d.upload_id;
