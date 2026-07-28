# MCP Proxy Code Flow

## Overview

这份文档用来帮助快速理解项目的主流程、运行时关系，以及核心自定义对象的职责和字段含义。

阅读顺序建议：

1. 先看“启动流程”
2. 再看“运行时调用链”
3. 最后看“核心对象说明”

## 启动流程

主入口在 `cmd/muti-mcp/main.go`。

### 1. 启动阶段

1. `config.LoadMutiConfig()`
   - 读取全局配置和数据库配置
   - 初始化多 endpoint 模式下的基础配置

2. `logger.InitLogger(&mutiConfig.Logging)`
   - 初始化日志

3. `mutiConfig.CovertToConfig()`
   - 从数据库 `endpoints` 表读取所有 endpoint
   - 只把 `enabled = true` 的 endpoint 转成运行时 `[]*config.Config`

4. 初始化共享对象
   - `reg := registry.New()`
   - `controller := newEndpointRuntimeController(mutiConfig, reg)`

5. 遍历每个 endpoint 配置
   - `controller.startEndpointConfig(cfg)`
   - 为每个 endpoint 创建一个独立的 `fx.App`

6. 启动 Dashboard HTTP 服务
   - 注册 `Endpoints API`
   - 注册 `Paths API`
   - 注册 `/mcp/servers`
   - 注册静态页面 `/mcp/`

7. 等待退出信号
   - 收到 `SIGINT/SIGTERM` 后先关 Dashboard
   - 再遍历 `registry` 里的所有 `fx.App` 执行 `Stop`

### 2. 单个 endpoint 如何启动

运行时由 `endpointRuntimeController` 管理。

流程：

1. `createEndpointApp(cfg, reg)`
   - 调 `fx.New(...)`
   - 注入 `parser.Module`
   - 注入 `server.Module`
   - 注入 `requester.Module`
   - 注入当前 endpoint 的 `*config.Config`

2. FX `OnStart`
   - 创建 `appCtx`
   - 把 `Server + Config + App` 注册进 `ServerRegistry`
   - 调 `srv.Start(appCtx)` 启动具体服务

3. FX `OnStop`
   - `cancel()` 结束 `appCtx`
   - 从 `ServerRegistry` 中移除当前 endpoint

4. `startFXApp(app, name)`
   - 显式执行 `app.Start(...)`
   - 后台等待 `app.Done()`

## 运行时调用链

### 1. `/mcp/servers`

作用：返回当前正在运行的 endpoint/server 及其 tools。

调用链：

1. Dashboard 收到 `/mcp/servers`
2. `reg.List()` 取出当前运行中的所有 `Entry`
3. 对每个 `Entry`：
   - `e.Server.Info()`
   - `info.Tools = e.Server.ListTools()`
4. 聚合成 JSON 返回

注意：

- 这里读的是 **内存里的运行态 registry**
- 不是直接查数据库

### 2. Endpoints API

文件：`internal/web/endpoints.go`

#### `GET /mcp/api/endpoints`

- 查询 `endpoints` 表
- 返回所有 endpoint 配置

#### `POST /mcp/api/endpoints`

- 写入数据库
- 如果 `enabled = true`，调用 `Runtime.SetEndpointEnabled(..., true)`
- 也就是保存后直接尝试启动新的 FX 应用

#### `PUT /mcp/api/endpoints/{name}`

- 只更新数据库
- 不自动重载运行中的 FX 应用

#### `PUT /mcp/api/endpoints/{name}/enabled`

- 更新 endpoint 的 `enabled`
- 如果启用：
  - 读取数据库最新配置
  - 创建并启动 FX 应用
- 如果禁用：
  - 停掉对应 FX 应用
  - 从 registry 移除

#### `POST /mcp/api/endpoints/{name}/reload`

- 先删 `swagger_docs` 中该 endpoint 的缓存
- 再停止旧 FX 应用
- 再从数据库读取最新 endpoint 配置
- 重新创建并启动 FX 应用

这是真正意义上的“删除运行实例 + 重新拉起 + 重新拉取 swagger”

