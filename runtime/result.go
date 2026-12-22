package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var emptyJSONObject = []byte("{}")

// DefaultErrorHandler converts an error into an MCP CallToolResult with IsError=true
// so LLM clients can observe the failure message and self-correct.
func DefaultErrorHandler(_ context.Context, err error) (*mcp.CallToolResult, error) {
	if err == nil {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "{}"}},
		}, nil
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: err.Error()},
		},
	}, nil
}

// UnmarshalArguments decodes raw MCP JSON arguments into target using opts.
// Empty inputs and JSON null are normalized to an empty JSON object "{}".
func UnmarshalArguments(raw json.RawMessage, target proto.Message, opts protojson.UnmarshalOptions) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = emptyJSONObject
	}
	return opts.Unmarshal(trimmed, target)
}

// MarshalReply serializes a protobuf reply (or nil) to a JSON TextContent CallToolResult.
func MarshalReply(reply any, opts protojson.MarshalOptions) (*mcp.CallToolResult, error) {
	if reply == nil {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "{}"}},
		}, nil
	}
	msg, ok := reply.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("mcp runtime: reply type %T does not implement proto.Message", reply)
	}
	if !msg.ProtoReflect().IsValid() {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "{}"}},
		}, nil
	}
	data, err := opts.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("mcp runtime: marshal reply: %w", err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(data)},
		},
	}, nil
}

// ExecuteTool runs the standard generated MCP tool lifecycle:
// argument unmarshaling -> context enrichment -> middleware chain -> reply/error conversion.
func ExecuteTool[Req proto.Message, Reply proto.Message](
	ctx context.Context,
	callReq *mcp.CallToolRequest,
	operation string,
	toolName string,
	newReq func() Req,
	invoke func(context.Context, Req) (Reply, error),
	opts *RegisterOptions,
) (*mcp.CallToolResult, error) {
	if opts == nil {
		opts = ApplyRegisterOptions(RegisterOptions{
			UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true},
		})
	}
	errHandler := opts.ErrorHandler
	if errHandler == nil {
		errHandler = DefaultErrorHandler
	}

	ctx = WithOperation(ctx, operation)
	ctx = WithToolName(ctx, toolName)
	if callReq != nil {
		ctx = WithCallToolRequest(ctx, callReq)
	}

	req := newReq()
	var rawArgs json.RawMessage
	if callReq != nil && callReq.Params != nil {
		rawArgs = callReq.Params.Arguments
	}
	if err := UnmarshalArguments(rawArgs, req, opts.UnmarshalOptions); err != nil {
		return errHandler(ctx, fmt.Errorf("invalid arguments: %w", err))
	}

	endpoint := func(ctx context.Context, r any) (any, error) {
		typedReq, ok := r.(Req)
		if !ok {
			return nil, fmt.Errorf("mcp runtime: unexpected request type %T", r)
		}
		return invoke(ctx, typedReq)
	}
	if len(opts.Middlewares) > 0 {
		endpoint = Chain(opts.Middlewares...)(endpoint)
	}

	resp, err := endpoint(ctx, req)
	if err != nil {
		return errHandler(ctx, err)
	}
	result, err := MarshalReply(resp, opts.MarshalOptions)
	if err != nil {
		return errHandler(ctx, err)
	}
	return result, nil
}
