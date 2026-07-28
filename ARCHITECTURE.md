# mcp-proxy 架构文档

## 1. 项目概述

mcp-proxy 是一个 Go 项目，核心功能是**自动将 OpenAPI/Swagger 规范文档转换为 MCP (Model Context Protocol) 工具**。它充当 API 网关/代理层，让 AI 模型能够通过 MCP 协议发现和调用任意的 HTTP API。

### 核心能力

- 从远程 URL 或数据库读取 Swagger/OpenAPI 2.0/3.0 规范
- 自动将 API 端点转换为 MCP tools
- 支持 SSE、HTTP、STDIO 三种 MCP 传输模式
- 作为代理层转发请求到真实后端服务
- 支持 OAuth2 认证（GitHub / Google）
- 提供 Web Dashboard 管理多端点、启用/禁用 API 路径
- 基于 MySQL 持久化配置与运行时状态

---

## 2. 代码逻辑图

```
                          ┌─────────────────────────────────┐
                          │       cmd/muti-mcp/main.go       │
                          │         程序入口 & 编排层          │
                          └──────────────┬──────────────────┘
                                         │
                    ┌────────────────────┼────────────────────┐
                    │                    │                    │
              ┌─────▼─────┐      ┌──────▼──────┐      ┌──────▼──────┐
              │   config   │      │  registry   │      │    web      │
              │ 配置加载层  │      │  服务注册表  │      │ Dashboard  │
              └─────┬─────┘      └──────┬──────┘      └──────┬──────┘
                    │                    │                    │
        ┌───────────┼────────────────────┼────────────────────┼──────────┐
        │           │        FX 依赖注入容器（每个 Endpoint 一个）         │
        │           │                                                  │
        │  ┌────────▼────────┐  ┌────────▼────────┐  ┌────────▼────────┐│
        │  │    server       │  │    parser        │  │   requester     ││
        │  │  MCP 服务层     │  │  OpenAPI 解析层   │  │  HTTP 代理层    ││
        │  │                 │  │                  │  │                 ││
        │  │ • SSE/HTTP/STDIO│  │ • Swagger→MCP   │  │ • 请求构建      ││
        │  │ • Tool 注册     │  │ • Schema→Option │  │ • 认证注入      ││
        │  │ • 热重载        │  │ • Path 同步     │  │ • 响应透传      ││
        │  └────────┬────────┘  └────────┬────────┘  └────────┬────────┘│
        │           │                    │                    │         │
        └───────────┼────────────────────┼────────────────────┼─────────┘
                    │                    │                    │
          ┌─────────▼─────────┐          │                    │
          │      auth         │          │                    │
          │   OAuth2 认证层    │          │                    │
          │                   │          │                    │
          │ • GitHub Provider │          │                    │
          │ • Google Provider │          │                    │
          │ • Bearer Token   │          │                    │
          └───────────────────┘          │                    │
                                         │                    │
                               ┌─────────▼─────────┐          │
                               │     swagger       │          │
                               │   远程文档拉取      │          │
                               │                   │          │
                               │ • FetchSwagger    │          │
                               │ • JSON 格式化     │          │
                               └───────────────────┘          │
                                                              │
                                                    ┌─────────▼─────────┐
                                                    │  Backend Service  │
                                                    │  真实 API 服务     │
                                                    └───────────────────┘
```

### 2.1 模块职责

| 模块 | 路径 | 职责 |
|------|------|------|
| **入口** | `cmd/muti-mcp/main.go` | 启动入口，加载配置，创建每个 Endpoint 的 FX App，启动 Dashboard，优雅关闭 |
| **配置** | `internal/config/` | 从 YAML + MySQL 加载多端点配置；管理全局 DB 连接 |
| **服务端** | `internal/server/` | MCP Server 生命周期管理：启动、工具注册、热重载、健康检查 |
| **解析器** | `internal/parser/` | 解析 OpenAPI/Swagger 规范，提取路径/方法/参数/请求体 → RouteConfig + MCP Tool |
| **请求器** | `internal/requester/` | 构建 HTTP 请求（URL/参数/Header/Body），注入认证，执行请求并返回响应 |
| **认证** | `internal/auth/` | OAuth2 认证服务，支持 GitHub/Google Provider，Bearer Token 验证 |
| **Dashboard** | `internal/web/` | REST API（Endpoints CRUD + Paths 启用/禁用）+ 嵌入式 Vue 前端 |
| **注册表** | `internal/registry/` | 线程安全的内存注册表，管理所有运行中的 Server 实例 |
| **日志** | `internal/logger/` | 基于 zap 的结构化日志，支持 console/JSON 格式 |
| **模型** | `internal/models/` | DB 实体：SwaggerDoc（文档内容）、SwaggerPath（路径启用状态） |
| **远程拉取** | `swagger/` | 从远程 URL 拉取 Swagger JSON 文档并格式化 |
| **工具** | `internal/utils/` | JSON 响应写入工具函数 |
| **类型** | `internal/types/` | 自定义类型（JSONStringMap for GORM JSON 字段） |