#### `DELETE /mcp/api/endpoints/{name}`

- 先停掉对应 FX 应用
- 再删数据库里的 endpoint 记录

### 3. Paths API

文件：`internal/web/paths.go`

作用：控制单个 tool/path 的启用状态，不影响整个 endpoint。

#### `GET /mcp/api/paths`

- 查询 `swagger_paths` 表

#### `PUT /mcp/api/paths`

- 更新某个 `service_name + path` 的 `enabled`
- 然后通过 `registry.FindByService(serviceName)`
- 调 `Server.ReloadToolsFromDB()`

注意：

- 这是 **path 级重载**
- 不是 endpoint 级的 FX 应用重建

## Parser 到 Request 的链路

### 1. Parser 初始化

文件：`internal/parser/parser.go`

`SwaggerParser.Init(conf)` 的流程：

1. 先查 `swagger_docs`
2. 如果数据库里有缓存：
   - 直接用缓存内容
3. 如果没有：
   - 走远程拉取 swagger
   - 成功后回写 `swagger_docs`

### 2. 生成路由配置

`processOperations()` 会遍历 OpenAPI 的每个 `path + method`：

1. 跳过不需要的 path，例如 `/actuator`
2. 调 `createRouteConfig(path, method, operation)`
3. 生成 `requester.RouteConfig`
4. 调 `generateTool(routeConfig)` 生成 MCP Tool
5. 存到 `routeTools`

### 3. Server 注册 tools

文件：`internal/server/server.go`

`setupTools()` 的流程：

1. `parser.Init(config)`
2. `parser.GetRouteTools()`
3. 查询 `swagger_paths`
4. 只注册启用状态的 path
5. 为每个 route 构造 `requester.BuildRouteExecutor(...)`
6. `mcp.AddTool(...)`

### 4. Requester 真实发请求

文件：`internal/requester/http_builder.go`

构建请求 URL 的优先级：

1. 如果 `serviceCfg.GatewayURL` 有值：
   - 用 `GatewayURL + path`
2. 否则：
   - 用 `BaseURL + path`

也就是说，`RequestURL` 现在表示真正用于请求下游的地址。

## 核心对象说明

下面只写项目里最关键、最常读到的自定义对象。

### 1. `config.Config`

文件：`internal/config/config.go`

单个运行中 endpoint 的完整运行时配置。

字段：

- `Server`
  - 当前 MCP 子服务自己的监听配置
  - 包括 `Host`、`Port`、`Timeout`、`Mode`
  - 以及对外展示的 `Name`、`Version`

- `Logging`
  - 日志级别、格式、颜色、输出位置等

- `EndpointConfig`
  - 下游业务服务配置
  - 决定请求打到哪里、怎么鉴权、swagger 从哪里拉

### 2. `config.EndpointConfig`

文件：`internal/config/config.go`

单个 endpoint 的下游服务配置。

字段：

- `Name`
  - endpoint 名称
  - 也是 registry、DB 缓存、前端列表里的主标识

- `Version`
  - endpoint 版本

- `DocPath`
  - swagger/OpenAPI 文档地址

- `BaseURL`
  - 默认下游请求基地址

- `GatewayURL`
  - 优先请求基地址
  - 有值时优先于 `BaseURL`

- `AuthType`
  - 鉴权类型：`none/basic/bearer/api_key/oauth2`

- `AuthConfig`
  - 鉴权所需键值
  - 例如 API Key 用的 `header`、`key`

- `Headers`
  - 所有请求共享的默认 header

### 3. `config.MutiConfig`

文件：`internal/config/muti_config.go`

多 endpoint 模式的全局配置。

字段：

- `Server`
  - Dashboard 主服务配置

- `Logging`
  - 全局日志配置

- `EndpointConfig`
  - YAML 中的 endpoint 列表结构
  - 目前运行时主要还是从数据库读取

- `DB`
  - 数据库连接配置

重要方法：

- `ToInstanceConfigs()`
  - 从 `endpoints` 表批量读取并转换成运行时配置

