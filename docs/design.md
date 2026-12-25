# `protoc-gen-go-mcp` 设计方案

## 1. 定位与设计原则

`protoc-gen-go-mcp` 是一个**独立、可跨仓库复用的 `protoc` 代码生成组件**，用于将 `.proto` 中的 Unary `service` / `rpc` 编译生成可注册到 MCP Server 的 Go 端点（`*_mcp.pb.go`），目标对齐 **MCP `2026-07-28` 规范**及官方 Go SDK（`github.com/modelcontextprotocol/go-sdk` `v1.7.0+`）。

核心原则：
1. **独立模块与零业务耦合**：插件目录内置独立 `go.mod`，插件自身及其配套注解、运行时包均不依赖任何特定业务仓库（不使用 `commons.*` 等业务前缀），也不依赖 Kratos、gRPC、Casbin 等宿主框架，可随时独立拆库发布。
2. **生成纯标准 Unary 接口 `<Service>MCPServer`**：生成代码不依赖 `*_http.pb.go` 或 `*_grpc.pb.go`，仅生成标准 `(context.Context, *Req) (*Reply, error)` 方法签名接口，任何业务 Service 实现均可直接传入注册。
3. **白名单显式暴露与编译期防错**：仅对显式标记了 `mcp.annotations.v1.tool` 注解的 Unary RPC 生成 MCP Tool，避免将登录、密码重置等敏感接口误暴露给 AI 客户端；流式 RPC（Client / Server / Bidi Streaming）与 MCP `2026-07-28` 单次自包含 `tools/call` 请求/响应模型不匹配，标记 `tool` 注解时在编译期直接报错（fail-fast）。
4. **中间件解耦校验与鉴权**：借鉴 `protoc-gen-go-http` 的设计，生成代码只负责参数反序列化、上下文元信息注入、中间件链分发与结果/错误转换；参数校验（`protovalidate`）、认证鉴权、日志审计、错误脱敏等能力均通过外置中间件与可插拔钩子完成。

---

## 2. 独立注解定义（随插件分发）

注解 proto 由插件组件自身维护和分发，包名使用通用的独立命名 `mcp.annotations.v1`，字段严格对齐 MCP `ToolAnnotations` 规范：

```proto
// proto/mcp/annotations/v1/annotations.proto
syntax = "proto3";
package mcp.annotations.v1;

import "google/protobuf/descriptor.proto";

option go_package = "github.com/flightzw/protoc-gen-go-mcp/annotations/v1;annotationsv1";

extend google.protobuf.MethodOptions {
  // 使用高段私有扩展号降低冲突风险；若正式对外开源可向 Protobuf Global Extension Registry 申请专属编号
  ToolOptions tool = 81201;
}

extend google.protobuf.FieldOptions {
  // MCP 专属字段级元信息（在编译期直接合入 InputSchema，不改写 *.pb.go）
  FieldOptions field = 81202;
}

message ToolOptions {
  // MCP Tool 名称；留空时默认生成 <rpc> 的 snake_case 形式，并叠加插件参数 tool_prefix
  string name = 1;
  // Tool 描述；留空时依次回退读取 (gnostic.openapi.v3.operation).description/summary 与 RPC 源码注释
  string description = 2;
  // 面向人类展示的标题（映射 MCP ToolAnnotations.Title）
  string title = 3;
  // 是否只读工具（映射 MCP ToolAnnotations.ReadOnlyHint，默认 false）
  bool read_only = 4;
  // 是否幂等（映射 MCP ToolAnnotations.IdempotentHint，默认 false）
  bool idempotent = 5;
  // 是否具有破坏性（映射 MCP ToolAnnotations.DestructiveHint *bool；未设置时保持 nil，由 MCP 规范默认视为 true）
  optional bool destructive = 6;
  // 是否与外部开放域交互（映射 MCP ToolAnnotations.OpenWorldHint *bool；未设置时保持 nil，由 MCP 规范默认视为 true）
  optional bool open_world = 7;
}

message FieldOptions {
  // 面向 LLM 的字段描述（优先级高于 gnostic.openapi.v3.property 与源码注释）
  string description = 1;
  // 为 true 时从生成的 MCP InputSchema 中隐藏该字段
  bool ignore = 2;
  // 显式指定 MCP 场景下是否必填（设置时覆盖 google.api.field_behavior）
  optional bool required = 3;
  // JSON Schema format 提示（如 "date-time"、"email"、"uuid"）
  string format = 4;
  // JSON Schema default 提示值（按字段类型自动转换为对应 JSON 字面量）
  string default_value = 5;
}
```

业务 proto 引用示例：