---

## 3. 数据流图

### 3.1 启动流程

```
  ┌──────────┐     ┌──────────────────┐     ┌─────────────────────┐
  │ main()   │────▶│ LoadMutiConfig() │────▶│ CovertToConfig()    │
  │          │     │ 读取 YAML 配置    │     │ 从 MySQL endpoints  │
  │          │     │ config/muti_     │     │ 表加载端点列表       │
  │          │     │ config.yaml      │     │ 转换为 []*Config     │
  └──────────┘     └──────────────────┘     └──────────┬──────────┘
                                                       │
                                              ┌────────▼──────────┐
                                              │ 遍历每个 Config    │
                                              │ 创建 FX App        │
                                              └────────┬──────────┘
                                                       │
                              ┌────────────────────────┼────────────────────────┐
                              │                        │                        │
                    ┌─────────▼─────────┐   ┌──────────▼──────────┐   ┌─────────▼─────────┐
                    │  parser.Init()   │   │  requester 注入     │   │  server 注册      │
                    │  获取 Swagger    │   │  构建 HTTP 客户端    │   │  到 Registry       │
                    │  DB → Remote →   │   │  认证管理器注入      │   │                   │
                    │  Parse → Tools   │   └─────────────────────┘   └─────────┬─────────┘
                    └─────────┬─────────┘                                     │
                              │                                     ┌─────────▼─────────┐
                    ┌─────────▼─────────┐                           │  srv.Start(ctx)   │
                    │ setupTools()     │                           │  根据 Mode 启动    │
                    │ 遍历 RouteTools  │                           │  SSE/HTTP/STDIO   │
                    │ BuildRouteExec   │                           └───────────────────┘
                    │ mcp.AddTool()    │
                    └──────────────────┘
```

### 3.2 请求处理流程（MCP Tool 调用）

```
  ┌──────────┐      ┌──────────────┐      ┌─────────────────┐      ┌──────────────────┐
  │ AI 模型  │─────▶│ MCP Server   │─────▶│ Tool Handler    │─────▶│ Route Executor   │
  │ (Client) │      │ SSE/HTTP/     │      │ 提取 params     │      │ BuildRequest()   │
  │          │◀─────│ STDIO        │◀─────│ 调用 executor   │◀─────│ execute()        │
  └──────────┘      └──────────────┘      └─────────────────┘      └────────┬─────────┘
                                                                            │
                                                              ┌─────────────▼─────────────┐
                                                              │  HTTPRequestBuilder       │
                                                              │                           │
                                                              │  1. buildURL()            │
                                                              │     - 替换 Path 参数       │
                                                              │     - 拼接 BaseURL/       │
                                                              │       GatewayURL          │
                                                              │                           │
                                                              │  2. addQueryParams()      │
                                                              │     - GET 请求拼接 ?k=v   │
                                                              │                           │
                                                              │  3. createRequestBody()   │
                                                              │     - POST/PUT/PATCH:     │
                                                              │       JSON body           │
                                                              │     - Multipart: 文件上传  │
                                                              │                           │
                                                              │  4. Merge Headers         │
                                                              │     - Config Headers      │
                                                              │     - Route Headers       │
                                                              │                           │
                                                              │  5. ApplyAuth()           │
                                                              │     - Basic/Bearer/APIKey │
                                                              │     - OAuth2 Token        │
                                                              └─────────────┬─────────────┘
                                                                            │
                                                              ┌─────────────▼─────────────┐
                                                              │  http.Client.Do(req)      │
                                                              │                           │
                                                              │  发送到真实后端服务         │
                                                              │  BaseURL/GatewayURL       │
                                                              │  + Path + Query + Body    │
                                                              └─────────────┬─────────────┘
                                                                            │
                                                              ┌─────────────▼─────────────┐
                                                              │  Response                 │
                                                              │  - StatusCode             │
                                                              │  - Body ([]byte)          │
                                                              │  - Headers                │
                                                              │  返回给 MCP Client         │
                                                              └───────────────────────────┘
```

