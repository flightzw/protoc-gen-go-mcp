package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"

	annotationsv1 "github.com/flightzw/protoc-gen-go-mcp/annotations/v1"
	mcpruntime "github.com/flightzw/protoc-gen-go-mcp/runtime"
)

type testCtxKey string

func newTestTool(name string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		InputSchema: json.RawMessage(`{"properties":{"name":{"type":"string"}},"type":"object"}`),
	}
}

func TestServerOptionPrecedenceAndBackwardCompat(t *testing.T) {
	var trace []string
	containerMW := func(next mcpruntime.Handler) mcpruntime.Handler {
		return func(ctx context.Context, req any) (any, error) {
			trace = append(trace, "container:before")
			res, err := next(ctx, req)
			trace = append(trace, "container:after")
			return res, err
		}
	}
	callMW := func(next mcpruntime.Handler) mcpruntime.Handler {
		return func(ctx context.Context, req any) (any, error) {
			trace = append(trace, "call:before")
			res, err := next(ctx, req)
			trace = append(trace, "call:after")
			return res, err
		}
	}

	srv := mcpruntime.NewServer(
		mcpruntime.WithName("test-srv"),
		mcpruntime.WithVersion("v0.3.0"),
		mcpruntime.WithMiddleware(containerMW),
		mcpruntime.WithErrorHandler(func(_ context.Context, _ error) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "container-err"}},
			}, nil
		}),
	)

	meta := mcpruntime.ToolMeta{
		Name:      "echo",
		Operation: "/demo.v1.DemoService/Echo",
		ReadOnly:  true,
	}

	// Explicit call-level ErrorHandler should override container-level;
	// call-level middleware should execute inside container-level middleware.
	cfg := mcpruntime.ApplyRegisterOptionsFor(
		srv,
		mcpruntime.RegisterOptions{
			UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true},
		},
		mcpruntime.WithMiddleware(callMW),
		mcpruntime.WithErrorHandler(func(_ context.Context, _ error) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "call-err"}},
			}, nil
		}),
	)

	mcpruntime.RegisterTool(
		srv,
		newTestTool("echo"),
		meta,
		func(_ context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
			trace = append(trace, "handler")
			if in.GetName() == "fail" {
				return nil, errors.New("boom")
			}
			return &annotationsv1.ToolOptions{Name: in.GetName()}, nil
		},
		cfg,
	)

	sess, err := srv.OpenInMemorySession(context.Background())
	if err != nil {
		t.Fatalf("OpenInMemorySession: %v", err)
	}
	defer func() {
		if err := sess.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	res, err := sess.CallTool(context.Background(), "echo", map[string]any{"name": "ok"})
	if err != nil {
		t.Fatalf("CallTool ok: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %+v", res)
	}
	wantTrace := "container:before,call:before,handler,call:after,container:after"
	if got := strings.Join(trace, ","); got != wantTrace {
		t.Fatalf("middleware order = %q, want %q", got, wantTrace)
	}

	errRes, err := sess.CallTool(context.Background(), "echo", map[string]any{"name": "fail"})
	if err != nil {
		t.Fatalf("CallTool fail: %v", err)
	}
	if !errRes.IsError || errRes.Content[0].(*mcp.TextContent).Text != "call-err" {
		t.Fatalf("expected call-level ErrorHandler override, got %+v", errRes)
	}

	// Backward compatibility: raw *mcp.Server still implements ToolRegistrar.
	rawSrv := mcp.NewServer(&mcp.Implementation{Name: "raw", Version: "v1"}, nil)
	rawCfg := mcpruntime.ApplyRegisterOptionsFor(rawSrv, mcpruntime.RegisterOptions{})
	mcpruntime.RegisterTool(
		rawSrv,
		newTestTool("raw_echo"),
		meta,
		func(_ context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
			return in, nil
		},
		rawCfg,
	)
}

func TestServerFilterAndRecorderConsistency(t *testing.T) {
	srv := mcpruntime.NewServer(
		mcpruntime.WithToolFilter(mcpruntime.ReadOnlyToolFilter("/demo.v1.Svc/SecretRead")),
	)

	metas := []mcpruntime.ToolMeta{
		{Name: "get_public", Operation: "/demo.v1.Svc/GetPublic", ReadOnly: true},
		{Name: "secret_read", Operation: "/demo.v1.Svc/SecretRead", ReadOnly: true},
		{Name: "delete_item", Operation: "/demo.v1.Svc/DeleteItem", ReadOnly: false},
	}

	cfg := mcpruntime.ApplyRegisterOptionsFor(srv, mcpruntime.RegisterOptions{})
	for _, meta := range metas {
		mcpruntime.RegisterTool(
			srv,
			newTestTool(meta.Name),
			meta,
			func(_ context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
				return in, nil
			},
			cfg,
		)
	}

	registered := srv.RegisteredTools()
	if len(registered) != 1 || registered[0].Meta.Name != "get_public" {
		t.Fatalf("unexpected RegisteredTools: %+v", registered)
	}

	// Mutating returned slice must not affect server state.
	registered[0].Meta.Name = "mutated"
	if srv.RegisteredTools()[0].Meta.Name != "get_public" {
		t.Fatal("RegisteredTools did not return a defensive copy")
	}

	// Verify underlying *mcp.Server only exposes get_public.
	sess, err := srv.OpenInMemorySession(context.Background())
	if err != nil {
		t.Fatalf("OpenInMemorySession: %v", err)
	}
	defer sess.Close()

	listRes, err := sess.ClientSession().ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(listRes.Tools) != 1 || listRes.Tools[0].Name != "get_public" {
		t.Fatalf("expected only get_public in ListTools, got %+v", listRes.Tools)
	}
}

