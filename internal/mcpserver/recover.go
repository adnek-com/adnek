package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
)

// errUnauthenticated refuses a request without a principal (no bearer token reached the handler).
var errUnauthenticated = errors.New("unauthenticated")

// rpcGuard is the outermost receiving middleware of every server (stdio's authentication wraps it).
//
// The SDK runs every request in a goroutine of its own without a recover, so a panic in a handler (a tool, a
// resource, the semantic code below them) would end the whole process, collector and API included: rpcGuard logs it
// with its stack and answers the request with an internal error.
//
// A plain Go error from a method other than a tool call (a resources/read refusal, the resources/subscribe refusal)
// would go out as JSON-RPC code 0: rpcGuard gives it a code (rpcError). Tool errors are tool results, untouched.
func rpcGuard(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
		defer func() {
			if v := recover(); v != nil {
				logPanic(ctx, method, v)
				res, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
			}
		}()
		res, err = next(ctx, method, req)
		return res, rpcError(err)
	}
}

// rpcError gives err a JSON-RPC code: errors that already carry one keep it; a refused credential is an invalid
// request (-32600); a denial or an invalid query names something the caller may not or cannot read, invalid params
// (-32602); anything else is an internal error (-32603). The message stays.
func rpcError(err error) error {
	var w *jsonrpc.Error
	var d deniedError
	switch {
	case err == nil || errors.As(err, &w):
		return err
	case errors.Is(err, errUnauthenticated), errors.Is(err, ErrStdioToken), errors.Is(err, ErrAgentUnsupervised), errors.Is(err, errMCPOff):
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: err.Error()}
	case errors.As(err, &d), errors.Is(err, semantic.ErrInvalidQuery):
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
}

// recovered, deferred at the top of a goroutine the MCP server starts itself (export jobs, each, subscription
// streams), logs a panic instead of ending the process.
func recovered(ctx context.Context, what string) {
	if v := recover(); v != nil {
		logPanic(ctx, what, v)
	}
}

func logPanic(ctx context.Context, what string, v any) {
	slog.ErrorContext(ctx, "mcp: panic", "in", what, "panic", v, "stack", string(debug.Stack()))
}
