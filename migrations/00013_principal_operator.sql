-- Operators may change Group membership through the HTTP API (#54). Only the
-- admin CLI sets the flag; GET /me shows it to the Principal themselves.
-- +goose Up
ALTER TABLE principals ADD COLUMN is_operator boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN principals.is_operator IS
    'Whether the Principal may add and remove Group members through the HTTP API';

-- +goose Down
ALTER TABLE principals DROP COLUMN is_operator;
