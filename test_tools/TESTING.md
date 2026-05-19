# mcp-proxy 功能测试记录

这是一份**手工执行过的功能测试清单**——记录已经覆盖了什么、怎么覆盖的、配套
有哪些可重用资产，以及哪些功能**还没测过**。后续模型/工程师可以照这份文档做
回归或继续补测，不用从 0 开始重造测试数据。

> 所有命令默认在 PowerShell 7+ 下运行，相关脚本以 PowerShell 为主。`curl` 用的是
> `curl.exe`（Windows 自带），不是 PowerShell 的 `curl` alias。

---

## 1. 测试基础设施

### 1.1 mock_upstream（核心，最常用）

`test_tools/mock_upstream/main.go` —— 一个本地 OpenAPI 3.0 上游 mock 服务，
监听端口 `18900`，对几乎所有端点用 `dumpRequest` 把收到的请求**完整 echo 回来**
（method / path / raw_query / headers / body），用来断言"proxy 实际发了什么
上游请求"。

启动：

```bash
cd test_tools/mock_upstream && go run .
# 监听 0.0.0.0:18900，OpenAPI spec 在 /openapi.json
```

它内置的 endpoints 覆盖了所有参数维度：

| Endpoint | 用途 |
|---|---|
| `GET /ping` | 简单健康检查 |
| `GET /users/{id}?detail=` | 1 path + optional query |
| `GET /params/{simple}/{compound}` | 2 path 参数（特殊字符测试） |
| `GET /search?q&limit&enabled&ids&tag` | 多类型 + array query |
| `GET /header-test` | `in:header` 参数 |
| `GET /secret` | 上游 API Key 校验（X-API-Key=secret123） |
| `POST /echo` | scalar body |
| `POST /body-nested` | 含 `$ref` 的 nested body |
| `POST /full/{uid}/items/{kind}?confirm=` | path+query+header+body 全集 |
| `POST /enum-default` | enum + default 字段 |
| `GET /optional` | 必填/选填混合 |

### 1.2 port_squatter

`test_tools/port_squatter/main.go` —— 用一行 Go 代码占住指定端口直到
`Ctrl+C`，模拟"端口被外部进程占用"场景。

```bash
go run ./test_tools/port_squatter 18889
# 占用 18889 端口直到收到 SIGINT
```

用于 Bug-5 第二层修复（`probePortAvailable` 预连）的回归。

### 1.3 mcp_call.ps1

`test_tools/mcp_call.ps1` —— PowerShell 函数 `Invoke-McpToolCall`，封装 MCP
HTTP 协议的三步走（`initialize` → `notifications/initialized` → `tools/call`），
拿到上游响应。

### 1.4 run_matrix.ps1

`test_tools/run_matrix.ps1` —— 参数传递矩阵 driver。inline 了
`Invoke-McpToolCall`（避免 dot-source 跨进程参数丢失），按 16 个 case 顺序调
`http://127.0.0.1:18993/mcp/`（test-params endpoint），把每个 tool/call 的
status + body 输出。

直接跑：

```powershell
pwsh -File test_tools/run_matrix.ps1
```

### 1.5 verify_body.ps1

`test_tools/verify_body.ps1` —— 同样套路，但只跑 `tools/list`（dump 全部
inputSchema）和指定的 `post_echo` 验证 case，专门用来确认"包/不包 body 时
proxy 行为差异"。

---

## 2. 已测覆盖

### 2.1 Endpoint CRUD（含 Bug-1 / Bug-2 / Bug-4）

**测什么**：dashboard `/mcp/api/endpoints` POST/PUT/DELETE 的正常流程 +
关联清理。

**怎么测**：

```bash
# 创建
curl -X POST http://127.0.0.1:8080/mcp/api/endpoints \
  -H "Content-Type: application/json" \
  -d @test_tools/payload_ok.json

# 改：payload_no_port.json 等
# 删：DELETE /mcp/api/endpoints/{name}
```

**Bug 修复**（已完成）：