```proto
import "mcp/annotations/v1/annotations.proto";

rpc GetAccount(GetAccountRequest) returns (GetAccountReply) {
  option (google.api.http) = {get: "/platform/v1/accounts/{id}"};
  option (gnostic.openapi.v3.operation) = {summary: "获取账号详情"};
  option (mcp.annotations.v1.tool) = {
    read_only: true
    open_world: false
  };
}
```

---

## 3. 项目目录结构与模块边界

仓库采用独立 Go Module（`github.com/flightzw/protoc-gen-go-mcp`），根目录保留 `main.go` 入口（支持 `go install github.com/flightzw/protoc-gen-go-mcp@latest` 直接安装），将构建期代码生成逻辑下沉至 `internal/gen/`，运行期轻量库包独立置于 `runtime/`：

```text
protoc-gen-go-mcp/
├── go.mod                             # 独立 Go Module（依赖 google.golang.org/protobuf 与 go-sdk v1.7.0+）
├── go.sum
├── buf.yaml                           # Buf module 根路径与 lint 配置
├── buf.gen.yaml                       # 注解 proto 代码生成配置（buf generate）
├── LICENSE                            # MIT 许可证
├── docs/
│   └── design.md                      # 本设计方案
├── README.md                          # 快速开始与使用说明
├── main.go                            # 构建期 CLI（protogen.Options{}.Run 入口）
├── internal/
│   └── gen/
│       ├── generator.go               # Service/Method 过滤、编译期校验与 *_mcp.pb.go 模板渲染
│       ├── generator_test.go          # 代码生成与 Schema 单元测试
│       ├── mcp.go.tmpl                # *_mcp.pb.go 代码生成模板（go:embed）
│       ├── options.go                 # 解析 mcp.annotations.v1.tool / google.api.http / openapi.v3 / field_behavior / 注释回退
│       └── schema.go                  # protogen.Message -> JSON Schema 递归构建（含 WKT/optional/oneof/环检测）
├── runtime/                           # 运行期轻量库包（生成代码与宿主中间件共同依赖）
│   ├── registrar.go                   # ToolRegistrar、OptionProvider、ToolRecorder、ApplyRegisterOptionsFor
│   ├── server.go                      # 声明式 Server 容器、ToolSelector、InMemorySession、StreamableHTTPHandler
│   ├── middleware.go                  # Handler、Middleware、ToolMeta、ToolFilter、Chain、RegisterOption
│   ├── context.go                     # ToolMeta / Operation / ToolName / CallToolRequest 上下文读写
│   ├── result.go                      # protojson 编解码选项、ErrorHandler、NewToolHandler 与 RegisterTool
│   ├── runtime_test.go                # 运行期基础单元测试
│   └── server_test.go                 # Server 容器、选择器链、InMemorySession 与 StreamableHTTP 测试
├── proto/
│   └── mcp/annotations/v1/
│       └── annotations.proto          # 插件自带的方法级与字段级注解定义
└── annotations/v1/
    └── annotations.pb.go              # 注解 proto 编译产物（由 buf generate 生成）
```

---

## 4. 插件配置参数（`opt`）与编译期校验

### 4.1 配置参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `paths` | `import` | 支持 `source_relative`，与 `protoc-gen-go` 一致 |
| `naming` | `json` | `InputSchema` 属性名与默认 `protojson.MarshalOptions.UseProtoNames` 风格：`json`（camelCase，与 OpenAPI 一致）或 `proto`（snake_case） |
| `enum_type` | `string` | 枚举映射风格：`string`（枚举名字符串）或 `integer`（枚举数值）；同时联动 `InputSchema` 与响应默认 `protojson.MarshalOptions.UseEnumNumbers`，确保收发一致 |
| `tool_prefix` | `""` | 为生成的 Tool 名称统一添加前缀，避免多服务合并注册时命名冲突 |

### 4.2 默认命名与编译期校验