### 3.3 Swagger 文档获取 → 解析 → 工具注册 完整链路

```
  ┌───────────────────────────────────────────────────────────────────────┐
  │                      parser.Init(config)                              │
  │                                                                       │
  │  ┌─────────────────┐   ┌──────────────────┐                       │
  │  │ 1. 优先 DB 读取  │──▶│ 2. 远程 URL 拉取  │                       │
  │  │ SwaggerDoc 表    │   │ FetchSwaggerBytes │                       │
  │  │ (MySQL)          │   │ DocPath + BaseURL │                       │
  │  │                  │   │ ──▶ JSON 格式化   │                       │
  │  └─────────────────┘   └────────┬─────────┘                       │
  │                                 │                                     │
  │                                 ▼                                     │
  │                    ┌────────────────────────┐                         │
  │                    │ 3'. 远程获取后：        │                         │
  │                    │  - 存入 SwaggerDoc 表   │                         │
  │                    │  - 同步 SwaggerPath 表  │                         │
  │                    │    (新增/删除 paths)     │                         │
  │                    └────────────┬───────────┘                         │
  │                                 │                                     │
  │  ┌──────────────────────────────▼──────────────────────────────────┐  │
  │  │ detectAndParseOpenAPI(data)                                     │  │
  │  │                                                                 │  │
  │  │  检测版本字段:                                                    │  │
  │  │  ├─ "swagger": "2.0" → openapi2conv.ToV3() → OpenAPI 3.0       │  │
  │  │  └─ "openapi": "3.x" → openapi3.Loader.LoadFromData()          │  │
  │  │                                                                 │  │
  │  │  产出: *openapi3.T (doc)                                        │  │
  │  └──────────────────────────────┬──────────────────────────────────┘  │
  │                                 │                                     │
  │  ┌──────────────────────────────▼──────────────────────────────────┐  │
  │  │ processOperations()                                             │  │
  │  │                                                                 │  │
  │  │  for path, pathItem in doc.Paths:                               │  │
  │  │    ├─ shouldSkipPath() → 跳过 /actuator/*                       │  │
  │  │    ├─ 遍历 GET/POST/PUT/DELETE/PATCH                            │  │
  │  │    ├─ adjuster.ExistsInMCP() → 检查是否需要暴露                   │  │
  │  │    ├─ createRouteConfig() → RouteConfig                         │  │
  │  │    │   ├─ Headers (Content-Type, Accept)                        │  │
  │  │    │   ├─ QueryParams (from operation.Parameters)               │  │
  │  │    │   ├─ BodyFields (from requestBody schema)                  │  │
  │  │    │   └─ Description (adjuster 可覆盖)                          │  │
  │  │    └─ generateTool(routeConfig) → mcp.Tool                      │  │
  │  │        ├─ Path params → mcp.WithString(Required)                │  │
  │  │        ├─ Query params → mcp.WithString                         │  │
  │  │        ├─ Form fields → mcp.WithString                          │  │
  │  │        ├─ Body → schemaToMCPOptions() 递归解析 Schema            │  │
  │  │        └─ File upload → mcp.WithString("file", Required)        │  │
  │  └──────────────────────────────┬──────────────────────────────────┘  │
  │                                 │                                     │
  │  产出: []*RouteTool = []struct{ RouteConfig + mcp.Tool }             │
  └─────────────────────────────────┬───────────────────────────────────┘
                                    │
  ┌─────────────────────────────────▼───────────────────────────────────┐
  │                      setupTools()                                   │
  │                                                                     │
  │  for route in routes:                                               │
  │    1. 检查 SwaggerPath 表是否启用（enabled = true）                   │
  │    2. BuildRouteExecutor(routeConfig) → RouteExecutor 函数           │
  │    3. mcp.AddTool(tool, handler)                                    │
  │                                                                     │
  │  RouteExecutor 实际是一个闭包:                                        │
  │    func(ctx, params) → (*Response, error) {                         │
  │      builder.BuildRequest(params) → Request                         │
  │      client.Do(request) → Response                                  │
  │    }                                                                │
  └─────────────────────────────────────────────────────────────────────┘
```

### 3.4 端点生命周期管理

