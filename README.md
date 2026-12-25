# protoc-gen-go-mcp

将 `.proto` 中标记了注解的 Unary RPC 编译生成可注册到 MCP Server 的 Go 代码（`*_mcp.pb.go`），对齐 **MCP `2026-07-28` 规范** 与官方 Go SDK（`github.com/modelcontextprotocol/go-sdk`）。

## 特性

- **显式白名单暴露**：仅对标记 `(mcp.annotations.v1.tool)` 的 Unary RPC 生成 MCP Tool，流式 RPC 编译期直接报错（fail-fast）。
- **零框架耦合**：生成标准 Unary 接口 `<Service>MCPServer`，不依赖 gRPC / HTTP 生成产物或特定业务框架。
- **自动生成 `InputSchema`**：递归映射 Protobuf 类型、WKT、`optional`、`oneof`、枚举注释及字段级注解 `(mcp.annotations.v1.field)`，并支持环检测。
- **可插拔中间件**：通过 `runtime` 包支持中间件链（校验、鉴权、日志、恢复等）与自定义错误处理。

## 安装

```bash
go install github.com/flightzw/protoc-gen-go-mcp@latest
```

## 快速开始

### 1. 在 `.proto` 中声明 MCP Tool

将本仓库的 `proto/mcp/annotations/v1/annotations.proto` 引入你的 proto 依赖路径，并在需要暴露的 RPC 上添加注解：

```proto
import "mcp/annotations/v1/annotations.proto";

service AccountService {
  rpc GetAccount(GetAccountRequest) returns (GetAccountReply) {
    option (mcp.annotations.v1.tool) = {
      description: "获取账号详情"
      read_only: true
      open_world: false
    };
  }
}
```

### 2. 配置 `buf.gen.yaml` 生成代码

```yaml
version: v2
plugins:
  - local: protoc-gen-go-mcp
    out: api
    opt:
      - paths=source_relative
      - naming=json
      - enum_type=string
```

### 3. 注册到 MCP Server

推荐使用 `runtime.Server` 容器集中配置横切能力（同时 100% 兼容直接传入 `*mcp.Server`）：

```go
mcpSrv := mcpruntime.NewServer(
	mcpruntime.WithName("my-service"),
	mcpruntime.WithVersion("v1.0.0"),
	mcpruntime.WithToolFilter(mcpruntime.ReadOnlyToolFilter()),
	mcpruntime.WithMiddleware(recoveryMiddleware, authzMiddleware),
	mcpruntime.WithErrorHandler(customErrorHandler),
)

v1.RegisterAccountServiceMCPServer(mcpSrv, accountServiceImpl)

// 直接挂载为 StreamableHTTP Handler（或使用 mcpSrv.OpenInMemorySession(ctx) 进程内调用）
handler := mcpSrv.StreamableHTTPHandler(&mcp.StreamableHTTPOptions{Stateless: true})
```

## 插件参数（`opt`）

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `paths` | `import` | 支持 `source_relative`，与 `protoc-gen-go` 一致 |
| `naming` | `json` | `InputSchema` 属性名与响应编解码风格：`json`（camelCase）或 `proto`（snake_case） |
| `enum_type` | `string` | 枚举风格：`string`（枚举名）或 `integer`（枚举数值），收发自动联动 |
| `tool_prefix` | `""` | 为所有生成的 Tool 名称统一添加前缀 |

## 目录结构

```text
protoc-gen-go-mcp/
├── main.go                     # protoc 插件 CLI 入口
├── internal/gen/               # 代码生成、模板、注解解析与 JSON Schema 构建
├── runtime/                    # 生成代码依赖的运行期轻量库（ToolMeta、ToolFilter、中间件、上下文、结果转换）
├── proto/mcp/annotations/v1/   # 方法级与字段级注解 proto 源码
├── annotations/v1/             # 注解 proto 编译产物
├── examples/                   # 示例 proto、生成产物与可运行 MCP Server
├── buf.yaml                    # Buf module 与 lint 配置
├── buf.gen.yaml                # 注解代码生成配置
└── docs/design.md              # 详细设计方案
```

## 本地开发

```bash
# 重新生成注解 Go 代码
buf generate

# 重新生成示例 Go 代码
buf generate --template examples/buf.gen.yaml

# 运行单元测试
go test ./...

# 启动示例 MCP Server
go run ./examples/server
```

## 详细文档

完整的设计原则、注解字段说明、编译期校验规则、`InputSchema` 类型与 WKT 映射表、以及宿主接入细节，请参见 [docs/design.md](docs/design.md)。