- `LoadRuntimeConfigByName(name)`
  - 按 endpoint 名读取单条 DB 配置
  - 供启用/重载时重新建 app 使用

### 4. `web.Endpoint`

文件：`internal/web/models.go`

数据库中的 endpoint 记录模型。

字段：

- `Name`
  - 主键

- `Enabled`
  - endpoint 是否启用
  - `false` 时不会在启动时拉起，也可在运行时停掉

- `Version`
  - endpoint 版本

- `Mode`
  - 服务模式：`http/sse/stdio`

- `Port`
  - 该 endpoint 对应 MCP 服务监听端口

- `Host`
  - 监听地址

- `Timeout`
  - 超时配置

- `BaseURL`
  - 默认请求基址

- `GatewayURL`
  - 优先请求基址

- `DocPath`
  - swagger 地址

- `AuthType`
  - 鉴权类型

- `AuthConfig`
  - 鉴权参数 JSON

- `Headers`
  - 默认头 JSON

- `CreatedAt` / `UpdatedAt`
  - 时间戳

### 5. `endpointRuntimeController`

文件：`cmd/muti-mcp/main.go`

这个对象是 endpoint 级运行时生命周期控制器。

职责：

- 启动单个 endpoint
- 停止单个 endpoint
- 重载单个 endpoint
- 启用/禁用单个 endpoint
- 删除 endpoint 时同步停掉运行实例

字段：

- `mutiCfg`
  - 全局配置入口
  - 用来按 name 重新从数据库读取最新 endpoint 配置

- `reg`
  - 运行时 registry
  - 用来查当前实例、移除旧实例、维护当前运行态

核心方法：

- `startEndpointConfig(cfg)`
  - 直接按给定配置创建并启动

- `startEndpointByName(name)`
  - 先从 DB 读最新配置，再启动

- `stopEndpoint(ctx, name)`
  - 从 registry 移除并停止旧 `fx.App`

- `ReloadEndpoint(ctx, name)`
  - 停止旧实例
  - 再按 DB 最新配置重新创建

- `SetEndpointEnabled(ctx, name, enabled)`
  - 启用时启动
  - 禁用时停止

- `DeleteEndpoint(ctx, name)`
  - 删除 endpoint 前先停实例

### 6. `registry.Entry`

文件：`internal/registry/registry.go`

表示一个运行中的 endpoint 条目。

字段：

- `Server`
  - 当前 endpoint 的 `*server.Server`

- `Config`
  - 当前 endpoint 的运行时配置

- `App`
  - 当前 endpoint 对应的 `*fx.App`

### 7. `registry.ServerRegistry`

文件：`internal/registry/registry.go`

进程内运行时注册表。

职责：

- 保存当前所有运行中的 endpoint
- 给 `/mcp/servers` 提供数据源
- 给 `PathsAPI` 和 `endpointRuntimeController` 提供查找能力

字段：

- `mu`
  - 读写锁

- `entries`
  - 当前运行中的 `Entry` 列表

核心方法：

- `AddOrReplace(...)`
  - 新增或替换同名 endpoint

- `List()`
  - 返回当前 registry 快照

- `FindByService(name)`
  - 按 endpoint 名查找

- `RemoveByService(name)`
  - 删除并返回旧条目

### 8. `server.Server`

文件：`internal/server/server.go`

单个 endpoint 对应的 MCP server 实例。

主要字段：

- `config`
  - 当前 endpoint 的运行时配置

- `parser`
  - swagger 解析器

- `mcp`
  - MCP 服务实例

- `requester`
  - 下游 HTTP 请求执行器

- `auth`
  - OAuth 服务

- `handler`
  - HTTP 包装 handler

- `tool`
  - MCP tool handler

- `httpSrv`
  - 当前 HTTP/SSE server 引用

核心方法：

- `Info()`
  - 返回 server 元信息

- `ListTools()`
  - 返回前端展示用的 tools 快照

- `Start(ctx)`
  - 根据 mode 启动 HTTP/SSE/STDIO

