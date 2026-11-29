-- Access Lists can include everyone (#231): a Document flagged everyone is
-- readable by every Principal, including ones created after the upload.
-- Existing Documents stay Restricted because the column defaults to false.
-- The flag lives on the Document row, not in a grant row, so a Principal
-- created later is covered without being listed.
-- +goose Up
ALTER TABLE documents ADD COLUMN everyone boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN documents.everyone IS
    'The Access List includes everyone: every Principal may read the Document';

-- The one place that decides whether a Principal can read a Document: the
-- Document includes everyone, or its Access List names them or a Group they
-- are in. Membership is read on every call, so a change takes effect on the
-- next request. A plain SQL function, so the planner inlines it into the
-- queries that use it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION can_read_document(doc uuid, principal uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
               SELECT 1 FROM documents d
               WHERE d.id = doc AND d.everyone)
        OR EXISTS (
               SELECT 1 FROM document_principals dp
               WHERE dp.document_id = doc AND dp.principal_id = principal)
        OR EXISTS (
               SELECT 1 FROM document_groups dg
               JOIN group_members m ON m.group_id = dg.group_id
               WHERE dg.document_id = doc AND m.principal_id = principal)
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION can_read_document(doc uuid, principal uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
               SELECT 1 FROM document_principals dp
               WHERE dp.document_id = doc AND dp.principal_id = principal)
        OR EXISTS (
               SELECT 1 FROM document_groups dg
               JOIN group_members m ON m.group_id = dg.group_id
               WHERE dg.document_id = doc AND m.principal_id = principal)
$$;
-- +goose StatementEnd
ALTER TABLE documents DROP COLUMN everyone;
