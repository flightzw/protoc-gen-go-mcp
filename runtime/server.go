package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultServerName    = "mcp-server"
	defaultServerVersion = "v1"
)

// RegisteredTool pairs a registered *mcp.Tool definition with its compile-time ToolMeta.
type RegisteredTool struct {
	Tool *mcp.Tool
	Meta ToolMeta
}

// ToolSelector filters or narrows the registered tools for a specific request context.
type ToolSelector func(ctx context.Context, tools []RegisteredTool) ([]RegisteredTool, error)

// ServerOption configures a Server.
// Any RegisterOption also implements ServerOption, allowing WithMiddleware, WithToolFilter,
// WithErrorHandler, WithMarshalOptions, and WithUnmarshalOptions to be passed directly
// to both NewServer and Register<Service>MCPServer.
type ServerOption interface {
	applyServer(*Server)
}

type serverOptionFunc func(*Server)

func (f serverOptionFunc) applyServer(s *Server) {
	f(s)
}

// WithName sets the MCP Implementation.Name reported by the server.
func WithName(name string) ServerOption {
	return serverOptionFunc(func(s *Server) {
		if name != "" {
			s.name = name
		}
	})
}

// WithVersion sets the MCP Implementation.Version reported by the server.
func WithVersion(version string) ServerOption {
	return serverOptionFunc(func(s *Server) {
		if version != "" {
			s.version = version
		}
	})
}

// WithMCPServerOptions passes underlying *mcp.ServerOptions to mcp.NewServer.
func WithMCPServerOptions(opts *mcp.ServerOptions) ServerOption {
	return serverOptionFunc(func(s *Server) {
		s.mcpOpts = opts
	})
}

// WithLogger sets the *slog.Logger used by the server container.
func WithLogger(log *slog.Logger) ServerOption {
	return serverOptionFunc(func(s *Server) {
		if log != nil {
			s.logger = log
		}
	})
}

// WithToolSelector appends request-time ToolSelectors executed sequentially by SelectTools
// and automatically enforced on incoming MCP tools/list requests.
func WithToolSelector(selectors ...ToolSelector) ServerOption {
	return serverOptionFunc(func(s *Server) {
		for _, sel := range selectors {
			if sel != nil {
				s.selectors = append(s.selectors, sel)
			}
		}
	})
}

// ReadOnlyToolFilter allows only tools with meta.ReadOnly == true whose Operation
// is not listed in excludedOps.
func ReadOnlyToolFilter(excludedOps ...string) ToolFilter {
	var excluded map[string]struct{}
	if len(excludedOps) > 0 {
		excluded = make(map[string]struct{}, len(excludedOps))
		for _, op := range excludedOps {
			excluded[op] = struct{}{}
		}
	}
	return func(meta ToolMeta) bool {
		if !meta.ReadOnly {
			return false
		}
		if _, skip := excluded[meta.Operation]; skip {
			return false
		}
		return true
	}
}

// Server is a declarative MCP server container that holds container-level registration defaults,
// records registered tools, supports request-time ToolSelector chains, and bridges both
// in-memory sessions and StreamableHTTP transport.
type Server struct {
	name      string
	version   string
	mcpServer *mcp.Server
	mcpOpts   *mcp.ServerOptions
	regOpts   []RegisterOption
	selectors []ToolSelector
	logger    *slog.Logger

	mu    sync.RWMutex
	tools []RegisteredTool
}

// NewServer creates a new Server configured with opts.
func NewServer(opts ...ServerOption) *Server {
	s := &Server{
		name:    defaultServerName,
		version: defaultServerVersion,
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt.applyServer(s)
		}
	}

	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    s.name,
		Version: s.version,
	}, s.mcpOpts)

	if len(s.selectors) > 0 {
		s.mcpServer.AddReceivingMiddleware(s.listToolsSelectorMiddleware())
	}

	return s
}