func TestServerInMemorySessionContextPropagationAndCancel(t *testing.T) {
	srv := mcpruntime.NewServer(mcpruntime.WithName("ctx-test"))
	cfg := mcpruntime.ApplyRegisterOptionsFor(srv, mcpruntime.RegisterOptions{})

	var gotUser string
	started := make(chan struct{})
	canceled := make(chan struct{})

	mcpruntime.RegisterTool(
		srv,
		newTestTool("check_ctx"),
		mcpruntime.ToolMeta{Name: "check_ctx", Operation: "/demo.v1.Svc/CheckCtx", ReadOnly: true},
		func(ctx context.Context, _ *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
			gotUser, _ = ctx.Value(testCtxKey("user")).(string)
			return &annotationsv1.ToolOptions{Name: gotUser}, nil
		},
		cfg,
	)

	mcpruntime.RegisterTool(
		srv,
		newTestTool("wait_cancel"),
		mcpruntime.ToolMeta{Name: "wait_cancel", Operation: "/demo.v1.Svc/WaitCancel", ReadOnly: true},
		func(ctx context.Context, _ *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return nil, ctx.Err()
		},
		cfg,
	)

	reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), testCtxKey("user"), "alice"))
	defer cancel()

	sess, err := srv.OpenInMemorySession(reqCtx)
	if err != nil {
		t.Fatalf("OpenInMemorySession: %v", err)
	}
	defer func() {
		if err := sess.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	res, err := sess.CallTool(reqCtx, "check_ctx", nil)
	if err != nil {
		t.Fatalf("CallTool check_ctx: %v", err)
	}
	if gotUser != "alice" || res.IsError {
		t.Fatalf("expected user=alice, got %q (res=%+v)", gotUser, res)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = sess.CallTool(reqCtx, "wait_cancel", nil)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for wait_cancel handler to start")
	}

	cancel()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for handler ctx cancellation")
	}
	<-done
}

func TestServerSelectToolsChainAndShortCircuit(t *testing.T) {
	secondCalled := false
	sentinelErr := errors.New("authz unavailable")

	srv := mcpruntime.NewServer(
		mcpruntime.WithToolSelector(
			func(ctx context.Context, tools []mcpruntime.RegisteredTool) ([]mcpruntime.RegisteredTool, error) {
				if ctx.Value(testCtxKey("fail")) == true {
					return nil, sentinelErr
				}
				var out []mcpruntime.RegisteredTool
				for _, rt := range tools {
					if rt.Meta.ReadOnly {
						out = append(out, rt)
					}
				}
				return out, nil
			},
			func(_ context.Context, tools []mcpruntime.RegisteredTool) ([]mcpruntime.RegisteredTool, error) {
				secondCalled = true
				var out []mcpruntime.RegisteredTool
				for _, rt := range tools {
					if strings.HasPrefix(rt.Meta.Name, "allow_") {
						out = append(out, rt)
					}
				}
				return out, nil
			},
		),
	)

	cfg := mcpruntime.ApplyRegisterOptionsFor(srv, mcpruntime.RegisterOptions{})
	for _, meta := range []mcpruntime.ToolMeta{
		{Name: "allow_get", Operation: "/demo/AllowGet", ReadOnly: true},
		{Name: "deny_get", Operation: "/demo/DenyGet", ReadOnly: true},
		{Name: "allow_write", Operation: "/demo/AllowWrite", ReadOnly: false},
	} {
		mcpruntime.RegisterTool(
			srv,
			newTestTool(meta.Name),
			meta,
			func(_ context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
				return in, nil
			},
			cfg,
		)
	}

	// Error short-circuit: second selector must not run.
	_, err := srv.SelectTools(context.WithValue(context.Background(), testCtxKey("fail"), true))
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}
	if secondCalled {
		t.Fatal("expected second selector not to be called after first returned error")
	}

	selected, err := srv.SelectTools(context.Background())
	if err != nil {
		t.Fatalf("SelectTools: %v", err)
	}
	if !secondCalled || len(selected) != 1 || selected[0].Meta.Name != "allow_get" {
		t.Fatalf("unexpected selected tools: %+v", selected)
	}
}