- **Bug-1**：删除 endpoint 时，关联的 swagger_paths / swagger_docs 行不会自动
  清理 → 修复后 DELETE 同时清理
- **Bug-2**：Swagger 解析失败时返回 500（应当 400）+ 错误信息暴露内部细节
  → 修复后区分用户错误 / 服务错误
- **Bug-4**：JWT token 过期返回 500（应当 401）→ 修复后正确 401

### 2.2 端口唯一性 / 启动失败（Bug-5）

**测什么**：Bug-5 两层修复：

1. **应用层**（`checkPortUnique`）：DB 中已有同端口 enabled endpoint 时拒绝
2. **TOCTOU**（`probePortAvailable`）：端口被外部进程占住时也拒绝（不让
   `fx.App` 启动后才发现）

**怎么测**：

```bash
# A. 先创建一个占 18889 的 endpoint
curl ... -d @test_tools/payload_phase1.json

# B. 再创建另一个 name 不同但 port=18889 → 应当 400 + "port already in use"
curl ... -d @test_tools/payload_conflict.json

# C. 真实 squatter：另一进程占 18889
go run ./test_tools/port_squatter 18889 &
# 然后创建一个 port=18889 的 endpoint → 应当 400 + probe 失败提示

# D. PUT 自己保持原端口不变 → 允许（不会被自检拦截）
curl -X PUT ... -d @test_tools/payload_put_same_port.json

# E. PUT 改成另一个被别人占的 port → 拒绝
curl -X PUT ... -d @test_tools/payload_put_conflict_port.json
```

**结果**：所有 5 个子场景已通过。

### 2.3 入站 JWT 认证（client → mcp-proxy）

**测什么**：dashboard 受 JWT 保护，调用要带 `Authorization: Bearer <token>`。

**怎么测**：

```bash
# 1. 创建一个 app client，拿到 client_id + secret_key
curl -X POST http://127.0.0.1:8080/mcp/api/app-clients \
  -d @test_tools/payload_appclient.json
# 响应里有 client_id 和 secret_key

# 2. 用 secret_key 换 access token
curl -X POST http://127.0.0.1:8080/mcp/api/app-clients/{id}/token

# 3. 用 token 调 dashboard
curl http://127.0.0.1:8080/mcp/api/endpoints \
  -H "Authorization: Bearer <token>"
```

**已覆盖的子场景**：

| 子场景 | 期望 | 结果 |
|---|---|---|
| 没带 Authorization | 401 | ✅ |
| 带错的 token | 401 | ✅ |
| 带过期的 token | 401（不是 500，Bug-4 修过） | ✅ |
| 正确 token | 200 | ✅ |

`test_tools/sample_app_jwt.txt` 是一份样例 token（exp ~ 2026-09-04），到期前可
直接复用。

### 2.4 出站认证（mcp-proxy → upstream）

**测什么**：proxy 调上游 HTTP API 时按 endpoint 配置注入 auth。

**支持的 auth_type**：

| auth_type | auth_config | 实测 payload |
|---|---|---|
| `none` | — | `payload_param_endpoint.json` |
| `api_key` | `{header, key}` 或 `{query, key}` | `payload_auth_apikey.json` |
| `basic` | `{username, password}` | `payload_auth_basic_no_pwd.json`（password 留空场景） |
| `bearer` | `{token}` | （需补 payload，已通过手工 curl 验证） |

**子场景**（已覆盖）：

- API Key 注入到 header → mock_upstream `/secret` 端点 200
- API Key 错误 → 上游 401，proxy 透传
- Basic 缺 password → 仍能正确组装（`base64(user:)` 形式）

`payload_auth_wrong_key.json` 用来测错误 key 透传。

### 2.5 Swagger 解析 → MCP tool 生成

**测什么**：parser 阶段把 OpenAPI 翻成 MCP tool 的正确性。

**怎么测**：手工 dump `/mcp/servers` 接口，对照 mock_upstream 的 spec 看：

```bash
curl http://127.0.0.1:8080/mcp/servers > test_tools/sample_dashboard_test_params.json
```

