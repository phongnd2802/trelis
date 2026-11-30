package mcpclient

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/phongnd2802/trelis/internal/types"
)

// The fixed causes Classify reports. They are the only part of an MCP error a
// log record may carry.
const (
	// CauseTimeout is a connect, call or close that ran past its deadline.
	CauseTimeout = types.MCPFailureTimeout
	// CauseCanceled is a connect, call or close stopped by its context.
	CauseCanceled = types.MCPFailureCanceled
	// CauseServerError is a JSON-RPC error response from the server.
	CauseServerError = types.MCPFailureServerError
	// CauseTransport is any other transport or protocol failure.
	CauseTransport = types.MCPFailureTransport
	// CauseUnauthorized is a 401 or 403 from the server, without OAuth.
	CauseUnauthorized = types.MCPFailureUnauthorized
	// CauseNotConnected is an OAuth server with no token yet, which needs the
	// Connect action's browser consent.
	CauseNotConnected = types.MCPFailureNotConnected
	// CauseNeedsReconnect is an OAuth token the server refused or could not
	// refresh.
	CauseNeedsReconnect = types.MCPFailureNeedsReconnect
)

// ErrUnauthorized marks a 401 or 403 response from an MCP server that is not
// using OAuth.
var ErrUnauthorized = errors.New("the MCP server rejected the request")

// ErrNotConnected marks an OAuth server whose request needs consent the
// browser has not given yet.
var ErrNotConnected = errors.New("the MCP server has not been connected yet")

// ErrNeedsReconnect marks an OAuth server whose stored token was refused or
// whose refresh failed.
var ErrNeedsReconnect = errors.New("the MCP server needs to be connected again")

// Failure is the log-safe classification of an MCP connect, call or close
// error.
type Failure struct {
	// Cause is one of CauseTimeout, CauseCanceled, CauseServerError,
	// CauseTransport, CauseUnauthorized, CauseNotConnected or
	// CauseNeedsReconnect.
	Cause string
	// Code is the server's numeric JSON-RPC error code when Cause is
	// CauseServerError, and 0 otherwise.
	Code int64
}

// Classify returns how err failed without carrying the server's message, an
// HTTP response body or any other content into a log record.
func Classify(err error) Failure {
	if errors.Is(err, context.DeadlineExceeded) {
		return Failure{Cause: CauseTimeout}
	}
	if errors.Is(err, context.Canceled) {
		return Failure{Cause: CauseCanceled}
	}
	switch {
	case errors.Is(err, ErrNotConnected):
		return Failure{Cause: CauseNotConnected}
	case errors.Is(err, ErrNeedsReconnect):
		return Failure{Cause: CauseNeedsReconnect}
	case errors.Is(err, ErrUnauthorized):
		return Failure{Cause: CauseUnauthorized}
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return Failure{Cause: CauseServerError, Code: rpcErr.Code}
	}
	return Failure{Cause: CauseTransport}
}