- `ReloadToolsFromDB()`
  - 重新按数据库 path 状态构建 tools

### 9. `server.ServerInfo`

文件：`internal/server/server.go`

前端 `/mcp/servers` 看到的 server 元信息结构。

字段：

- `ServerName` / `ServerVersion`
  - MCP 服务名和版本

- `Host` / `Port` / `Mode`
  - 当前监听信息

- `EndpointName` / `EndpointVer`
  - 对应 endpoint 的名称与版本

- `BaseURL`
  - 基础请求地址

- `GatewayURL`
  - 网关请求地址

- `DocPath`
  - swagger 地址

- `Tools`
  - 当前 tool 快照

### 10. `server.ToolInfo`

文件：`internal/server/server.go`

前端 tool 卡片的数据来源。

字段：

- `Name`
  - tool 名

- `Description`
  - tool 描述

- `Method`
  - HTTP 方法

- `Path`
  - 接口路径

- `FullURL`
  - `BaseURL + Path`

- `GatewayURL`
  - `GatewayURL + Path`

- `RouteDescription`
  - 路由说明

- `Headers`
  - 请求头展示

- `Parameters`
  - 其他参数展示

- `QueryParams`
  - GET query 参数列表

- `BodyFields`
  - 请求体字段表

- `FormFields`
  - 表单字段

- `FileUpload`
  - 文件上传配置

- `HasRequestBody`
  - 是否需要请求体

- `Enabled`
  - 该 path/tool 是否启用

### 11. `requester.RouteConfig`

文件：`internal/requester/types.go`

单条接口路由的请求配置。

字段：

- `Path`
  - 路由路径

- `Method`
  - 请求方法

- `Description`
  - 路由说明

- `Headers`
  - 路由级 header

- `Parameters`
  - 参数 map

- `MethodConfig`
  - 方法相关的附加配置

### 12. `requester.MethodConfig`

文件：`internal/requester/types.go`

按 HTTP 方法补充的配置。

字段：

- `QueryParams`
  - query 参数元信息

- `BodyFields`
  - 请求体字段元信息

- `FormFields`
  - multipart form 字段

- `FileUpload`
  - 文件上传信息

### 13. `requester.QueryParamInfo`

文件：`internal/requester/types.go`

字段：

- `Name`
  - 参数名

- `Description`
  - 参数说明

### 14. `requester.BodyFieldInfo`

文件：`internal/requester/types.go`

字段：

- `Name`
  - 字段名，嵌套对象会带路径

- `Type`
  - 字段类型

- `Required`
  - 是否必填

- `Description`
  - 字段说明

## 前端页面逻辑

主页面在 `internal/web/mcp/index.html`，是一个单文件内联 Vue 页面。

关键点：

- `loadAll()`
  - 同时拉 `/mcp/servers` 和 `/mcp/api/endpoints`

- 左侧 `Endpoints`
  - 管理数据库里的 endpoint 配置
  - 负责新建、编辑、删除、启用/禁用、重载

- 右侧 `Servers`
  - 展示 registry 中当前真正运行中的 server
  - 如果 endpoint 被禁用，右侧就不会出现

- `toolGatewayURL(srv, tool)`
  - 生成前端显示的 `RequestURL`
  - 逻辑与真实请求路径保持一致

## 目前建议关注的文件

如果要继续精简代码，优先看这些文件：

- `cmd/muti-mcp/main.go`
- `internal/config/muti_config.go`
- `internal/registry/registry.go`
- `internal/web/endpoints.go`
- `internal/server/server.go`
- `internal/parser/parser.go`
- `internal/requester/http_builder.go`

## 可以进一步精简的方向

如果后面要继续收代码，比较值得考虑的是：

1. 把 `endpointRuntimeController` 从 `main.go` 移到单独文件
2. 把 endpoint 启停/重载相关的 API 和 runtime 控制逻辑再分层
3. 把 `internal/web/mcp/index.html` 里 endpoint 操作相关 methods 抽成更小的方法组
4. 把 parser 里 swagger 同步、过滤、生成 tool 的逻辑再拆开
