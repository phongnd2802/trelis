# MCP server secrets are sealed at rest, and OAuth runs through the SDK

#244 lets a stored HTTP MCP server authenticate to the system it calls: with no authentication, with one static header, or through OAuth 2.1 Authorization Code as the MCP Authorization specification defines it. This ADR records how the secrets are stored, why the API never returns one, how the browser consent reaches a public callback, and how a token that stops working leaves the tool set.

## Every secret is AES-256-GCM ciphertext bound to its row and field

The static header value, a pre-registered client secret, the access and refresh tokens, and a client secret Dynamic Client Registration issues are all encrypted with AES-256-GCM (`internal/secrets`) before they reach Postgres. A ciphertext is `nonce || sealed`, with a random 12-byte nonce, and the AAD names the row and the field it belongs to, for example `mcp_servers:<id>:header_value` or `mcp_server_oauth_tokens:<server_id>:access_token`. Copying a ciphertext into another row or column therefore fails to open instead of returning a usable secret.

The key comes from `TRELIS_SECRET_KEY`, standard base64 of exactly 32 bytes, read from the environment and never from the YAML file. It is never logged, and a malformed value fails startup with an error that names the variable and not the value.

## Without the key, secret-needing features fail closed

An unset `TRELIS_SECRET_KEY` is not a startup failure: a deployment that uses neither a static header nor OAuth needs no key. Instead, creating or updating a `header` or `oauth` server answers 409 with a fixed message, and at startup or on apply a stored server that needs a secret is not dialled at all. Its list item is `failed` with `last_error.cause` `secret_key_missing`; a ciphertext that a different key cannot open is `secret_unreadable`. A save and a test connection can never run without the authentication they describe.

There is no key rotation yet. Rotating the key means the old ciphertexts can no longer be opened, so every stored header value and client secret must be entered again and every OAuth server reconnected. That is a consequence accepted for this ticket; a key identifier per row and an old-key fallback would be the next step if rotation is needed.

## Secrets are write-only in the API, and an omitted one is kept

A list, create or update body for a server renders `auth`: the kind, the header name, whether a header value is stored, the pre-registered client id, whether a client secret is stored and whether an OAuth token row exists. A secret value is never returned, not even masked, so a stolen read cannot exfiltrate one. An update that omits `header_value` or `client_secret` keeps the stored value only while the URL and kind (and, for the client secret, the client id) stay the same, so a timeout or tool-list edit does not force the operator to retype a secret. A **URL change requires the secrets again**: a header server must resend `header_value` and a pre-registered OAuth client must resend `client_secret` when one was stored, or the update is a 400. The old host's secret must never be sent to a new one. Changing the URL, the kind or the client id drops the token row; leaving `header` drops the header value and leaving a client drops its secret.

The same `auth` object on the test-connection route may name `none` or one static header, because testing a header is useful before saving. OAuth is not offered there: its only completion is the browser consent, which is the Connect action.

## OAuth uses the SDK handler, with discovery, DCR and PKCE

`mcpclient.NewOAuthHandler` builds the go-sdk's `auth.AuthorizationCodeHandler` and the transport's `OAuthHandler` field uses it, so the SDK owns Protected Resource Metadata discovery (RFC 9728), Authorization Server Metadata discovery (RFC 8414), Dynamic Client Registration (RFC 7591) or a pre-registered client, PKCE (`S256`), the `resource` indicator (RFC 8707) and the authorization exchange. `RequestRefreshToken` is on, and a Dynamic Client Registration asks for the `authorization_code` and `refresh_token` grants, the callback redirect URI and the client name `Trelis`.

The redirect URI is `server.public_url` plus `/oauth/mcp/callback`. `server.public_url` is a config key (absolute http(s), no query or fragment); when it is empty the Connect action answers 409, because an authorization server would have nowhere to send the browser.

Each stored row carries an `auth_generation`, advanced in the same `UPDATE` whenever the URL, auth kind, client id or a secret changes. The generation is captured by the handler and the pending flow, and the token upsert writes only while the row still has it, so an authorization exchange that started before an edit cannot restore a token for the old URL or client. `CompleteMCPOAuth` refuses a flow whose generation no longer matches, and `finishConnect` re-applies the row when the definition changed while the browser was away.

## The callback is public, and the state is the capability

The browser is redirected by an external authorization server, so it carries no Trelis API key. Making the callback require one would make OAuth impossible; routing it through the web app would make the web app an OAuth client, duplicate the API key into the browser and lengthen the path for no security gain. Instead `GET /oauth/mcp/callback` is registered outside the authenticated group, and the `state` the SDK generated is the only capability it accepts:

- The state is looked up by its SHA-256 in an in-process map, so the raw value is not a map key and is never compared byte by byte in a loop.
- It is single-use: the first lookup deletes it, valid or not, so a replayed redirect cannot complete a second exchange.
- It expires 10 minutes after registration and is bound to one operator's Principal ID and one server name.
- The callback delivers the code and then waits for the flow's final outcome, bounded by the server's timeout, so the page reports success only when the server has really connected; a failed exchange, a failed tool listing or a changed definition gets the failure page. A failed outcome is logged as `mcpclient.Classify`'s fixed cause, never as the SDK error, because a token endpoint's error text carries the vendor's response body.
- Every failure the callback itself can see — unknown, expired, used, a refused consent, a deleted or changed server — answers the same small `text/html` page with `Cache-Control: no-store` and `Referrer-Policy: no-referrer`, and no server, operator or query value is echoed. The success page is equally fixed. Logs carry only the server name and the operator's Principal ID, never the code, state, tokens or URL query.

The pending map lives in the process, like every other wait (ADR-0010). A restart during a consent loses the flow; the operator starts Connect again.

## A token is persisted with its client, and a refused token leaves the tool set

One `mcp_server_oauth_tokens` row per server holds the encrypted access and refresh tokens, the token endpoint and auth style, the resolved client (its id and any secret, including a DCR-issued one), the scopes and a `needs_reconnect` flag. That is everything a restart needs to rebuild an `oauth2.Config` and refresh without the browser. The token source the SDK uses is wrapped so every new or refreshed token is sealed and saved, and the first token is saved only when the exchange succeeded.

The SDK treats an `invalid_grant` refresh as "no usable token" and retries the request unauthenticated, which meets a 401 and asks its handler to authorize. Only a token endpoint's own error response (an `*oauth2.RetrieveError`, `invalid_grant` above all) marks the row and the manager entry `needs_reconnect`; a network failure, a timeout or a cancelled context leaves the server as it is and simply fails that call. The mark runs in its own goroutine, because the SDK calls the token source while holding the session's lock and closing the session synchronously would deadlock; the manager first drops the tools and only then writes the row flag, so a failed write still fails closed.

Each handler carries an owner that identifies its dial, and the manager ignores a failure reported by a session a later apply has already replaced. The list reports `needs_reconnect` (a token existed and was refused) or `not_connected` (an OAuth server that has never consented); only the Connect action clears it. An answer already running keeps the session its snapshot took, as with any re-apply, and its calls fail as tool errors.

## Considered Options

- **Run the callback through the web app with the API key.** Rejected: the browser would have to hold an operator key, the web app would need to proxy the authorization exchange, and the state would still be the thing that identifies the flow — so the extra hop adds exposure without removing the public endpoint.
- **Store tokens and client secrets unencrypted.** Rejected: a database dump, a backup, or a read-only SQL injection would hand over bearer tokens and client secrets, which is exactly the material the parent issue asks to protect.
- **A KMS or an external secret manager.** Rejected for now: it adds an external dependency and a per-call latency to every MCP request, and a single deployment key in an environment variable covers the current threat model. The `secrets.Box` interface is the seam a KMS-backed implementation would fill later.
- **Mark a refused server failed, not needs_reconnect.** Rejected: "failed" says the endpoint could not be reached; a refused token is a state only an operator's browser consent can leave, and the status should say so.
- **Reuse the API key as the OAuth client secret or inject it into the browser.** Rejected: the API key is Trelis's own credential, not the MCP server's, and putting it in a browser would widen its exposure far beyond the operator API.

## Consequences

- A stored server with a static header or OAuth depends on the key that sealed it. Losing the key means re-entering the header and client secret and reconnecting; rotating it has no transparent path yet.
- A URL edit while a consent is pending invalidates that flow: the callback refuses it and the operator starts Connect again.
- The OAuth consent map is in process and bounded to 10 minutes, so a load-balanced deployment with more than one Trelis process would need the flow pinned to the process that started it (or moved to shared storage) before it could use this flow.
- The callback is public by design; its safety rests on the state's entropy, single use, expiry and the fixed pages, not on an API key.
- A refresh failure is visible only after a request tries to use the token; there is no background refresh scheduler.
- A DCR client is not stored on the server row until a consent completes, so a first failed consent registers again next time.