`sample_dashboard_test_params.json`（仓库已有）就是这次 dump 的截取，包含
test-params endpoint 的所有 11 个 tool 元信息。

`sample_dashboard_all_servers.json` 是同接口在多 endpoint 场景下的全量 dump
样例，可以用来对照 endpoint 列表 / tool 命名规则。

**已验证的解析特性**：

- `$ref` 展开（`User` schema → `user.name` / `user.age` / `user.tags` 子字段）
- 数组 query 的 `items.type` 透传到 inputSchema
- multipart 识别（`file_upload.field_name` + `form_fields`）
- enum 值列表透传
- required 标记（path / query / header / body 各自分类）
- in:header 参数从 OpenAPI 拍到 `HeaderParams`，工具描述里能看到

### 2.6 参数传递矩阵（P1–P7 的根治）⭐ 最重要的部分

**测什么**：tool/call 阶段 args → 上游 HTTP 请求的字段路由。

**16 个 case**（在 `run_matrix.ps1` 的 `$cases` 里逐个跑）：

| Case | Tool | Args 文件 | 验证点 |
|---|---|---|---|
| B01 | `get_users_id` | `args_b01_users.json` | 1 path 参数 |
| B02 | `get_params_simple_compound` | `args_b02_params.json` | 2 path 参数顺序 |
| B03 | 同上 | `args_b03_params_special.json` | path 特殊字符（空格 / `/` / UTF-8）自动 encode |
| B04 | `get_users_id` | `args_b04_users_detail.json` | path + 可选 query 共存 |
| B05 | `get_search` | `args_b05_search_basic.json` | string/int/bool query 类型保留 |
| B06 | 同上 | `args_b06_search_utf8.json` | UTF-8 + `&` 字符 query |
| B07 | 同上 | `args_b07_search_array.json` | array query 用 `form+explode` 多次出现 |
| B08 | `get_header-test` | `args_b08_header.json` | `in:header` 参数注入到 request header（不是 query） |
| B09 | `post_echo` | `args_b09_echo_wrapped.json` | POST body scalar，需裹 `body` |
| B10 | `post_body-nested` | `args_b10_nested.json` | POST body 嵌套 `$ref` |
| B11 | `post_full_uid_items_kind` | `args_b11_full.json` | path+query+header+body 全集 |
| B12 | `get_optional` | `args_b12_optional_only_required.json` | 可选缺失，必填提供 → 通过 |
| B13 | `get_optional` | `args_b13_optional_missing_required.json` | 必填缺失 → P7 拦截 |
| B14 | `post_echo` | `args_b14_echo_types.json` | body 内类型保持（int/bool/array） |
| B15 | `post_enum-default` | `args_b15_enum.json` | enum 非默认值传递 |
| B16 | `get_search` | `args_b16_search_get_no_body.json` | GET 不该有 body |

> **注意**：`args_b09_echo.json` 是早期"扁平 body" 的反面教材，故意保留用于
> 验证错误调用形态；正确用法走 `args_b09_echo_wrapped.json`。详见
> `docs/tool-call-guide.md` §4.1。

**修过的参数 bug**（已 commit）：

- **P1** `260aaa8` —— path 参数被同时塞进 query string
- **P2** 同 commit —— path 特殊字符没 URL-encode
- **P3-builder/parser** `260aaa8` + `574ca7b` —— 数组没用 typed option，序列化成 `[1 2 3]` 字面量
- **P4** `b8782d2` —— `in:header` 被当 query 处理
- **P5** —— 假阳性，根因是测试 args 平铺了 body（参考 `args_b09_echo.json`）
- **P6** —— POST/PUT/PATCH 不支持 query 参数
- **P7** `72d49a5` —— 没有 required 校验

回归这些 bug 再次出现的最快方式：直接重跑 `run_matrix.ps1`。

### 2.7 上游 HTTP 客户端（transport 调优 + 故障态）

