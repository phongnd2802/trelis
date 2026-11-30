-- Stores one MCP server and returns it with the ID and timestamps Postgres
-- assigned. A taken name is a unique violation the repository maps to its
-- already-exists error.
-- name: CreateMCPServer :one
INSERT INTO mcp_servers (name, url, timeout_ms, tools)
VALUES (sqlc.arg(name), sqlc.arg(url), sqlc.narg(timeout_ms), sqlc.arg(tools))
RETURNING *;

-- Every stored MCP server, by name.
-- name: ListMCPServers :many
SELECT * FROM mcp_servers ORDER BY name;

-- Replaces the endpoint, timeout and allow-list of one stored server. The name
-- cannot change, and zero rows is the repository's not-found error.
-- name: UpdateMCPServer :one
UPDATE mcp_servers
SET url = sqlc.arg(url),
    timeout_ms = sqlc.narg(timeout_ms),
    tools = sqlc.arg(tools),
    updated_at = now()
WHERE name = sqlc.arg(name)
RETURNING *;

-- Deletes one stored server. Zero rows is the repository's not-found error.
-- name: DeleteMCPServer :one
DELETE FROM mcp_servers WHERE name = sqlc.arg(name) RETURNING name;