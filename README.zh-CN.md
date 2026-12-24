# MCP Proxy

[![Indexed on TensorBlock MCP Index](https://mcp-index.tensorblock.co/v1/servers/github-itmaaa-mcp-proxy-07b49a45/badge.svg)](https://www.tensorblock.co/mcp/servers/github-itmaaa-mcp-proxy-07b49a45)

[English](README.md) | 简体中文

MCP Proxy 可以将 OpenAPI/Swagger 接口转换为可直接调用的 MCP 工具。它会加载上游
API 文档、生成 MCP 工具定义，并为每个已配置的端点启动独立的 MCP 服务。同时提供
Dashboard，用于管理端点、工具可见性、请求与响应示例、运行状态及监控指标。

## Dashboard

![MCP Proxy Dashboard](docs/assets/dashboard.png)

## 演示

导入 OpenAPI 文档、启用生成的工具，并通过 MCP 完成调用：

![从 OpenAPI 到 MCP 工具调用](docs/assets/dashboard-demo.gif)

## 功能特性

- 从 OpenAPI 3 和 Swagger 2 文档生成 MCP 工具。
- 支持 HTTP、SSE 和 STDIO 运行模式。
- 通过内置 Dashboard 管理上游端点。
- 无需修改上游文档即可启用或禁用单个 Swagger 路径。
- 展示可复制的工具调用请求示例和响应示例。
- 请求上游前校验必填的路径、查询、请求头、表单和请求体参数。
- 支持 `none`、`basic`、`bearer` 和 `api_key` 上游认证方式。
- 支持使用 Dashboard 管理密钥保护写操作。
- 支持使用应用客户端 JWT 保护 MCP 服务。
- 提供上游请求耗时和状态码分类的 Prometheus 指标。
- 使用 MySQL 存储端点、Swagger 文档缓存和路径开关。

## 环境要求

- Go 1.24.1 或更高版本

## 快速开始

1. 在项目根目录执行自带的 SQL 文件初始化全新数据库。该命令只需执行一次；如果
   使用已经初始化的数据库，请跳过此步骤：

   ```bash
   mysql -u root -p -e "source docs/endpoints.sql"
   ```

   该脚本会创建 `mcp_proxy` 数据库、所需数据表以及本地演示使用的
   `test-params` 端点。

2. 在 `config.yaml` 中配置 MySQL 连接：

   ```yaml
   db:
     driver: "mysql"
     host: "127.0.0.1"
     port: 3306
     user: "root"
     password: ""
     database: "mcp_proxy"
     params: "parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci"
   ```

3. 在单独的终端中启动项目自带的模拟上游服务：

   ```bash
   go run ./test_tools/mock_upstream
   ```

   模拟 API 监听 `http://127.0.0.1:18900`，OpenAPI 文档地址为
   `http://127.0.0.1:18900/openapi.json`。

4. 启动 MCP Proxy：

   ```bash
   go run ./cmd --config config.yaml
   ```

5. 打开 Dashboard：

   ```text
   http://localhost:18081/mcp/
   ```

6. 在 Dashboard 中选择 `test-params`。该端点已由第 1 步的 SQL 脚本创建。如果
   跳过了数据库初始化且该端点不存在，请点击 **New** 并填写以下内容：

   ```json
   {
     "name": "test-params",
     "enabled": true,
     "version": "1.0.0",
     "mode": "http",
     "host": "0.0.0.0",
     "port": 18993,
     "timeout": "30s",
     "base_url": "http://127.0.0.1:18900",
     "gateway_url": "http://127.0.0.1:18900",
     "doc_path": "/openapi.json",
     "auth_type": "none",
     "auth_config": {},
     "headers": {}
   }
   ```

7. 在 Dashboard 中打开 `test-params`，启用 `/ping` 或其他需要暴露的路径。上游
   新增路径默认处于禁用状态。

8. 使用 MCP 客户端连接：

   ```text
   http://127.0.0.1:18993/mcp/
   ```

   生成的工具会调用本地模拟上游，并返回上游实际收到的请求信息。无需外部 API
   即可测试从 OpenAPI 文档解析到 MCP 工具调用的完整流程。

## 运行结构

进程会提供两类 HTTP 服务：

- Dashboard 服务：默认监听 `0.0.0.0:18081`
- 端点 MCP 服务：数据库中每个已启用的端点对应一个服务

Dashboard 服务提供以下路径：

- `/mcp/`：内置 Dashboard
- `/mcp/servers`：汇总当前运行的 MCP 服务及工具信息
- `/mcp/api/endpoints`：端点管理 API
- `/mcp/api/tools`：路径级别的启用和禁用 API
- `/mcp/api/docs`：Dashboard API 的 Swagger UI
- `/mcp/api/openapi.yaml`：Dashboard 的 OpenAPI 文档
- `/metrics`：Prometheus 监控指标

端点 MCP 服务根据配置的传输模式，在各自端口上提供自动生成的 MCP 工具。

## 配置

`config.yaml` 包含进程级配置：

```yaml
server:
  name: "MCP Proxy"
  version: "1.0.0"

logging:
  level: "info"
  format: "json"
  color: true
  disable_stacktrace: false
  output_path: "logs/mcp-proxy.log"
  append_to_file: true
  disable_console: false

app_auth:
  enabled: false
  jwt_secret: "test-secret-key-for-development-use-32bytes-minimum"
  token_expiry: "24h"

dashboard:
  admin_key: ""
```

### Dashboard 管理密钥

当 `dashboard.admin_key` 为空时，允许执行 Dashboard 写操作。设置后，
`/mcp/api/*` 下的非 GET 请求必须携带：

```text
X-Admin-Key: <admin_key>
```

执行需要写权限的操作时，Dashboard 会提示输入该密钥。

### 上游认证

每个端点都可以配置请求转发到上游 API 时使用的认证方式：

- `none`：不添加认证请求头
- `basic`：使用 `auth_config.username` 和 `auth_config.password`
- `bearer`：发送 `Authorization: Bearer <token>`
- `api_key`：将 `auth_config.key` 放入 `auth_config.header` 指定的请求头

示例：

```json
{
  "auth_type": "bearer",
  "auth_config": {
    "token": "upstream-token"
  }
}
```

### 应用客户端认证

启用 `app_auth.enabled` 后，可以使用应用客户端 JWT 保护 MCP 服务。应用客户端通过
`/mcp/api/app-clients` 管理，令牌通过 `/auth/token` 签发。

Dashboard API 文档 `/mcp/api/docs` 中包含应用客户端的数据结构和认证接口。

## 工具生成规则

MCP Proxy 会为每个已启用的 Swagger/OpenAPI 路径生成以下 HTTP 方法对应的工具：

- `GET`
- `POST`
- `PUT`
- `DELETE`
- `PATCH`

工具名称使用以下格式：

```text
<method>_<path>
```

例如，`GET /v1/items/{id}` 会生成：

```text
get_v1_items_id
```

请求参数遵循以下规则：

- 路径、查询和请求头参数位于顶层。
- JSON 请求体必须放在顶层 `body` 字段中。
- Multipart 表单字段保持扁平结构。
- 调用上游服务前会校验所有必填参数。

JSON 请求体调用示例：

```json
{
  "id": "item-1",
  "trace_id": "abc",
  "body": {
    "name": "demo"
  }
}
```

## 监控指标

Prometheus 指标地址：

```text
GET /metrics
```

自定义上游请求指标包括：

- `mcp_proxy_upstream_requests_total`
- `mcp_proxy_upstream_request_duration_seconds`

为避免标签基数无限增长，指标仅使用以下标签：

- `endpoint`
- `method`
- `path`
- `status_class`

同时默认启用 Go 运行时和进程指标。

## 开发

运行测试：

```bash
go test ./...
```

指定配置文件运行：

```bash
go run ./cmd --config config.yaml
```

查看版本信息：

```bash
go run ./cmd --version
```

## 说明

- 首次成功获取 Swagger 文档后，会将其缓存到 MySQL。
- 在 Dashboard 中执行重新加载会清除 Swagger 文档缓存并重启对应端点。
- 上游新增的路径会写入 `swagger_paths`，默认处于禁用状态。
- 同步时会从 `swagger_paths` 中删除上游已移除的路径。
- Spring Actuator 路径不会生成 MCP 工具。
