package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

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
//	@Description	Returns every MCP server whose External Tools an Agent Answer may call: the YAML entries from mcp.servers first, in config order, then the stored ones by name. Each item carries its name, source (config or api), transport, url (http only), timeout as a Go duration string, allow-listed tools, connection status (connected, failed or conflict), the allow-listed tools the server did not offer, and the classified last connection error (null when it connected). A stored server whose name a YAML entry also uses is skipped and listed as a conflict. Only an operator may call it; any other caller gets the same 404 as an unknown route.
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
//	@Description	Stores one HTTP MCP server and applies it to the next Agent Answer without a restart. name is the server name used in every External Tool name (<server>__<tool>); url is a streamable HTTP endpoint; tools is the allow-list of server-side tool names; timeout is an optional Go duration string such as "5s" (the 30s default when omitted). There is no transport, command or args field: every stored server is http, because a command typed into a web form would run on the Trelis host. A failed connection does not reject the save: the server is stored, returned with status failed and last_error, and retried on the next save or restart. Only an operator may call it; any other caller gets the same 404 as an unknown route.
//	@Tags			mcp
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			request	body		types.MCPServerCreate	true	"The HTTP MCP server and its allow-list"
//	@Success		201		{object}	handler.DataResponse{data=types.MCPServer}
//	@Failure		400		{object}	handler.ErrorResponse	"A body that is not one JSON object, an unknown field (transport, command or args included), a missing or invalid name, url or tools, or a timeout that is not a positive Go duration"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{string}	string								"Not found; a non-operator gets the same answer as an unknown route"
//	@Failure		409		{object}	handler.ErrorResponse	"The name is already used by mcp.servers or another stored server"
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
//	@Description	Replaces the endpoint, timeout and allow-list of one stored MCP server, then applies it to the next Agent Answer without a restart. The name comes from the path and cannot change. An omitted timeout resets it to the 30s default. A failed connection does not reject the save: the server keeps the stored definition, returned with status failed and last_error, and is retried on the next save or restart. A name defined in mcp.servers is read-only and answers 409; an unknown stored name answers 404. Only an operator may call it; any other caller gets the same 404 as an unknown route.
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
//	@Description	Dials one streamable HTTP MCP endpoint, returns every tool the server offers (name and description) in name order, and closes the session without storing anything. It is how an operator picks the allow-list before saving. An unreachable server answers 502 with a fixed message naming the classified cause (timeout, canceled, transport, or server_error with its numeric code), never the server's own error text. Only an operator may call it; any other caller gets the same 404 as an unknown route.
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