```
  ┌─────────────────────────────────────────────────────────────────────┐
  │                         Web Dashboard                                │
  │                                                                     │
  │  POST /mcp/api/endpoints        → 创建新 Endpoint + 自动启动          │
  │  GET  /mcp/api/endpoints        → 列出所有 Endpoint                   │
  │  GET  /mcp/api/endpoints/:name  → 查看单个 Endpoint                   │
  │  PUT  /mcp/api/endpoints/:name  → 更新 Endpoint 配置                  │
  │  DELETE /mcp/api/endpoints/:name → 停止 + 删除 Endpoint               │
  │                                                                     │
  │  PUT  /mcp/api/endpoints/:name/enabled  → 启用/禁用 Endpoint          │
  │  POST /mcp/api/endpoints/:name/reload   → 重载 Endpoint              │
  │       (重新拉取远程 Swagger → 重新解析 → 热重启 MCP Server)              │
  │                                                                     │
  │  GET  /mcp/api/paths?service=X  → 查看服务下的路径状态                 │
  │  PUT  /mcp/api/paths             → 启用/禁用特定路径                   │
  │       (立即生效 → Server.ReloadToolsFromDB())                        │
  │                                                                     │
  │  GET  /mcp/servers              → 聚合查看所有 Server 信息+工具列表    │
  │  GET  /mcp/                     → Vue 前端界面 (嵌入式静态资源)         │
  └─────────────────────────────────────────────────────────────────────┘
                                    │
                                    ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │  endpointRuntimeController                                          │
  │                                                                     │
  │  startEndpointByName(name)                                          │
  │    └─▶ LoadRuntimeConfigByName(name) → 从 MySQL 加载单条配置          │
  │        └─▶ startEndpointConfig(cfg)                                  │
  │            └─▶ createEndpointApp(cfg) → fx.New(...)                  │
  │                └─▶ startFXApp(app) → app.Start()                     │
  │                                                                     │
  │  stopEndpoint(name)                                                 │
  │    └─▶ RemoveByService(name) → app.Stop()                           │
  │                                                                     │
  │  ReloadEndpoint(name)                                               │
  │    └─▶ stopEndpoint() → startEndpointByName()                       │
  │                                                                     │
  │  SetEndpointEnabled(name, enabled)                                  │
  │    ├─ enabled=true  → startEndpointByName() (如果尚不存在)             │
  │    └─ enabled=false → stopEndpoint()                                │
  └─────────────────────────────────────────────────────────────────────┘
```

### 3.5 认证流程（OAuth2）

```
  ┌──────────────────────────────────────────────────────────────────┐
  │                     auth.Service                                 │
  │                                                                  │
  │  setupAuth() 中根据配置创建 Provider:                             │
  │  ├─ "google" → NewGoogleProvider(oauthConfig)                    │
  │  └─ "github" → NewGitHubProvider(oauthConfig)                    │
  │                                                                  │
  │  注册的 OAuth 端点（目前注释掉）:                                  │
  │  ├─ GET  /.well-known/oauth-protected-resource                   │
  │  ├─ GET  /.well-known/oauth-authorization-server                 │
  │  ├─ GET  /oauth/authorize                                        │
  │  ├─ POST /oauth/token                                            │
  │  ├─ POST /oauth/register                                         │
  │  └─ GET  /oauth/callback                                         │
  │                                                                  │
  │  中间件:                                                          │
  │  ├─ Authenticate() → 强制认证，从 Authorization Header 提取 Token  │
  │  ├─ OptionalAuthenticate() → 可选认证                             │
  │  └─ CORSWithOrigins() → 跨域处理                                  │
  │                                                                  │
  │  请求认证（requester 侧）:                                         │
  │  └─ HTTPAuthManager.ApplyAuth(req)                               │
  │     ├─ Basic Auth → Base64(username:password)                    │
  │     ├─ Bearer Token → Authorization: Bearer xxx                  │
  │     └─ API Key → 自定义 Header                                    │
  └──────────────────────────────────────────────────────────────────┘
```

---

## 4. 关键数据结构

### 4.1 配置结构

```
MutiConfig (YAML 根)
├── Server: ServerConfig         # 聚合 Dashboard 端口
├── Logging: LoggingConfig       # 日志配置
├── DB: DBConfig                 # MySQL 连接信息
├── OAuth: *OAuthConfig          # OAuth2 配置
└── EndpointConfig: []MutiEndpointConfig  # 端点列表 (YAML 仅占位)
                                           实际从 MySQL endpoints 表加载

InstanceConfig (单个 Endpoint 运行时配置)
├── Server: ServerConfig         # 服务名/版本/端口/模式
├── Logging: LoggingConfig
├── EndpointConfig: EndpointConfig  # 端点名/BaseURL/GatewayURL/DocPath/Auth
└── AppAuth: *AppAuthConfig
```

