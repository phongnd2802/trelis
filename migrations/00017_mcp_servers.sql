-- MCP servers (#242): the HTTP MCP servers an operator stores through the
-- API, whose External Tools an Agent Answer may call beside the ones named in
-- mcp.servers. Only the http transport is stored: a command typed into a web
-- form would run on the Trelis host. A stored change applies to the next
-- Agent Answer without a restart (ADR-0012).
--
-- timeout_ms NULL means the 30s default. tools is the allow-list of
-- server-side tool names, in the order the model is offered them.
-- +goose Up
CREATE TABLE mcp_servers (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text        NOT NULL UNIQUE,
    url         text        NOT NULL,
    timeout_ms  bigint      NULL CHECK (timeout_ms IS NULL OR timeout_ms > 0),
    tools       text[]      NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE mcp_servers IS 'HTTP MCP servers an operator manages through the API';
COMMENT ON COLUMN mcp_servers.timeout_ms IS
    'Timeout of connecting and each External Tool call in milliseconds; NULL takes the 30s default';
COMMENT ON COLUMN mcp_servers.tools IS
    'Allow-listed server-side tool names; a tool the server offers but this list leaves out is never offered';

-- +goose Down
DROP TABLE mcp_servers;