func (s *Server) listToolsSelectorMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err != nil || method != "tools/list" {
				return res, err
			}
			listRes, ok := res.(*mcp.ListToolsResult)
			if !ok || listRes == nil {
				return res, nil
			}
			allowed, err := s.SelectTools(ctx)
			if err != nil {
				return nil, err
			}
			allowedNames := make(map[string]struct{}, len(allowed))
			for _, rt := range allowed {
				name := rt.Meta.Name
				if rt.Tool != nil && rt.Tool.Name != "" {
					name = rt.Tool.Name
				}
				allowedNames[name] = struct{}{}
			}
			filtered := make([]*mcp.Tool, 0, len(listRes.Tools))
			for _, t := range listRes.Tools {
				if t == nil {
					continue
				}
				if _, ok := allowedNames[t.Name]; ok {
					filtered = append(filtered, t)
				}
			}
			listRes.Tools = filtered
			return listRes, nil
		}
	}
}

// AddTool registers a tool on the underlying *mcp.Server (implements ToolRegistrar).
func (s *Server) AddTool(t *mcp.Tool, h mcp.ToolHandler) {
	s.mcpServer.AddTool(t, h)
}

// RegisterOptions returns a copy of container-level default RegisterOptions (implements OptionProvider).
func (s *Server) RegisterOptions() []RegisterOption {
	return slices.Clone(s.regOpts)
}

// RecordTool records a registered tool definition and metadata (implements ToolRecorder).
func (s *Server) RecordTool(t *mcp.Tool, meta ToolMeta) {
	if t == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools = append(s.tools, RegisteredTool{
		Tool: t,
		Meta: meta,
	})
}

// MCPServer returns the underlying *mcp.Server for mounting any official MCP transport.
func (s *Server) MCPServer() *mcp.Server {
	return s.mcpServer
}

// RegisteredTools returns a shallow copy of all tools registered on the server.
func (s *Server) RegisteredTools() []RegisteredTool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.tools)
}

// SelectTools runs all configured ToolSelectors sequentially against RegisteredTools.
// If any selector returns an error, execution stops immediately and returns that error.
func (s *Server) SelectTools(ctx context.Context) ([]RegisteredTool, error) {
	current := s.RegisteredTools()
	for _, selector := range s.selectors {
		next, err := selector(ctx, current)
		if err != nil {
			return nil, err
		}
		current = next
	}
	return current, nil
}

// StreamableHTTPHandler returns an http.Handler backed by mcp.NewStreamableHTTPHandler.
// Callers can wrap it with authentication middleware that populates r.Context().
func (s *Server) StreamableHTTPHandler(opts *mcp.StreamableHTTPOptions) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.mcpServer
	}, opts)
}

// InMemorySession manages a paired in-memory MCP server/client session.
type InMemorySession struct {
	serverSession *mcp.ServerSession
	clientSession *mcp.ClientSession
}

// OpenInMemorySession creates an in-memory MCP session bound to ctx.
// Tool handlers executed on this session inherit ctx values and cancellation.
func (s *Server) OpenInMemorySession(ctx context.Context) (*InMemorySession, error) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	serverSession, err := s.mcpServer.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcp runtime: connect in-memory server: %w", err)
	}

	client := mcp.NewClient(&mcp.Implementation{
		Name:    s.name + "-client",
		Version: s.version,
	}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		if closeErr := serverSession.Close(); closeErr != nil {
			s.logger.WarnContext(ctx, "failed to close in-memory MCP server session after client connect error", "error", closeErr)
			err = errors.Join(err, closeErr)
		}
		return nil, fmt.Errorf("mcp runtime: connect in-memory client: %w", err)
	}

	return &InMemorySession{
		serverSession: serverSession,
		clientSession: clientSession,
	}, nil
}

// ClientSession returns the underlying *mcp.ClientSession.
func (s *InMemorySession) ClientSession() *mcp.ClientSession {
	if s == nil {
		return nil
	}
	return s.clientSession
}

// CallTool invokes a named MCP tool over the in-memory session.
func (s *InMemorySession) CallTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	if s == nil || s.clientSession == nil {
		return nil, errors.New("mcp runtime: in-memory session is closed or nil")
	}
	return s.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
}

// Close closes both client and server sessions, returning any errors joined together.
func (s *InMemorySession) Close() error {
	if s == nil {
		return nil
	}
	var clientErr, serverErr error
	if s.clientSession != nil {
		clientErr = s.clientSession.Close()
	}
	if s.serverSession != nil {
		serverErr = s.serverSession.Close()
	}
	return errors.Join(clientErr, serverErr)
}