### 4.2 路由配置结构

```
RouteConfig
├── Path: string                 # /api/users/{id}
├── Method: string               # GET/POST/PUT/DELETE/PATCH
├── Description: string
├── Headers: map[string]string
├── Parameters: map[string]string
└── MethodConfig
    ├── QueryParams: []QueryParamInfo
    ├── BodyFields: []BodyFieldInfo
    ├── FormFields: []string
    └── FileUpload: *FileUploadConfig

RouteTool
├── RouteConfig: *RouteConfig
└── Tool: mcp.Tool               # MCP 工具定义（名称/描述/参数Schema）
```

### 4.3 数据库表

```
endpoints                        # 端点配置表（Web Dashboard 管理）
├── name (唯一)
├── enabled, version
├── mode, port, host, timeout
├── base_url, gateway_url, doc_path
├── auth_type, auth_config (JSON), headers (JSON)

swagger_docs                     # Swagger 文档内容缓存
├── name (唯一, 对应 endpoint name)
├── content (LONGTEXT)           # Swagger JSON 原文
└── created_at, updated_at

swagger_paths                    # 路径启用状态
├── service_name + path (联合唯一)
├── enabled (bool)
```

---

## 5. 依赖关系

```
                          ┌───────────────────────┐
                          │   mcp-go/server       │
                          │   (MCP 协议实现)       │
                          └───────────┬───────────┘
                                      │
                    ┌─────────────────┼─────────────────┐
                    │                 │                 │
              ┌─────▼─────┐   ┌──────▼──────┐   ┌──────▼──────┐
              │ internal/  │   │  internal/  │   │  internal/  │
              │ server     │   │  requester  │   │  parser     │
              └─────┬─────┘   └──────┬──────┘   └──────┬──────┘
                    │               │                 │
                    │         ┌─────▼─────┐     ┌─────▼──────┐
                    │         │  swagger  │     │  kin-openapi│
                    │         │  (远程拉取) │     │  (OpenAPI   │
                    │         └───────────┘     │   解析库)   │
                    │                           └────────────┘
              ┌─────▼─────┐
              │ internal/  │
              │ auth       │
              └─────┬─────┘
                    │
              ┌─────▼─────┐     ┌──────────┐     ┌──────────┐
              │ internal/  │────▶│  MySQL   │◀────│ internal/ │
              │ config     │     │ (GORM)   │     │ models    │
              └─────┬─────┘     └──────────┘     └──────────┘
                    │
              ┌─────▼─────┐
              │ internal/  │
              │ web        │
              │ (Dashboard)│
              └────────────┘
```

---

## 6. 关键技术细节

### 6.1 FX 依赖注入

项目使用 Uber FX 框架管理依赖。每个 Endpoint 都是一个独立的 FX App，具备自己的生命周期：

```go
fx.New(
    parser.Module,      // 提供 SwaggerParser
    server.Module,      // 提供 Server (通过 buildServer)
    requester.Module,   // 提供 HTTPRequester + HTTPAuthManager
    fx.Provide(func() *config.Config { return cfg }),
    fx.Provide(func() *config.EndpointConfig { return &cfg.EndpointConfig }),
    fx.Invoke(/* 启动逻辑 */),
)
```

### 6.2 热重载机制

`Server.ReloadToolsFromDB()` 实现了零停机工具重载：

1. 重建 `mcpserver.MCPServer` 实例
2. 重新执行 `setupTools()` 注册工具
3. SSE/HTTP 模式下：创建新 `http.Server` + 新 Handler，先监听再优雅关闭旧实例
4. STDIO 模式不需要重启（进程生命周期绑定）

### 6.3 路径启用/禁用

- Swagger 解析后默认所有路径 `enabled = false`
- 通过 `PUT /mcp/api/paths` 设置 `enabled = true`
- `setupTools()` 中仅注册已启用的路径工具
- 变更后自动触发 `ReloadToolsFromDB()`

### 6.4 架构模式总结

| 模式 | 说明 |
|------|------|
| **多实例** | 一个进程管理多个 MCP Server 实例，每个对应一个后端 API |
| **配置外置** | 端点配置存 MySQL，支持运行时增删改查 |
| **文档缓存** | Swagger JSON 先查 DB 缓存，未命中才远程拉取并写入 |
| **反向代理** | 不是导出 API 文档，而是实际代理请求到真实后端 |
| **热重载** | 路径启用/禁用、端点重载均无需重启进程 |