**配置入口**：`config.InstanceConfig.Server.Timeout`（"30s" / "3s" 这类
duration 字符串）→ `resolveClientTimeout` 解析 → `*http.Client.Timeout`。
空值 / 解析失败 / 非正值都退回到 `defaultRequestTimeout = 30s`，不会让
requester 起不来。

**Transport 调优值**（`requester/requester.go::newTunedTransport`）：

| 参数 | 默认 | 含义 |
|---|---|---|
| `MaxIdleConns` | 100 | 全局空闲连接上限 |
| `MaxIdleConnsPerHost` | 20 | 单 host 空闲连接（默认 2，远不够代理用） |
| `MaxConnsPerHost` | 50 | 单 host 总连接 |
| `IdleConnTimeout` | 90s | 空闲连接保留时长 |
| `DialTimeout` | 5s | TCP 握手 |
| `TLSHandshakeTimeout` | 5s | TLS 握手 |
| `ResponseHeaderTimeout` | 10s | 等响应头 |
| `ExpectContinueTimeout` | 1s | 100-Continue |
| `ForceAttemptHTTP2` | true | 上游支持就用 H2 |

**响应 body 日志摘要**：超过 `defaultLogBodyByteThreshold = 4KB` 的响应只
记 `body_size` + 前 256 字节 + `<truncated>` 标记，避免 OCR / 列表查询的
大 JSON 把 zap 日志拖慢。

**已覆盖的故障态**（`TestHTTPRequester_UpstreamFailureModes`）：

| 子用例 | 验证点 |
|---|---|
| `connection refused returns error not panic` | dial 阶段就 refused → `request failed` 错误 |
| `upstream 5xx is passed through with body and headers` | 5xx 不是 transport 错误，body/header 完整透传 |
| `non-json response body is preserved verbatim` | 上游返回 text/plain / HTML 时 proxy 不解析、原样转发 |
| `slow upstream is interrupted by client total timeout` | 上游卡 500ms / client 100ms → 100ms 内快速失败 |
| `large response body is truncated in log summary` | 8KB body → log summary 加 truncated 标记 |
| `small response body is fully logged` | 9 字节 body → 完整记录 |

`TestResolveClientTimeout` 覆盖 timeout 字符串解析的 7 种输入。

### 2.8 body 自动包装 fallback（默认屏蔽）

**测什么**：`autoWrapBodyFields` 函数（`requester/builder.go`）的 5 类边界。

**怎么测**：`go test ./requester/...` 直接跑 `TestAutoWrapBodyFields`，覆盖：

| 子用例 | 验证点 |
|---|---|
| flat top-level body fields are auto-wrapped | 顶层平铺 body 字段被自动收进 `body` |
| explicit body object is preserved as-is | 已有 body object 不动 |
| missing body fields skip wrapping silently | 没字段可搬就不创建空 body |
| conflicting field names are routed by location precedence | path/body 同名 → 按 path |
| nested body structures are wrapped at top level | nested body 的 dot-notation 字段不影响顶层判断 |
| multipart uploads bypass fallback | multipart 工具完全不参与 |

> **当前 BuildRequest 入口对 autoWrapBodyFields 的调用是注释状态**——默认
> 不启用，proxy 严格按 inputSchema 处理参数。需要救援弱 LLM 的常见错误调用
> 时，去掉 `requester/builder.go::BuildRequest` 入口处对应那行的 `//` 即可。

---

## 3. 测试数据文件清单

### 3.1 args_*.json（参数矩阵 args，对应 §2.6）

```
args_b01_users.json
args_b02_params.json
args_b03_params_special.json
args_b04_users_detail.json
args_b05_search_basic.json
args_b06_search_utf8.json
args_b07_search_array.json
args_b08_header.json
args_b09_echo.json                        # 反面教材：扁平 body（不要直接照抄）
args_b09_echo_wrapped.json                # 正确写法
args_b10_nested.json
args_b11_full.json
args_b12_optional_only_required.json
args_b13_optional_missing_required.json
args_b14_echo_types.json
args_b15_enum.json
args_b16_search_get_no_body.json
args_no_params.json                       # tools/list 用：空 args
args_echo_out1.json                       # 临时调试
```

