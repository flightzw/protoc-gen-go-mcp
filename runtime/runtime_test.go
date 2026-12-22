package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"

	annotationsv1 "github.com/flightzw/protoc-gen-go-mcp/annotations/v1"
	mcpruntime "github.com/flightzw/protoc-gen-go-mcp/runtime"
)

func TestContextHelpers(t *testing.T) {
	var nilCtx context.Context
	if _, ok := mcpruntime.OperationFromContext(nilCtx); ok {
		t.Fatal("expected false for nil context")
	}
	if _, ok := mcpruntime.ToolNameFromContext(nilCtx); ok {
		t.Fatal("expected false for nil context")
	}
	if _, ok := mcpruntime.CallToolRequestFromContext(nilCtx); ok {
		t.Fatal("expected false for nil context")
	}

	rawReq := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: "get_account"},
	}
	ctx := context.Background()
	ctx = mcpruntime.WithOperation(ctx, "/platform.v1.AccountService/GetAccount")
	ctx = mcpruntime.WithToolName(ctx, "get_account")
	ctx = mcpruntime.WithCallToolRequest(ctx, rawReq)

	op, ok := mcpruntime.OperationFromContext(ctx)
	if !ok || op != "/platform.v1.AccountService/GetAccount" {
		t.Fatalf("unexpected operation: %q, ok=%v", op, ok)
	}
	name, ok := mcpruntime.ToolNameFromContext(ctx)
	if !ok || name != "get_account" {
		t.Fatalf("unexpected tool name: %q, ok=%v", name, ok)
	}
	gotReq, ok := mcpruntime.CallToolRequestFromContext(ctx)
	if !ok || gotReq != rawReq {
		t.Fatalf("unexpected call tool request: %v, ok=%v", gotReq, ok)
	}
}

func TestUnmarshalArgumentsEmptyAndNull(t *testing.T) {
	opts := protojson.UnmarshalOptions{DiscardUnknown: true}
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "nil", raw: nil},
		{name: "empty", raw: json.RawMessage("")},
		{name: "whitespace", raw: json.RawMessage("   ")},
		{name: "null", raw: json.RawMessage("null")},
		{name: "unknown_field", raw: json.RawMessage(`{"unknownField": 123, "name": "ok"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := &annotationsv1.ToolOptions{}
			if err := mcpruntime.UnmarshalArguments(tc.raw, target, opts); err != nil {
				t.Fatalf("unexpected unmarshal error: %v", err)
			}
			if tc.name == "unknown_field" && target.GetName() != "ok" {
				t.Fatalf("expected name=ok, got %q", target.GetName())
			}
		})
	}
}

func TestExecuteToolLifecycleAndMiddlewareOrder(t *testing.T) {
	var trace []string
	mw1 := func(next mcpruntime.Handler) mcpruntime.Handler {
		return func(ctx context.Context, req any) (any, error) {
			trace = append(trace, "mw1:before")
			op, ok := mcpruntime.OperationFromContext(ctx)
			if !ok || op != "/demo.v1.DemoService/Echo" {
				t.Errorf("missing operation in middleware: %q", op)
			}
			toolName, ok := mcpruntime.ToolNameFromContext(ctx)
			if !ok || toolName != "echo" {
				t.Errorf("missing tool name in middleware: %q", toolName)
			}
			if _, ok := mcpruntime.CallToolRequestFromContext(ctx); !ok {
				t.Error("missing CallToolRequest in middleware")
			}
			resp, err := next(ctx, req)
			trace = append(trace, "mw1:after")
			return resp, err
		}
	}
	mw2 := func(next mcpruntime.Handler) mcpruntime.Handler {
		return func(ctx context.Context, req any) (any, error) {
			trace = append(trace, "mw2:before")
			resp, err := next(ctx, req)
			trace = append(trace, "mw2:after")
			return resp, err
		}
	}

	opts := mcpruntime.ApplyRegisterOptions(
		mcpruntime.RegisterOptions{
			MarshalOptions:   protojson.MarshalOptions{UseProtoNames: true},
			UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true},
		},
		mcpruntime.WithMiddleware(mw1, mw2),
	)

	callReq := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{
			Name:      "echo",
			Arguments: json.RawMessage(`{"name":"hello","readOnly":true}`),
		},
	}

	res, err := mcpruntime.ExecuteTool(
		context.Background(),
		callReq,
		"/demo.v1.DemoService/Echo",
		"echo",
		func() *annotationsv1.ToolOptions { return new(annotationsv1.ToolOptions) },
		func(_ context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
			trace = append(trace, "handler")
			return &annotationsv1.ToolOptions{
				Name:     in.GetName(),
				ReadOnly: in.GetReadOnly(),
			}, nil
		},
		opts,
	)
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success result, got error: %+v", res)
	}
	wantTrace := "mw1:before,mw2:before,handler,mw2:after,mw1:after"
	if got := strings.Join(trace, ","); got != wantTrace {
		t.Fatalf("middleware order = %q, want %q", got, wantTrace)
	}
	if len(res.Content) != 1 {
		t.Fatalf("expected 1 content item, got %d", len(res.Content))
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", res.Content[0])
	}
	// UseProtoNames=true should serialize read_only in snake_case.
	if !strings.Contains(tc.Text, `"read_only":true`) && !strings.Contains(tc.Text, `"read_only": true`) {
		t.Fatalf("expected snake_case read_only in response JSON, got %s", tc.Text)
	}
}

func TestExecuteToolErrorHandling(t *testing.T) {
	t.Run("default error handler returns IsError=true", func(t *testing.T) {
		res, err := mcpruntime.ExecuteTool(
			context.Background(),
			&mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{}`)}},
			"/demo.v1.DemoService/Fail",
			"fail",
			func() *annotationsv1.ToolOptions { return new(annotationsv1.ToolOptions) },
			func(context.Context, *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
				return nil, errors.New("permission denied")
			},
			nil,
		)
		if err != nil {
			t.Fatalf("expected nil protocol error, got %v", err)
		}
		if !res.IsError {
			t.Fatal("expected IsError=true")
		}
		tc := res.Content[0].(*mcp.TextContent)
		if tc.Text != "permission denied" {
			t.Fatalf("unexpected error text: %q", tc.Text)
		}
	})

	t.Run("custom error handler overrides formatting", func(t *testing.T) {
		opts := mcpruntime.ApplyRegisterOptions(
			mcpruntime.RegisterOptions{},
			mcpruntime.WithErrorHandler(func(_ context.Context, _ error) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: "sanitized"}},
				}, nil
			}),
		)
		res, err := mcpruntime.ExecuteTool(
			context.Background(),
			&mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{invalid`)}},
			"/demo.v1.DemoService/BadArgs",
			"bad_args",
			func() *annotationsv1.ToolOptions { return new(annotationsv1.ToolOptions) },
			func(context.Context, *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
				return &annotationsv1.ToolOptions{}, nil
			},
			opts,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsError || res.Content[0].(*mcp.TextContent).Text != "sanitized" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})
}

func TestAddToolAcceptsGeneratedSchemaShape(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "v1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "empty_tool",
		Description: "Empty input tool",
		InputSchema: json.RawMessage(`{"properties":{},"type":"object"}`),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Empty Tool",
			ReadOnlyHint:    true,
			DestructiveHint: mcpruntime.BoolPtr(false),
			OpenWorldHint:   mcpruntime.BoolPtr(false),
		},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcpruntime.MarshalReply(nil, protojson.MarshalOptions{})
	})
}
