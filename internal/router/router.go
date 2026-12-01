// Package router is Trelis's HTTP surface: the chi router and the server
// lifecycle around it.
package router

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	_ "github.com/phongnd2802/trelis/internal/apidocs"
	"github.com/phongnd2802/trelis/internal/handler"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// New returns the service's routes. GET /healthz is liveness and ignores
// dependencies; GET /readyz probes every dependency in ready. Both are open
// so orchestrators can probe them, as are /swagger/* (the UI and its spec)
// when swagger is true, and GET /oauth/mcp/callback, which the browser reaches
// from an MCP authorization server without an API key: its single-use state is
// the capability (ADR-0013). Everything else, unknown paths and methods
// included, needs an API key that authn accepts, so a caller without one
// cannot map the routes. principals serves /me and Group membership, version
// /version, docs /documents, retrieval /retrieve, answers /answer and
// /answers, conversations /conversations, chunks /chunks, toolApprovals
// /tool-approvals and mcpServers /mcp-servers; any may be nil only where its
// routes are never called.
//
//	@title						Trelis API
//	@version					0.1.0
//	@description				HTTP API for uploading, reading, searching and questioning Documents. Every route except the probes needs an API key.
//	@BasePath					/
//
//	@securityDefinitions.apikey	bearerAuth
//	@in							header
//	@name						Authorization
//	@description				Paste "Bearer <key>", with a key from `trelis admin key create <principal>` (`go run ./cmd/server admin key create <principal>` in dev).
func New(ready Readiness, authn interfaces.AuthService,
	principals *handler.PrincipalHandler, version *handler.VersionHandler,
	docs *handler.DocumentHandler,
	retrieval *handler.RetrievalHandler, answers *handler.AnswerHandler,
	conversations *handler.ConversationHandler, chunks *handler.ChunkHandler,
	toolApprovals *handler.ToolApprovalHandler, mcpServers *handler.MCPServerHandler,
	swagger bool,
) http.Handler {
	r := chi.NewRouter()
	// First: every request is one server span, filtered to the routes that
	// say something about the service's work.
	r.Use(tracing.HTTPMiddleware)
	// Then: every response gets an ID and a log line, and a panic still
	// reaches the access log as a 500.
	r.Use(requestID)
	r.Use(accessLog)
	r.Use(recoverer)
	// Innermost: chi has matched the route by now, so the request span can be
	// named by the route pattern rather than the path a caller typed.
	r.Use(traceRoute)
	if swagger {
		r.Get("/swagger/*", httpSwagger.Handler(httpSwagger.PersistAuthorization(true)))
	}
	r.Get("/healthz", healthz)
	r.Get("/readyz", ready.handler)
	// The authorization server redirects the operator's browser here, which
	// carries no API key; the state the SDK generated is the capability and is
	// checked by the service, one use and ten minutes.
	r.Get("/oauth/mcp/callback", mcpServers.OAuthCallback)

	authed := authenticate(authn)
	r.NotFound(authed(http.NotFoundHandler()).ServeHTTP)
	r.MethodNotAllowed(authed(http.HandlerFunc(methodNotAllowed)).ServeHTTP)

	r.Group(func(r chi.Router) {
		r.Use(authed)
		r.Get("/me", principals.Me)
		r.Get("/version", version.Version)
		r.Post("/documents", docs.CreateDocumentFromFile)
		r.Get("/documents", docs.ListDocuments)
		r.Get("/documents/{id}", docs.GetDocument)
		r.Get("/documents/{id}/events", docs.StreamIngestEvents)
		r.Delete("/documents/{id}", docs.DeleteDocument)
		r.Get("/documents/{id}/file", docs.DownloadDocumentFile)
		r.Put("/documents/{id}/file", docs.ReplaceDocumentFile)
		r.Get("/documents/{id}/markdown", docs.GetDocumentMarkdown)
		r.Get("/documents/{id}/layout", docs.GetDocumentLayout)
		r.Get("/documents/{id}/figures/{figure_id}", docs.GetDocumentFigure)
		r.Put("/documents/{id}/access_list", docs.ReplaceAccessList)
		r.Post("/groups/{name}/members", principals.AddGroupMember)
		r.Delete("/groups/{name}/members/{principal}", principals.RemoveGroupMember)
		r.Post("/retrieve", retrieval.Retrieve)
		r.Post("/answer", answers.Answer)
		r.Get("/answers/{answer_id}/events", answers.StreamAnswerEvents)
		r.Post("/conversations", conversations.CreateConversation)
		r.Get("/conversations/{id}", conversations.GetConversation)
		r.Get("/chunks/{id}", chunks.GetChunk)
		r.Get("/tool-approvals/{id}", toolApprovals.Get)
		r.Post("/tool-approvals/{id}", toolApprovals.Resolve)
	})

	// A non-operator must not learn that the MCP server routes exist, so the
	// group answers exactly what an unknown route does.
	r.Group(func(r chi.Router) {
		r.Use(authed)
		r.Use(operatorOnly)
		r.Get("/mcp-servers", mcpServers.List)
		r.Post("/mcp-servers", mcpServers.Create)
		r.Post("/mcp-servers/test", mcpServers.Test)
		r.Post("/mcp-servers/{name}/oauth/connect", mcpServers.Connect)
		r.Put("/mcp-servers/{name}", mcpServers.Update)
		r.Delete("/mcp-servers/{name}", mcpServers.Delete)
	})
	return r
}

// traceRoute names the request's span by the route chi matched. A deferred
// call runs after the handler, when the pattern is certainly populated, and
// still runs while a panic unwinds through it.
func traceRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { tracing.Route(r.Context(), r.Method, routePattern(r)) }()
		next.ServeHTTP(w, r)
	})
}

// operatorOnly hides a route from every caller but an operator: the answer is
// byte for byte the router's unknown-route 404, not the 403 the Group
// membership routes use. Authentication runs before it, so a missing key is
// still 401.
func operatorOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isOperator(r) {
			http.NotFoundHandler().ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// methodNotAllowed answers a known path with an unresolved method. Chi runs it
// before a group's middleware, so the MCP subtree is checked here as well: a
// non-operator's wrong method gets the unknown-route 404, not a 405 that would
// reveal the routes. An operator keeps the 405.
func methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	if isMCPPath(r.URL.Path) && !isOperator(r) {
		http.NotFoundHandler().ServeHTTP(w, r)
		return
	}
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// isOperator reports whether the authenticated caller carries the operator
// flag. Authentication has already run wherever this is called.
func isOperator(r *http.Request) bool {
	p, ok := types.PrincipalFromContext(r.Context())
	return ok && p.Operator
}

// isMCPPath reports whether path belongs to the operator-only MCP server
// subtree, including an unknown sub-path under it.
func isMCPPath(path string) bool {
	return path == "/mcp-servers" || strings.HasPrefix(path, "/mcp-servers/")
}

// HealthStatus is what GET /healthz answers with.
type HealthStatus struct {
	Status string `json:"status"`
}

// ErrorResponse is what the router answers an error with itself, as
// {"error": msg}: the auth middleware's 401, an unknown path's 404 and an
// unknown method's 405.
type ErrorResponse struct {
	Error string `json:"error"`
}

// healthz answers 200 for as long as the process is serving requests.
//
//	@Summary		Liveness probe
//	@Description	Answers 200 while the process is serving requests, whatever its dependencies are.
//	@Tags			system
//	@Produce		json
//	@Success		200	{object}	HealthStatus
//	@Router			/healthz [get]
func healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, HealthStatus{Status: "ok"})
}

// writeError answers with {"error": msg}.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
