package runtime

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
)

// Handler defines the request invocation signature executed by the middleware chain.
// It is isomorphic to Kratos middleware.Handler for thin adapter compatibility.
type Handler func(ctx context.Context, req any) (any, error)

// Middleware wraps a Handler to inject cross-cutting behavior such as recovery, logging,
// validation, or authorization.
type Middleware func(Handler) Handler

// ErrorHandler converts a tool execution or argument unmarshaling error into an MCP CallToolResult.
type ErrorHandler func(ctx context.Context, err error) (*mcp.CallToolResult, error)

// ToolMeta holds compile-time static metadata for a generated MCP tool.
type ToolMeta struct {
	Name       string
	Operation  string
	HTTPMethod string
	HTTPPath   string
	ReadOnly   bool
}

// ToolFilter decides whether a tool should be registered on the MCP server.
type ToolFilter func(ToolMeta) bool

// RegisterOptions holds resolved options for registering MCP tools.
type RegisterOptions struct {
	Middlewares      []Middleware
	ErrorHandler     ErrorHandler
	ToolFilter       ToolFilter
	MarshalOptions   protojson.MarshalOptions
	UnmarshalOptions protojson.UnmarshalOptions
}

// AllowTool reports whether meta passes the configured ToolFilter, returning true when no filter is set.
func (o *RegisterOptions) AllowTool(meta ToolMeta) bool {
	if o == nil || o.ToolFilter == nil {
		return true
	}
	return o.ToolFilter(meta)
}

// RegisterOption configures tool registration behavior.
// RegisterOption also implements ServerOption so options like WithMiddleware and WithToolFilter
// can be passed directly to NewServer as container defaults.
type RegisterOption func(*RegisterOptions)

func (opt RegisterOption) applyServer(s *Server) {
	if opt != nil {
		s.regOpts = append(s.regOpts, opt)
	}
}

// WithMiddleware appends middlewares to the execution chain in registration order.
func WithMiddleware(m ...Middleware) RegisterOption {
	return func(o *RegisterOptions) {
		for _, mw := range m {
			if mw != nil {
				o.Middlewares = append(o.Middlewares, mw)
			}
		}
	}
}

// WithErrorHandler overrides the default error-to-CallToolResult conversion.
func WithErrorHandler(fn ErrorHandler) RegisterOption {
	return func(o *RegisterOptions) {
		if fn != nil {
			o.ErrorHandler = fn
		}
	}
}

// WithToolFilter configures a predicate to selectively register tools on the MCP server.
func WithToolFilter(fn ToolFilter) RegisterOption {
	return func(o *RegisterOptions) {
		if fn != nil {
			o.ToolFilter = fn
		}
	}
}

// WithMarshalOptions overrides the protojson.MarshalOptions used to serialize tool replies.
func WithMarshalOptions(opts protojson.MarshalOptions) RegisterOption {
	return func(o *RegisterOptions) {
		o.MarshalOptions = opts
	}
}

// WithUnmarshalOptions overrides the protojson.UnmarshalOptions used to deserialize tool arguments.
func WithUnmarshalOptions(opts protojson.UnmarshalOptions) RegisterOption {
	return func(o *RegisterOptions) {
		o.UnmarshalOptions = opts
	}
}

// Chain composes middlewares in order so the first middleware executes outermost.
func Chain(m ...Middleware) Middleware {
	return func(next Handler) Handler {
		for i := len(m) - 1; i >= 0; i-- {
			if m[i] != nil {
				next = m[i](next)
			}
		}
		return next
	}
}

// ApplyRegisterOptions applies opts on top of defaults and ensures ErrorHandler is non-nil.
func ApplyRegisterOptions(defaults RegisterOptions, opts ...RegisterOption) *RegisterOptions {
	resolved := defaults
	if resolved.ErrorHandler == nil {
		resolved.ErrorHandler = DefaultErrorHandler
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&resolved)
		}
	}
	return &resolved
}

// BoolPtr returns a pointer to v for populating optional MCP ToolAnnotations fields
// without relying on Go 1.26+ new(expr) syntax in generated code.
func BoolPtr(v bool) *bool {
	return &v
}
