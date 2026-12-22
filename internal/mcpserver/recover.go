package mcpserver

import (
	"context"
	"log/slog"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// recoverPanics is the outermost receiving middleware: the SDK runs every request in a goroutine of its own without a
// recover, so a panic in a handler (a tool, a resource, the semantic code below them) would end the whole process,
// collector and API included. It logs the panic with its stack and answers the request with an internal error.
func recoverPanics(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
		defer func() {
			if v := recover(); v != nil {
				logPanic(ctx, method, v)
				res, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
			}
		}()
		return next(ctx, method, req)
	}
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
