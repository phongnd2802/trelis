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
)

// Failure is the log-safe classification of an MCP connect, call or close
// error.
type Failure struct {
	// Cause is one of CauseTimeout, CauseCanceled, CauseServerError or
	// CauseTransport.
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
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return Failure{Cause: CauseServerError, Code: rpcErr.Code}
	}
	return Failure{Cause: CauseTransport}
}
