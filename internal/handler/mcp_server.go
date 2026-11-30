package handler

import (
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// mcpOAuthSuccessPage is the one page the public OAuth callback answers a
// delivered consent with. It names nothing: no server, operator or query
// value.
const mcpOAuthSuccessPage = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Trelis</title></head>
<body><p>The MCP server is connected. You can close this window.</p></body>
</html>
`

// mcpOAuthFailurePage is the one page every failed callback answers, whether
// the state is unknown, expired or already used, the consent was refused or
// the server changed while the browser was away. It never carries a detail.
const mcpOAuthFailurePage = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Trelis</title></head>
<body><p>The connection could not be completed. Return to Trelis and start Connect again.</p></body>
</html>
`

// MCPServerHandler manages the HTTP MCP servers whose External Tools an Agent
// Answer may call. Every route is operator-only; the router hides them from
// anyone else.
type MCPServerHandler struct {
	service interfaces.MCPServerService
}

// NewMCPServerHandler creates a new MCP server handler.
func NewMCPServerHandler(service interfaces.MCPServerService) *MCPServerHandler {
	return &MCPServerHandler{service: service}
}

// List answers GET /mcp-servers with every YAML server in config order, then
// every stored server by name. A YAML entry is source config and read-only; a
// stored one is source api. A stored server whose name a YAML entry also uses
// is listed as a conflict.
//
//	@Summary		List MCP servers
//	@Description	Returns every MCP server whose External Tools an Agent Answer may call: the YAML entries from mcp.servers first, in config order, then the stored ones by name. Each item carries its name, source (config or api), transport, url (http only), timeout as a Go duration string, allow-listed tools, offered_tools (every tool the server offers with its name and description, sorted by name, when connected; an empty list otherwise), connection status (connected, failed, conflict, needs_reconnect or not_connected), the allow-listed tools the server did not offer, the classified last connection error (null when it connected), and auth (kind none, header or oauth, header_name, header_value_set, client_id, client_secret_set and oauth_connected; a secret value is never returned, not even masked). A stored server whose name a YAML entry also uses is skipped and listed as a conflict. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	handler.DataResponse{data=[]types.MCPServer}
//	@Failure		401	{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404	{string}	string								"Not found; a non-operator gets the same answer as an unknown route"
//	@Failure		500	{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers [get]
func (h *MCPServerHandler) List(w http.ResponseWriter, r *http.Request) {
	servers, err := h.service.ListMCPServers(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, servers)
}

// Create answers POST /mcp-servers: one new HTTP MCP server, stored and
// applied without a restart. The body has no transport, command or args
// field, so a stdio server cannot be created through the API.
//
//	@Summary		Create an MCP server
//	@Description	Stores one HTTP MCP server and applies it to the next Agent Answer without a restart. name is the server name used in every External Tool name (<server>__<tool>); url is a streamable HTTP endpoint; tools is the allow-list of server-side tool names; timeout is an optional Go duration string such as "5s" (the 30s default when omitted). auth is optional: kind none (the default), header (header_name plus a write-only header_value sent on every request) or oauth (an optional pre-registered client_id and write-only client_secret; without a client_id the server registers itself on Connect). There is no transport, command or args field: every stored server is http, because a command typed into a web form would run on the Trelis host. A failed connection does not reject the save: the server is stored, returned with status failed and last_error, and retried on the next save or restart; an oauth server never connected is listed as not_connected. offered_tools lists every tool the save's connection offered, sorted by name, and is empty when it did not connect. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			request	body		types.MCPServerCreate	true	"The HTTP MCP server and its allow-list"
//	@Success		201		{object}	handler.DataResponse{data=types.MCPServer}
//	@Failure		400		{object}	handler.ErrorResponse	"A body that is not one JSON object, an unknown field (transport, command or args included), a missing or invalid name, url or tools, a timeout that is not a positive Go duration, or an auth field the kind does not allow"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"Not found; a non-operator gets the same answer as an unknown route"
//	@Failure		409		{object}	handler.ErrorResponse	"The name is already used by mcp.servers or another stored server, or a header or oauth server needs a secret while TRELIS_SECRET_KEY is unset"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers [post]
func (h *MCPServerHandler) Create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	req, appErr := decodeJSONRequest[types.MCPServerCreate](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	server, err := h.service.CreateMCPServer(r.Context(), *req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusCreated, server)
}

// Update answers PUT /mcp-servers/{name}: the endpoint, timeout and allow-list
// of one stored server, applied without a restart. The name cannot change.
//
//	@Summary		Update an MCP server
//	@Description	Replaces the endpoint, timeout, allow-list and authentication of one stored MCP server, then applies it to the next Agent Answer without a restart. The name comes from the path and cannot change. An omitted timeout resets it to the 30s default; an omitted auth keeps the stored kind and values, and an omitted header_value or client_secret keeps the stored secret, unless the url changes: a header value or a stored client secret must then be sent again (400), because the old host's secret must not go to a new one. Changing the url, auth kind or client_id drops the OAuth token that no longer applies, and a token exchange started before the change writes nothing; changing the kind away from header drops the header value. A failed connection does not reject the save: the server keeps the stored definition, returned with status failed and last_error, and is retried on the next save or restart. offered_tools lists every tool the save's connection offered, sorted by name, and is empty when it did not connect. A name defined in mcp.servers is read-only and answers 409; an unknown stored name answers 404. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			name	path		string					true	"MCP server name"
//	@Param			request	body		types.MCPServerUpdate	true	"The new endpoint, timeout and allow-list"
//	@Success		200		{object}	handler.DataResponse{data=types.MCPServer}
//	@Failure		400		{object}	handler.ErrorResponse	"A body that is not one JSON object, an unknown field (transport, command, args or name included), or an invalid url, tools or timeout"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"A non-operator gets the same answer as an unknown route (text/plain); an unknown stored name gets the handler's JSON error envelope (code 1003)"
//	@Failure		409		{object}	handler.ErrorResponse	"The name is defined in mcp.servers and cannot be changed through the API"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers/{name} [put]
func (h *MCPServerHandler) Update(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	req, appErr := decodeJSONRequest[types.MCPServerUpdate](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	server, err := h.service.UpdateMCPServer(r.Context(), chi.URLParam(r, "name"), *req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, server)
}

// Delete answers DELETE /mcp-servers/{name}: one stored server, removed and
// its session dropped without a restart. An answer in flight keeps the tools
// it started with.
//
//	@Summary		Delete an MCP server
//	@Description	Removes one stored MCP server and drops its session, so the next Agent Answer no longer offers its External Tools; an answer already running keeps the tools it started with. A name defined in mcp.servers is read-only and answers 409; an unknown stored name answers 404. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Produce		json
//	@Security		bearerAuth
//	@Param			name	path	string	true	"MCP server name"
//	@Success		204		"No Content"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"A non-operator gets the same answer as an unknown route (text/plain); an unknown stored name gets the handler's JSON error envelope (code 1003)"
//	@Failure		409		{object}	handler.ErrorResponse	"The name is defined in mcp.servers and no stored row exists to delete"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers/{name} [delete]
func (h *MCPServerHandler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.service.DeleteMCPServer(r.Context(), chi.URLParam(r, "name")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Test answers POST /mcp-servers/test: it dials one streamable HTTP endpoint,
// returns every tool the server offers and closes the session, storing
// nothing. It is how an operator picks the allow-list before saving.
//
//	@Summary		Test an MCP connection
//	@Description	Dials one streamable HTTP MCP endpoint, returns every tool the server offers (name and description) in name order, and closes the session without storing anything. It is how an operator picks the allow-list before saving. auth may select no authentication or one static header to try (header_name plus a write-only header_value); OAuth is not offered here because only the Connect action completes it. An unreachable server answers 502 with a fixed message naming the classified cause (timeout, canceled, unauthorized, transport, or server_error with its numeric code), never the server's own error text. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			request	body		types.MCPServerTestRequest	true	"The endpoint to dial and its optional timeout"
//	@Success		200		{object}	handler.DataResponse{data=types.MCPServerTestResult}
//	@Failure		400		{object}	handler.ErrorResponse	"A body that is not one JSON object, an unknown field, a missing or non-http(s) url, or a timeout that is not a positive Go duration"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"Not found; a non-operator gets the same answer as an unknown route"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		502		{object}	handler.ErrorResponse	"The endpoint could not be reached; the message names the classified cause only"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers/test [post]
func (h *MCPServerHandler) Test(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	req, appErr := decodeJSONRequest[types.MCPServerTestRequest](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	result, err := h.service.TestMCPServer(r.Context(), *req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, result)
}

// Connect answers POST /mcp-servers/{name}/oauth/connect: it starts the MCP
// Authorization flow of one stored OAuth server and returns the URL the
// operator must open, or connected when the stored token was accepted without
// asking. The consent itself happens in the browser and is delivered to
// GET /oauth/mcp/callback.
//
//	@Summary		Connect an OAuth MCP server
//	@Description	Starts the OAuth 2.1 Authorization Code flow of one stored MCP server and returns the authorization URL the operator must open in a browser, or {"status":"connected"} when the stored token was accepted without asking. Trelis discovers the server's Protected Resource Metadata and its Authorization Server Metadata, registers a client dynamically or uses the stored pre-registered client, and requests PKCE and refresh tokens. The browser consents on the authorization server, which redirects to GET /oauth/mcp/callback; the callback's state is single-use and expires after 10 minutes. A stored token that was refused or could not refresh is retried only through this action. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Produce		json
//	@Security		bearerAuth
//	@Param			name	path	string	true	"MCP server name"
//	@Success		200		{object}	handler.DataResponse{data=types.MCPServerConnectResult}
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"A non-operator gets the same answer as an unknown route (text/plain); an unknown stored name gets the handler's JSON error envelope (code 1003)"
//	@Failure		409		{object}	handler.ErrorResponse	"The server is defined in mcp.servers, does not use OAuth, TRELIS_SECRET_KEY is unset, server.public_url is unset, or its stored secret cannot be read"
//	@Failure		502		{object}	handler.ErrorResponse	"Discovery, registration or the authorization exchange failed; the message names the classified cause only"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/mcp-servers/{name}/oauth/connect [post]
func (h *MCPServerHandler) Connect(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.ConnectMCPServer(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, result)
}

// OAuthCallback answers GET /oauth/mcp/callback, the public redirect target of
// an MCP authorization server. The browser carries no API key, so the state
// the SDK put in the authorization URL is the capability. Every failure gets
// the same generic page, with no server, operator or error detail; no query
// value is echoed.
//
//	@Summary		Complete an MCP OAuth connection
//	@Description	The public redirect target of an MCP server's authorization server. It delivers the authorization code to the Connect flow waiting for it and waits for the server to connect before answering, so the page reports success only when the server really connected; the wait is bounded by the server's timeout. The state it carries is single-use, expires after 10 minutes and is bound in process to one operator, server and auth generation. It answers a fixed text/html page with Cache-Control: no-store and Referrer-Policy: no-referrer: success, or one generic failure page for an unknown, expired or already-used state, a refused consent, a changed server or any other failure. It echoes no query value and returns no server, operator or error detail.
//	@Tags			mcp
//	@Produce		html
//	@Param			code	query	string	false	"The authorization code the server issued"
//	@Param			state	query	string	false	"The single-use state Trelis generated for this flow"
//	@Param			iss		query	string	false	"The issuer identifier, when the server sends one"
//	@Param			error	query	string	false	"The authorization server's error, such as access_denied"
//	@Success		200		{string}	string	"The success page"
//	@Failure		400		{string}	string	"The one generic failure page"
//	@Router			/oauth/mcp/callback [get]
func (h *MCPServerHandler) OAuthCallback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	callback := types.MCPOAuthCallback{
		Code:  query.Get("code"),
		State: query.Get("state"),
		Iss:   query.Get("iss"),
		Error: query.Get("error"),
	}
	err := h.service.CompleteMCPOAuth(r.Context(), callback)

	status, page := http.StatusOK, mcpOAuthSuccessPage
	if err != nil {
		status, page = http.StatusBadRequest, mcpOAuthFailurePage
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, page)
}