1. **默认命名**：当 `tool.name` 为空时，默认仅取 `<rpc>` 的 `snake_case`（如 `GetAccount` -> `get_account`），若配置了 `tool_prefix` 则拼接为 `<tool_prefix><name>`。
2. **名称合法性校验**：编译期校验最终 Tool 名称必须匹配 `^[a-zA-Z0-9_-]{1,64}$`，同时满足主流 MCP 客户端限制及 MCP `2026-07-28` 规范中 `Mcp-Name` HTTP Header 的合法性要求；不合法时直接报错。
3. **重名检测**：同一文件或同一服务内若出现重复 Tool 名称，编译期直接报错。
4. **流式 RPC 校验**：对标记了 `mcp.annotations.v1.tool` 的 Client / Server / Bidi Streaming RPC，编译期直接报错。
5. **HTTP 元数据提取规则**：编译期读取 RPC 上的 `(google.api.http)` 主绑定（忽略 `additional_bindings`），写入生成代码的 `runtime.ToolMeta`：
   - **仅支持 `get` / `put` / `post` / `delete` / `patch` 五种标准 pattern**，`HTTPMethod` 统一规范为大写（`"GET"` / `"PUT"` / `"POST"` / `"DELETE"` / `"PATCH"`），`HTTPPath` 原样保留 proto 中的路径模板；
   - **不支持 `custom` 等其他 pattern**：未配置 `google.api.http` 或使用非上述五种 pattern 时，不提取 HTTP 绑定，`HTTPMethod` 与 `HTTPPath` 保持为空字符串（由宿主侧按需做 Fail-Closed 校验）。

---

## 5. 运行时契约与生成产物规范（`*_mcp.pb.go`）

### 5.1 `runtime` 包核心契约

```go
package runtime

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
)

type Handler func(ctx context.Context, req any) (any, error)
type Middleware func(Handler) Handler
type ErrorHandler func(ctx context.Context, err error) (*mcp.CallToolResult, error)
type ToolFilter func(ToolMeta) bool

// ToolMeta 描述单个 MCP Tool 在编译期确定的静态元数据（不耦合任何鉴权框架）。
type ToolMeta struct {
	Name       string // MCP Tool 名称，例如 "get_account"
	Operation  string // Protobuf 完整方法名，例如 "/platform.v1.AccountService/GetAccount"
	HTTPMethod string // 大写标准方法（GET/PUT/POST/DELETE/PATCH）；无注解或非标准 pattern 时为空，仅取主绑定
	HTTPPath   string // google.api.http 原始路径模板，例如 "/platform/v1/accounts/{id}"；无注解或非标准 pattern 时为空
	ReadOnly   bool   // 来自 (mcp.annotations.v1.tool).read_only
}

type ToolRegistrar interface {
	AddTool(t *mcp.Tool, h mcp.ToolHandler)
}
type OptionProvider interface {
	RegisterOptions() []RegisterOption
}
type ToolRecorder interface {
	RecordTool(t *mcp.Tool, meta ToolMeta)
}

type RegisteredTool struct {
	Tool *mcp.Tool
	Meta ToolMeta
}
type ToolSelector func(ctx context.Context, tools []RegisteredTool) ([]RegisteredTool, error)
type ServerOption interface { ... } // RegisterOption 同时实现 ServerOption

func NewServer(opts ...ServerOption) *Server
func WithName(name string) ServerOption
func WithVersion(version string) ServerOption
func WithMCPServerOptions(opts *mcp.ServerOptions) ServerOption
func WithLogger(log *slog.Logger) ServerOption
func WithToolSelector(s ...ToolSelector) ServerOption
func ReadOnlyToolFilter(excludedOps ...string) ToolFilter

type RegisterOption func(*RegisterOptions)

func WithMiddleware(m ...Middleware) RegisterOption
func WithErrorHandler(fn ErrorHandler) RegisterOption
func WithToolFilter(fn ToolFilter) RegisterOption
func WithMarshalOptions(opts protojson.MarshalOptions) RegisterOption
func WithUnmarshalOptions(opts protojson.UnmarshalOptions) RegisterOption
func ApplyRegisterOptionsFor(s ToolRegistrar, defaults RegisterOptions, opts ...RegisterOption) *RegisterOptions

func WithToolMeta(ctx context.Context, meta ToolMeta) context.Context
func ToolMetaFromContext(ctx context.Context) (ToolMeta, bool)
func WithOperation(ctx context.Context, op string) context.Context
func OperationFromContext(ctx context.Context) (string, bool)
func WithToolName(ctx context.Context, name string) context.Context
func ToolNameFromContext(ctx context.Context) (string, bool)
// 透传原生 *mcp.CallToolRequest，便于读取 2026-07-28 params._meta 或发送进度通知，且不破坏标准 Unary 方法签名
func WithCallToolRequest(ctx context.Context, req *mcp.CallToolRequest) context.Context
func CallToolRequestFromContext(ctx context.Context) (*mcp.CallToolRequest, bool)
```

> `Handler` 与 Kratos `middleware.Handler`（`func(context.Context, any) (any, error)`）完全同构，宿主项目可通过极薄的适配器复用现有中间件。

### 5.2 生成接口与注册函数

若 `.proto` 文件中存在标记了 `mcp.annotations.v1.tool` 的 RPC，则生成同包下的 `<file>_mcp.pb.go`；无符合条件 RPC 时跳过生成：

