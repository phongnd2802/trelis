-- MCP server authentication (#244): a stored HTTP MCP server authenticates to
-- the system it calls with no authentication, one static header, or OAuth 2.1
-- Authorization Code as the MCP Authorization specification defines it. YAML
-- entries are unchanged and always read as auth_kind 'none'.
--
-- Every secret is ciphertext written by internal/secrets with an AAD naming
-- this row and the field, so a value copied to another row or column fails to
-- open. Without TRELIS_SECRET_KEY nothing that needs a secret is stored or
-- used (ADR-0013).
--
-- oauth_client_id is the operator's pre-registered client. Empty means the
-- server registers itself with Dynamic Client Registration on Connect.
-- header_name is the static header a 'header' server sends on every request.
-- +goose Up
ALTER TABLE mcp_servers
    ADD COLUMN auth_kind text NOT NULL DEFAULT 'none'
        CHECK (auth_kind IN ('none', 'header', 'oauth')),
    ADD COLUMN header_name text NULL,
    ADD COLUMN header_value_enc bytea NULL,
    ADD COLUMN oauth_client_id text NULL,
    ADD COLUMN oauth_client_secret_enc bytea NULL,
    ADD COLUMN auth_generation bigint NOT NULL DEFAULT 0;

COMMENT ON COLUMN mcp_servers.auth_kind IS
    'How the server authenticates: none, header (one static header) or oauth (MCP Authorization)';
COMMENT ON COLUMN mcp_servers.header_value_enc IS
    'The static header value, sealed with the server ID and header_value as AAD';
COMMENT ON COLUMN mcp_servers.oauth_client_id IS
    'The pre-registered OAuth client id; empty means Dynamic Client Registration';
COMMENT ON COLUMN mcp_servers.oauth_client_secret_enc IS
    'The pre-registered OAuth client secret, sealed with the server ID and oauth_client_secret as AAD';
COMMENT ON COLUMN mcp_servers.auth_generation IS
    'Bumped when the url, auth kind, client id or a secret changes; a token exchange started under an older generation writes nothing';

-- One row per OAuth server: what a restart needs to rebuild the client and
-- token and refresh without a browser. The client is the one the tokens were
-- issued to, so a Dynamic Client Registration client lives here too.
-- needs_reconnect keeps a server whose refresh was refused out of the tool set
-- until an operator connects it again.
CREATE TABLE mcp_server_oauth_tokens (
    server_id           uuid        PRIMARY KEY REFERENCES mcp_servers(id) ON DELETE CASCADE,
    access_token_enc    bytea       NOT NULL,
    refresh_token_enc   bytea       NULL,
    token_type          text        NOT NULL DEFAULT '',
    expires_at          timestamptz NULL,
    token_url           text        NOT NULL,
    auth_style          integer     NOT NULL DEFAULT 0,
    client_id           text        NOT NULL,
    client_secret_enc   bytea       NULL,
    scopes              text[]      NOT NULL DEFAULT '{}',
    needs_reconnect     boolean     NOT NULL DEFAULT false,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE mcp_server_oauth_tokens IS
    'The OAuth tokens one stored MCP server holds, encrypted at rest';
COMMENT ON COLUMN mcp_server_oauth_tokens.access_token_enc IS
    'The access token, sealed with the server ID and access_token as AAD';
COMMENT ON COLUMN mcp_server_oauth_tokens.refresh_token_enc IS
    'The refresh token, sealed with the server ID and refresh_token as AAD';
COMMENT ON COLUMN mcp_server_oauth_tokens.token_url IS
    'The discovered token endpoint the tokens were issued by';
COMMENT ON COLUMN mcp_server_oauth_tokens.auth_style IS
    'How the token endpoint expects the client: 0 auto-detect, 1 in params, 2 in the Authorization header';
COMMENT ON COLUMN mcp_server_oauth_tokens.client_secret_enc IS
    'The client secret the tokens were issued to, sealed with the server ID and client_secret as AAD';
COMMENT ON COLUMN mcp_server_oauth_tokens.needs_reconnect IS
    'The last refresh was refused or the server stopped accepting the token; its tools stay out until Connect runs again';

-- +goose Down
DROP TABLE mcp_server_oauth_tokens;
ALTER TABLE mcp_servers
    DROP COLUMN auth_generation,
    DROP COLUMN oauth_client_secret_enc,
    DROP COLUMN oauth_client_id,
    DROP COLUMN header_value_enc,
    DROP COLUMN header_name,
    DROP COLUMN auth_kind;