func TestServerStreamableHTTPSelectorsAndMiddleware(t *testing.T) {
	srv := mcpruntime.NewServer(
		mcpruntime.WithName("http-mcp"),
		mcpruntime.WithMiddleware(func(next mcpruntime.Handler) mcpruntime.Handler {
			return func(ctx context.Context, req any) (any, error) {
				role, _ := ctx.Value(testCtxKey("role")).(string)
				meta, _ := mcpruntime.ToolMetaFromContext(ctx)
				if role != "admin" && !meta.ReadOnly {
					return nil, errors.New("forbidden")
				}
				return next(ctx, req)
			}
		}),
		mcpruntime.WithErrorHandler(func(_ context.Context, err error) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "safe:" + err.Error()}},
			}, nil
		}),
		mcpruntime.WithToolSelector(func(ctx context.Context, tools []mcpruntime.RegisteredTool) ([]mcpruntime.RegisteredTool, error) {
			role, _ := ctx.Value(testCtxKey("role")).(string)
			if role == "" {
				return nil, errors.New("unauthenticated")
			}
			if role == "admin" {
				return tools, nil
			}
			var out []mcpruntime.RegisteredTool
			for _, rt := range tools {
				if rt.Meta.ReadOnly {
					out = append(out, rt)
				}
			}
			return out, nil
		}),
	)

	cfg := mcpruntime.ApplyRegisterOptionsFor(srv, mcpruntime.RegisterOptions{})
	for _, meta := range []mcpruntime.ToolMeta{
		{Name: "read_tool", Operation: "/demo/Read", ReadOnly: true},
		{Name: "write_tool", Operation: "/demo/Write", ReadOnly: false},
	} {
		mcpruntime.RegisterTool(
			srv,
			newTestTool(meta.Name),
			meta,
			func(ctx context.Context, in *annotationsv1.ToolOptions) (*annotationsv1.ToolOptions, error) {
				role, _ := ctx.Value(testCtxKey("role")).(string)
				return &annotationsv1.ToolOptions{Name: role + ":" + in.GetName()}, nil
			},
			cfg,
		)
	}

	httpHandler := srv.StreamableHTTPHandler(&mcp.StreamableHTTPOptions{Stateless: true})
	authWrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if role := r.Header.Get("X-Test-Role"); role != "" {
			r = r.WithContext(context.WithValue(r.Context(), testCtxKey("role"), role))
		}
		httpHandler.ServeHTTP(w, r)
	})

	ts := httptest.NewServer(authWrapped)
	defer ts.Close()

	connectWithRole := func(t *testing.T, role string) *mcp.ClientSession {
		t.Helper()
		httpClient := ts.Client()
		httpClient.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			if role != "" {
				cloned.Header.Set("X-Test-Role", role)
			}
			return http.DefaultTransport.RoundTrip(cloned)
		})
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1"}, nil)
		cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   ts.URL,
			HTTPClient: httpClient,
		}, nil)
		if err != nil {
			t.Fatalf("client.Connect(role=%q): %v", role, err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}

	// Viewer sees only read_tool in tools/list, and write_tool call is blocked by middleware + ErrorHandler.
	viewer := connectWithRole(t, "viewer")
	listRes, err := viewer.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("viewer ListTools: %v", err)
	}
	if len(listRes.Tools) != 1 || listRes.Tools[0].Name != "read_tool" {
		t.Fatalf("viewer expected only read_tool, got %+v", listRes.Tools)
	}

	callRead, err := viewer.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "read_tool",
		Arguments: map[string]any{"name": "item"},
	})
	if err != nil || callRead.IsError {
		t.Fatalf("viewer read_tool failed: res=%+v err=%v", callRead, err)
	}
	if !strings.Contains(callRead.Content[0].(*mcp.TextContent).Text, "viewer:item") {
		t.Fatalf("expected r.Context() role propagation, got %s", callRead.Content[0].(*mcp.TextContent).Text)
	}

	callWrite, err := viewer.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "write_tool",
		Arguments: map[string]any{"name": "item"},
	})
	if err != nil {
		t.Fatalf("viewer write_tool protocol error: %v", err)
	}
	if !callWrite.IsError || callWrite.Content[0].(*mcp.TextContent).Text != "safe:forbidden" {
		t.Fatalf("expected ErrorHandler formatted forbidden error, got %+v", callWrite)
	}

	// Admin sees both tools in tools/list.
	admin := connectWithRole(t, "admin")
	adminList, err := admin.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("admin ListTools: %v", err)
	}
	if len(adminList.Tools) != 2 {
		t.Fatalf("admin expected 2 tools, got %d", len(adminList.Tools))
	}

	// Unauthenticated request fails closed on tools/list.
	anon := connectWithRole(t, "")
	if _, err := anon.ListTools(context.Background(), nil); err == nil {
		t.Fatal("expected unauthenticated ListTools to fail closed")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