### 3.2 payload_*.json（dashboard 接口 payload）

```
payload_param_endpoint.json   # 创建 test-params endpoint（§2.6 矩阵的运行底座）
payload_auth_endpoint.json    # 出站认证测试 endpoint
payload_auth_apikey.json      # api_key auth_config 样例
payload_auth_basic_no_pwd.json
payload_auth_wrong_key.json   # 故意写错 key 的样例
payload_appclient.json        # 创建 app client (§2.3)

# Bug-5 端口冲突相关
payload_phase1.json           # 占住 18889 的基线
payload_ok.json               # 普通可创建
payload_no_port.json          # 不指定 port → 自动分配
payload_conflict.json         # 重复 port
payload_put_same_port.json
payload_put_conflict_port.json
```

### 3.3 sample_*.json / *.txt（参考样例）

```
sample_app_jwt.txt                    # 一个有效期到 2026-09 的样例 JWT，可直接复用
sample_dashboard_test_params.json     # /mcp/servers 输出 test-params 这个 endpoint 部分
sample_dashboard_all_servers.json     # /mcp/servers 多 endpoint 全量 dump 样例
```

---

## 4. 端到端运行指引

最常用的"从零跑参数矩阵"流程：

```powershell
# 0. 启动 mock_upstream（独立终端 1）
cd test_tools/mock_upstream
go run .
# → 0.0.0.0:18900

# 1. 启动 mcp-proxy（独立终端 2）
cd ../..
go run ./cmd

# 2. 创建 test-params endpoint（独立终端 3）
#    方式 A（推荐，首次部署 / clean DB）：docs/endpoints.sql 已经 seed 了
#    test-params 这一行，跑库初始化时会自动写入，跳过本步即可。
#    方式 B（运行中追加，不重启 proxy）：通过 dashboard API 动态创建。
$token = Get-Content test_tools/sample_app_jwt.txt
curl -X POST http://127.0.0.1:8080/mcp/api/endpoints `
  -H "Content-Type: application/json" `
  -H "Authorization: Bearer $token" `
  -d "@test_tools/payload_param_endpoint.json"

