package runtime

import "github.com/modelcontextprotocol/go-sdk/mcp"

// ToolRegistrar abstracts an MCP tool registration target.
// *mcp.Server natively implements AddTool(*mcp.Tool, mcp.ToolHandler),
// keeping existing callers passing *mcp.Server 100% source-compatible.
type ToolRegistrar interface {
	AddTool(t *mcp.Tool, h mcp.ToolHandler)
}

// OptionProvider is optionally implemented by containers such as *Server
// to supply container-level default RegisterOptions during service registration.
type OptionProvider interface {
	RegisterOptions() []RegisterOption
}

// ToolRecorder is optionally implemented by containers such as *Server
// to record each tool that passes ToolFilter and is actually registered.
type ToolRecorder interface {
	RecordTool(t *mcp.Tool, meta ToolMeta)
}

// ApplyRegisterOptionsFor resolves registration options in precedence order:
// defaults -> registrar's OptionProvider options (if any) -> explicit call opts.
// Middlewares are appended in order so container middlewares wrap call-level middlewares.
func ApplyRegisterOptionsFor(s ToolRegistrar, defaults RegisterOptions, opts ...RegisterOption) *RegisterOptions {
	var merged []RegisterOption
	if provider, ok := s.(OptionProvider); ok && provider != nil {
		merged = append(merged, provider.RegisterOptions()...)
	}
	merged = append(merged, opts...)
	return ApplyRegisterOptions(defaults, merged...)
}
