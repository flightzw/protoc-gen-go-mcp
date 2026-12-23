package runtime

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type (
	toolMetaKey        struct{}
	operationKey       struct{}
	toolNameKey        struct{}
	callToolRequestKey struct{}
)

// WithToolMeta attaches the compile-time ToolMeta to ctx.
func WithToolMeta(ctx context.Context, meta ToolMeta) context.Context {
	return context.WithValue(ctx, toolMetaKey{}, meta)
}

// ToolMetaFromContext retrieves the ToolMeta attached by WithToolMeta.
func ToolMetaFromContext(ctx context.Context) (ToolMeta, bool) {
	if ctx == nil {
		return ToolMeta{}, false
	}
	meta, ok := ctx.Value(toolMetaKey{}).(ToolMeta)
	return meta, ok
}

// WithOperation attaches the protobuf full operation name (e.g. "/pkg.Service/Method") to ctx.
func WithOperation(ctx context.Context, op string) context.Context {
	return context.WithValue(ctx, operationKey{}, op)
}

// OperationFromContext retrieves the protobuf operation name attached by WithOperation.
func OperationFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	op, ok := ctx.Value(operationKey{}).(string)
	return op, ok
}

// WithToolName attaches the MCP tool name to ctx.
func WithToolName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, toolNameKey{}, name)
}

// ToolNameFromContext retrieves the MCP tool name attached by WithToolName.
func ToolNameFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	name, ok := ctx.Value(toolNameKey{}).(string)
	return name, ok
}

// WithCallToolRequest attaches the raw *mcp.CallToolRequest to ctx so services or middlewares
// can inspect MCP _meta fields or send progress notifications without altering Unary signatures.
func WithCallToolRequest(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	return context.WithValue(ctx, callToolRequestKey{}, req)
}

// CallToolRequestFromContext retrieves the *mcp.CallToolRequest attached by WithCallToolRequest.
func CallToolRequestFromContext(ctx context.Context) (*mcp.CallToolRequest, bool) {
	if ctx == nil {
		return nil, false
	}
	req, ok := ctx.Value(callToolRequestKey{}).(*mcp.CallToolRequest)
	return req, ok && req != nil
}