# 3. 跑矩阵
pwsh -File test_tools/run_matrix.ps1
# 或者只验 body：
pwsh -File test_tools/verify_body.ps1
```

跑完看终端输出每个 case 的 `TOOL_CALL_STATUS` + body，对照 `mock_upstream` 终端
输出（method/path/raw_query/headers/body 的 echo）。

---

## 5. 已知未覆盖的功能（Gap）

按优先级降序：

### 5.1 高优（可能有 bug 潜伏）

1. **SSE / STDIO 模式**：当前所有测试都基于 `mode: http`。SSE 的 EventStream
   分块、STDIO 的 stdin/stdout pipe 都没真实跑过 tools/call。
2. **真实 multipart 文件上传端到端**：mock_upstream **没有** multipart endpoint，
   `post_v1_item_get_item_info`（OCR 上传）类工具只是 schema 解析对了，没走
   过实际请求。`createMultipartBody` 里的 `multipart.File` 转换路径**完全没
   被覆盖**——上线前最好补一个 mock 上游 + e2e。
3. **Endpoint mode 切换 reload**：`http` → `sse` / `sse` → `stdio` 的运行时
   reload 没测过，`endpoint/lifecycle.go` 里 stop+start 顺序的稳定性需要验证。
4. **App client 完整生命周期**：创建 / 列表 / 失活 / 重生 secret_key / 删除
   的 dashboard API 只走过创建+发 token。
5. **Token expiry 配置**：`config.yaml` 里 `app_auth.token_expiry` 改成不同值
   后是否生效，没做端到端验证。

### 5.2 中优

6. **复杂 OpenAPI spec**：mock_upstream 用的是简单 spec。下面这些 OpenAPI
   特性都**没测**过：
   - `allOf` / `oneOf` / `anyOf` 组合 schema
   - circular `$ref`（A → B → A）
   - polymorphism (`discriminator`)
   - `additionalProperties: true`
   - `nullable: true`
   - 大于 ~100 endpoints 的 spec 解析性能
7. **Web UI 表单流程**：所有 dashboard 测试都直接打 JSON API。前端 React 的
   create/edit 表单提交校验、字段渲染没真的在浏览器跑过。
8. ~~**上游故障态**：超时（>timeout）/ 连接 refused / 5xx / 上游返回非 JSON
   时 proxy 表现都没系统测。~~ ✅ **已覆盖**——`requester/requester_test.go::
   TestHTTPRequester_UpstreamFailureModes` 6 个 case：连接 refused / 5xx 透传 /
   非 JSON 响应 verbatim / client 总超时快速失败 / 大 body 日志摘要 / 小
   body 完整记录。同时 `TestResolveClientTimeout` 覆盖 endpoint timeout 字符
   串解析的 fallback 路径。
9. **DB 故障**：MySQL 断开时 `applyAndPersist` 的失败路径、重连后行为没测。

### 5.3 低优

10. **MCP 协议边缘**：`tools/list` 分页（如果 spec 大）、`resources` /
    `prompts` 这些 mcp-proxy 还没实现的特性。
11. **Content-Type 协商**：上游返回 `text/xml` / `application/octet-stream` /
    二进制时 proxy 怎么打包成 MCP `tools/call` 结果。
12. **并发 tools/call**：单个 endpoint 大量并发时 session 管理、上游连接复用
    （`http.Transport` 默认参数）有没有瓶颈。
13. **Swagger doc 自动同步**（`parser/swagger_loader.go`）：拉远端 spec → 写
    `swagger_docs` 表 → reload 工具的链路只测了 happy path，spec 变更后增量
    update / 删除消失的工具没测。
14. **body fallback 启用后的端到端**：`autoWrapBodyFields` 单测充分但启用后
    跟 BuildRequest 联调没跑过——启用时建议手工跑一遍 `run_matrix.ps1` 同时
    把 args_b09_echo.json（扁平错例）也接进来验证救援。

---

## 6. 给后续做回归 / 补测的建议

1. **回归**：参数那块直接跑 `run_matrix.ps1`，是最快的健全检查；
   `go test ./...` 跑现有单测覆盖 builder/parser 边界。
2. **补测顺序**：先补 §5.1 4 项，因为那些是"基础但没真验过"的部分，最容易
   藏 bug；再处理 §5.2 的复杂 spec / 故障态。
3. **新增测试 case 时**：
   - args 文件统一放 `test_tools/args_*.json`，命名继续走 `b{NN}_<tool>` 系
     列或者新主题用 `args_<topic>_<NN>.json`
   - dashboard payload 走 `test_tools/payload_*.json`
   - 测试日志输出路径 `*.log` 已在 `.gitignore` 模式外（默认忽略）
4. **启用 body fallback 后**：把 `args_b09_echo.json`（错误格式）专门加一条
   case 跑通，verify Warn 日志 + 上游收到正确 body。
5. **如果发现新 bug**：参考前面 7 个修复 commit（`260aaa8` / `4b46f16` /
   `6d09b3e` / `574ca7b` / `b8782d2` / `72d49a5` / `4bff133`）的写法——一个
   bug 一个 commit，commit message 写清"什么场景 → 表现 → 根因 → 怎么修"。

---

## 7. 测试中沉淀下来的核心结论

放在最后是给后人看的：

- proxy 是**确定性的搬运工**，不会主动猜测/修正客户端 args 错误；唯一的
  例外是 `autoWrapBodyFields`（默认屏蔽，可启用救援）
- LLM 把参数传错最常见的两种形态是 ①body 字段平铺到顶层（不裹 body）
  ②字段名错猜（spec 叫 `id`，LLM 写成 `user_id`）
- 修这种问题的成本大头在**写好 OpenAPI spec 的 description / required / enum**，
  不在 proxy 这边
- 参数传递的核心契约见 `docs/tool-call-guide.md`，背景讨论见 `docs/ask.md`