```go
// Code generated by protoc-gen-go-mcp. DO NOT EDIT.
package v1

import (
	context "context"

	mcpruntime "github.com/flightzw/protoc-gen-go-mcp/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	MCPToolAccountServiceGetAccount      = "get_account"
	MCPOperationAccountServiceGetAccount = "/platform.v1.AccountService/GetAccount"
)

type AccountServiceMCPServer interface {
	GetAccount(context.Context, *GetAccountRequest) (*GetAccountReply, error)
}

// AccountServiceMCPTools 返回该 Service 下所有 MCP Tool 的静态元数据副本，便于宿主做事前裁剪、权限同步或审计导出。
func AccountServiceMCPTools() []mcpruntime.ToolMeta {
	return []mcpruntime.ToolMeta{
		{
			Name:       MCPToolAccountServiceGetAccount,
			Operation:  MCPOperationAccountServiceGetAccount,
			HTTPMethod: "GET",
			HTTPPath:   "/platform/v1/accounts/{id}",
			ReadOnly:   true,
		},
	}
}

func RegisterAccountServiceMCPServer(s mcpruntime.ToolRegistrar, srv AccountServiceMCPServer, opts ...mcpruntime.RegisterOption) {
	// 1. 通过 ApplyRegisterOptionsFor 按 defaults -> Server.RegisterOptions() -> opts 顺序合并配置
	// 2. 通过 mcpruntime.RegisterTool(s, &mcp.Tool{...}, tools[i], srv.<Method>, cfg) 完成过滤判断、中间件链预组装、s.AddTool 注册及 ToolRecorder 记录
}
```

### 5.3 Tool Handler 执行链路

1. **参数反序列化**：
   - 若 `req.Params.Arguments` 为空切片或 `null`，先兜底为 `{}`；
   - 使用 `UnmarshalOptions`（默认 `protojson.UnmarshalOptions{DiscardUnknown: true}`）将 `arguments` 解析为 `*<Method>Request`；
   - 反序列化失败时直接交由 `ErrorHandler` 处理。
2. **注入上下文元信息**：`ExecuteTool` 接收当前工具的 `meta ToolMeta`，通过 `mcpruntime.WithToolMeta(ctx, meta)`、`mcpruntime.WithOperation(ctx, meta.Operation)`、`mcpruntime.WithToolName(ctx, meta.Name)` 与 `mcpruntime.WithCallToolRequest(ctx, req)` 写入 `ctx`。
3. **中间件链执行**：按注册顺序包装 `opts` 中的 `Middleware`，最内层执行类型断言并调用 `srv.<Method>(ctx, req.(*<Method>Request))`。
4. **结果与错误转换**：
   - 若返回 `err != nil`，调用 `ErrorHandler`；默认实现返回 `&mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}` 与 `nil` 协议错误（让 LLM 感知失败原因并修正重试），宿主可通过 `WithErrorHandler` 自定义错误格式化与脱敏。
   - 若成功，使用 `MarshalOptions`（默认联动 `naming` 与 `enum_type`）将 `*<Method>Reply` 序列化为 JSON 字符串，封装为 `&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: ...}}}` 返回。

---

## 6. `InputSchema` 映射规则

插件在编译期根据 `method.Input` 的 `protogen.Message` 递归生成符合 JSON Schema 的结构（通过 `json.RawMessage` 传入 `mcp.Tool.InputSchema`）：

### 6.1 描述与必填回退策略

- **Tool 描述优先级**：`(mcp.annotations.v1.tool).description` → `(gnostic.openapi.v3.operation).description` / `summary` → RPC `Comments.Leading`。
- **字段描述优先级**：`(mcp.annotations.v1.field).description` → `(gnostic.openapi.v3.property).description` → 字段 `Comments.Leading`（确保未写 OpenAPI 注解、仅写行前注释的字段如 AIP-160 `filter` 说明也能完整传递给 LLM）。
- **字段隐藏与必填**：`(mcp.annotations.v1.field).ignore = true` 直接从 `InputSchema` 排除；`(mcp.annotations.v1.field).required` 显式设置时优先覆盖 `(google.api.field_behavior) = REQUIRED`；`format` 与 `default_value` 直接写入对应 JSON Schema 属性。

### 6.2 类型映射表

| Proto 元素 | JSON Schema 映射 |
| --- | --- |
| 空 Request `message` | 固定生成 `{"type": "object", "properties": {}}`（满足 `go-sdk` 强校验） |
| `string` | `{"type": "string"}` |
| `bytes` | `{"type": "string", "contentEncoding": "base64"}` |
| `bool` | `{"type": "boolean"}` |
| `int32` / `sint32` / `uint32` / `fixed32` / `sfixed32` | `{"type": "integer"}` |
| `int64` / `sint64` / `uint64` / `fixed64` / `sfixed64` | `{"type": "string"}`，并在字段 `description` 中自动提示以十进制字符串传递（符合 `protojson` 规范，兼容所有 MCP 客户端且避免 64 位整数精度丢失） |
| `float` / `double` | `{"type": "number"}` |
| `enum` | 按 `enum_type` 输出：`string` -> `{"type": "string", "enum": [...]}`，`integer` -> `{"type": "integer", "enum": [...]}`；同时在 `description` 自动补充各枚举值与注释说明 |
| `optional` 标量（proto3 synthetic `oneof`） | 按对应标量类型正常输出（通过 `field.Desc.HasOptionalKeyword()` 与真实 `oneof` 区分） |
| 真实 `oneof` | 将互斥成员生成 `properties` 并附带 `oneOf` 约束（或互斥说明） |
| `repeated T` | `{"type": "array", "items": ...}` |
| `map<K, V>` | `{"type": "object", "additionalProperties": ...}` |
| 内嵌 `message`（如 `Form`） | `{"type": "object", "properties": {...}, "required": [...]}`；递归时做环检测，遇自引用/循环嵌套降级为 `{"type": "object"}` |

### 6.3 Well-Known Types（WKT）映射

| Protobuf WKT | JSON Schema 映射（与 `protojson` 一致） |
| --- | --- |
| `google.protobuf.Timestamp` | `{"type": "string", "format": "date-time"}` |
| `google.protobuf.Duration` | `{"type": "string"}`（说明如 `"3.5s"`） |
| `google.protobuf.Empty` | `{"type": "object", "properties": {}}` |
| `google.protobuf.Struct` | `{"type": "object"}` |
| `google.protobuf.Value` | `{}`（任意 JSON 值） |
| `google.protobuf.FieldMask` | `{"type": "string"}`（逗号分隔字段路径） |
| `google.protobuf.*Value`（Wrappers） | 映射为对应内部标量类型的 Schema |

---

## 7. Buf 构建集成与宿主接入参考

### 7.1 Buf 配置规范

1. 在宿主项目的 `buf.yaml` 中将插件注解目录（或同步到 `third_party/` 的 `mcp/annotations/v1/annotations.proto`）纳入 `modules`，使业务 proto 可以正常 `import "mcp/annotations/v1/annotations.proto"` 并通过 `buf lint`：

```yaml
version: v2
modules:
  - path: api
  - path: third_party
```

2. 注解自身的 `annotations/v1/annotations.pb.go` 由本仓库根目录的 `buf.gen.yaml` 独立生成（执行 `buf generate`）。
3. 业务项目的 `buf.gen.yaml` 接入已安装的 `protoc-gen-go-mcp` 插件：

```yaml
version: v2
inputs:
  - directory: api

plugins:
  - local: protoc-gen-go-mcp
    out: api
    opt:
      - paths=source_relative
      - naming=json
      - enum_type=string
```

### 7.2 宿主侧接入参考（基于 MCP `2026-07-28` 无状态模式）

以下仅作为宿主侧使用生成代码的最小参考，具体认证、多租户上下文与权限映射由宿主自行决定：

```go
mcpSrv := mcpruntime.NewServer(
	mcpruntime.WithName(c.Name),
	mcpruntime.WithVersion("v1.0.0"),
	mcpruntime.WithToolFilter(mcpruntime.ReadOnlyToolFilter()),
	mcpruntime.WithMiddleware(
		mcpRecoveryMiddleware(),
		mcpLoggingMiddleware(logger),
		mcpValidateMiddleware(),        // 对 req.(proto.Message) 执行 protovalidate
		mcpAuthzMiddleware(authorizer), // 事中鉴权：直接通过 mcpruntime.ToolMetaFromContext(ctx) 读取 HTTPMethod / HTTPPath / Operation
	),
	mcpruntime.WithErrorHandler(mcpErrorHandler), // 宿主侧错误脱敏与格式化
	mcpruntime.WithToolSelector(
		mcpAuthzBatchSelector(authorizer), // 事前裁剪：tools/list 与 SelectTools 自动执行
	),
)
v1.RegisterAccountServiceMCPServer(mcpSrv, accounts)

// 对齐 MCP 2026-07-28 规范：使用无状态模式（原生校验 Mcp-Protocol-Version / Mcp-Method / Mcp-Name 请求头）
handler := mcpSrv.StreamableHTTPHandler(&mcp.StreamableHTTPOptions{
	Stateless: true,
})
```
