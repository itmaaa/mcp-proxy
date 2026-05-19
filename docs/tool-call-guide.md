# MCP 工具调用参数指南

本文档告诉你在调用 mcp-proxy 暴露出来的 tool 时，`arguments` 应该怎么组织。
所有示例都对应一个真实运行过、用 `mock_upstream` 上游 echo 验证过的请求结果。

如果你只想看一句话总结：**以 `tools/list` 返回的 `inputSchema` 为真理**，
`/mcp/servers` 这个 dashboard view 是 UI 友好的展示，**不是**你调用 tool 时的参数格式。

---

## 1. 怎么拿到一个工具的 inputSchema

在 MCP 客户端里调一次 `tools/list`，看 `result.tools[*].inputSchema`，或者
直接用 curl：

```bash
# 1) initialize 拿 session id
curl -i -X POST http://<proxy-host>:<port>/mcp/ \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"clientInfo":{"name":"t","version":"1"}}}'

# 2) 用响应头里 Mcp-Session-Id 调 tools/list
curl -X POST http://<proxy-host>:<port>/mcp/ \
  -H "Mcp-Session-Id: <session-id>" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

或者参考仓库里现成的 `test_tools/verify_body.ps1`，第二段就是 `tools/list`。

`inputSchema` 是标准 JSON Schema，重点看：
- `properties` — 每个参数的名字、类型、描述
- `required` — 哪些必须传

---

## 2. 参数位置对照表

mcp-proxy 拿到 tool 的 `arguments` 后，按下列规则**分发**到上游 HTTP 请求的不同位置：

| OpenAPI 来源 | inputSchema 字段名 | 调用时 args 字段名 | proxy 怎么处理 |
|---|---|---|---|
| `in: path` `/users/{id}` | 顶层 `id` | `id` | URL 模板替换 + `url.PathEscape` |
| `in: query` | 顶层（spec 里的 name） | 同名 | 拼到 query string；array 按 `form+explode` 多次出现 |
| `in: header` | 顶层（保留 spec 写法的大小写） | 同名 | 注入到出站 HTTP request header |
| `requestBody` (`application/json`) | 顶层 `body`（对象） | `body: {...}` | 整体 `json.Marshal` 作为请求体 |
| `requestBody` (`multipart/form-data`) | 顶层平铺各字段 + `file` | 平铺 | 拼 multipart form |

关键差异：**JSON body 必须裹一层 `body`，multipart 不裹**。

---

## 3. GET：path + query + header

### 3.1 单 path 参数

工具 `get_users_id` 对应 `GET /users/{id}`，inputSchema：

```json
{
  "type": "object",
  "properties": {
    "id":     {"type":"string","description":"user id"},
    "detail": {"type":"string","description":"detail level"}
  },
  "required": ["id"]
}
```

调用：

```json
{"id":"42","detail":"full"}
```

上游收到 `GET /users/42?detail=full`。

### 3.2 path 含特殊字符

工具 `get_params_simple_compound` 对应 `GET /params/{simple}/{compound}`。

```json
{"simple":"abc","compound":"ab cd/ef"}
```

proxy 自动 URL-encode 路径段：上游收到 `GET /params/abc/ab%20cd%2Fef`，
**而不是**把 `/` 当分隔符切成两段。所以你不需要自己 encode。

### 3.3 多类型 query + 数组 query

工具 `get_search`，inputSchema：

```json
{
  "properties": {
    "q":       {"type":"string"},
    "limit":   {"type":"number"},
    "enabled": {"type":"boolean"},
    "ids":     {"type":"array","items":{"type":"integer"}},
    "tag":     {"type":"string"}
  },
  "required": ["q"]
}
```

调用：

```json
{"q":"hello","limit":20,"enabled":true,"ids":[1,2,3],"tag":"测试"}
```

上游收到：

```
GET /search?q=hello&limit=20&enabled=true&ids=1&ids=2&ids=3&tag=%E6%B5%8B%E8%AF%95
```

要点：
- 数字 / 布尔直接传，**不要传字符串字面量**（spec 是 number 时传 `"20"` 通常也能转，
  但 boolean 传 `"true"` 部分上游会按字符串处理）
- 数组按 OpenAPI 默认 `style=form, explode=true` 多次出现，**不是** `ids=[1,2,3]` 也**不是** `ids=1,2,3`
- UTF-8 / `&` / 空格 全部由 proxy 自动 URL-encode

### 3.4 header 参数

工具 `get_header-test`，spec 声明了两个 `in:header` 参数：

```json
{
  "properties": {
    "X-Trace-Id": {"type":"string"},
    "X-Tenant":   {"type":"string"}
  },
  "required": ["X-Trace-Id"]
}
```

调用：

```json
{"X-Trace-Id":"trace-abc-123","X-Tenant":"acme"}
```

上游收到 `GET /header-test`（query 为空），且 request header 里携带
`X-Trace-Id: trace-abc-123` / `X-Tenant: acme`。

要点：
- header 字段名**保留 spec 里的大小写**（HTTP header 本身大小写不敏感，但 args 字段名要和 inputSchema property 一致）
- header 字段**不会**出现在 URL query string 中（proxy 显式把它从 query 里剔除）

---

## 4. POST / PUT / PATCH：⚠️ body 必须裹一层

这是**最常见的踩坑点**，所以单独拎出来讲。

> **关于 body 自动包装兜底**：proxy 默认**不**做兜底——客户端必须严格按
> inputSchema 把 body 字段裹进顶层 `body` 下，否则会被 path/query 路由 +
> required 校验直接拦截。仓库里有一份保留下来但默认屏蔽的 fallback 实现
> （`requester/builder.go::autoWrapBodyFields`，单测见 `builder_test.go`），
> 当客户端实在驯不住、需要救援"顶层平铺 body"这种典型错误调用时，把
> `BuildRequest` 入口处那行 `params = autoWrapBodyFields(...)` 的注释去掉
> 即可启用，启用后每次救援都会打 Warn 日志方便排查。

### 4.1 标量 body

工具 `post_echo` 对应 `POST /echo`，inputSchema：

```json
{
  "properties": {
    "body": {
      "type": "object",
      "properties": {
        "msg":   {"type":"string"},
        "count": {"type":"integer"}
      },
      "required": ["msg"]
    }
  }
}
```

✅ **正确**：

```json
{"body":{"msg":"hello","count":7}}
```

上游收到：

```
POST /echo HTTP/1.1
Content-Type: application/json

{"msg":"hello","count":7}
```

❌ **错误**：把 body 子字段平铺到顶层

```json
{"msg":"hello","count":7}
```

默认行为下实际结果：

- proxy 把 `msg` / `count` 当成 query 参数（顶层非 path/header 的字段默认进 query）
- 上游收到 `POST /echo?count=7&msg=hello`，**body 是空的**
- 如果 spec 声明 `requestBody.required=true`，proxy 在校验阶段就拦截：
  ```json
  {"error":{"code":-32603,"message":"... missing required parameter(s): body"}}
  ```

如果在 `BuildRequest` 启用了 `autoWrapBodyFields` 兜底（默认屏蔽），`msg` /
`count` 会被自动收进 `{"body":{...}}` 后正常发送，并附带 Warn 日志。**这只是
救援，不是契约——正确的客户端写法永远是显式裹一层 `body`**。

> 为什么 `/mcp/servers` view 显示 `body_fields: [{name:"msg"}, {name:"count"}]` 是平铺的？
> 那是给 dashboard UI 看的"字段清单"展示形式，**不是**调用格式。调用时永远要看
> inputSchema。

### 4.2 嵌套 body / `$ref`

工具 `post_body-nested`，body schema 里有一个 `user` 对象用 `$ref` 引用了
`#/components/schemas/User`。inputSchema 里 `$ref` 已经被展开成正常的
`properties`。

调用：

```json
{
  "body": {
    "user": {"name":"alice","age":30,"tags":["a","b"]},
    "note": "hi"
  }
}
```

上游收到：

```
POST /body-nested HTTP/1.1
Content-Type: application/json

{"user":{"name":"alice","age":30,"tags":["a","b"]},"note":"hi"}
```

只要从 `body` 起按 JSON 嵌套写就行，多深都可以。

### 4.3 path + query + header + body 全集

工具 `post_full_uid_items_kind` 对应 `POST /full/{uid}/items/{kind}?confirm=true`，
spec 还声明了一个 `X-Trace-Id` header。

调用：

```json
{
  "uid": "u1",
  "kind": "foo",
  "confirm": true,
  "X-Trace-Id": "trace-1",
  "body": {"note":"hello"}
}
```

proxy 自动分发：
- `uid` / `kind` → URL path（`/full/u1/items/foo`）
- `confirm` → query string（`?confirm=true`）
- `X-Trace-Id` → request header
- `body` → request JSON body

上游收到：

```
POST /full/u1/items/foo?confirm=true HTTP/1.1
Content-Type: application/json
X-Trace-Id: trace-1

{"note":"hello"}
```

### 4.4 PUT / PATCH

跟 POST 完全一样，`body` 一定要裹。

---

## 5. DELETE

DELETE 默认按 GET 形态处理（顶层平铺，body 通常没有）：

```json
{"id":"42"}      // DELETE /resources/{id}
```

如果 spec 声明了 `requestBody`（少见但合法），按 POST 规则裹 `body`。

---

## 6. multipart/form-data（文件上传）

multipart 是**唯一不需要 `body` 包装**的情况。

inputSchema 里直接把字段平铺到顶层，文件字段也是顶层一个 key。例如：

```json
{
  "image_file": "<由 MCP 客户端把文件读成 base64 / 流>",
  "image_data": "extra metadata"
}
```

上游收到 `Content-Type: multipart/form-data; boundary=...`，每个字段是
一个 part。

---

## 7. 类型规则（直接看 inputSchema）

| OpenAPI 类型 | inputSchema `type` | args 应该传什么 | 例 |
|---|---|---|---|
| `string` | `"string"` | JSON string | `"hello"` |
| `integer` / `number` | `"number"` | JSON number | `7` |
| `boolean` | `"boolean"` | JSON boolean | `true` |
| `array<integer>` | `"array"`, `items.type:"integer"` | JSON array | `[1,2,3]` |
| `array<string>` | `"array"`, `items.type:"string"` | JSON array | `["a","b"]` |
| `object` | `"object"` | JSON object | `{"k":"v"}` |
| `enum` | type + `enum:[...]` | 必须是 enum 列表里的一个值 | `"published"` |

> 这是 inputSchema 层。如果某个值最终要进 URL query string，proxy 仍然会把它
> stringify（HTTP query 本来只有字符串）。但是给 proxy 的输入应该按 inputSchema 的
> 类型来传，否则部分客户端会直接拒绝你的 tools/call。

---

## 8. 错误处理

proxy 会在构造请求**之前**校验所有 `required=true` 的字段是否提供。任何缺失都会聚合成
单条 MCP error 返回：

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "error": {
    "code": -32603,
    "message": "failed to execute request for tool get_optional: missing required parameter(s): query.q"
  }
}
```

错误消息里的位置前缀告诉你**缺哪一类**字段：

| 前缀 | 含义 |
|---|---|
| `path.<name>` | 缺一个 path 参数 |
| `query.<name>` | 缺一个 query 参数 |
| `header.<name>` | 缺一个 header 参数 |
| `body` | 整个 request body 缺失（多半是把 body 子字段平铺到顶层了，参考 §4.1 错误示例） |

判断"已提供"的规则：
- key 不存在 → 视为缺失
- 值是 `null` → 视为缺失
- 值是空字符串 `""` → 视为缺失
- 空对象 `{}` / 空数组 `[]` → **算提供了**（业务语义上空集合是合法值）

---

## 9. 调试 checklist

调一个工具不工作，按这个顺序排查：

1. **看 inputSchema**：先确认你的 args 字段名 / 嵌套结构和 inputSchema 匹配（特别是 `body` 有没有裹）
2. **看 proxy 返回的 error**：如果是 `missing required parameter(s): xxx`，按 §8 前缀找缺哪一类
3. **看上游实际收到了什么**：在本地起 `mock_upstream`（`go run ./test_tools/mock_upstream`），
   创建一个 endpoint 指向 `http://127.0.0.1:18900`，让它的 echo 端点把收到的
   method / path / raw_query / headers / body 全部 dump 回来，对照期望
4. **看 proxy 日志**：proxy 把每个上游请求的 method/path/status 打到日志

仓库里 `test_tools/run_matrix.ps1` 就是一份完整可跑的 driver，照抄改 args 就能复用。

---

## 10. 一句话备忘录

- GET / DELETE：顶层平铺，所有字段名跟 inputSchema 一致
- POST / PUT / PATCH（JSON）：**body 一定要裹一层 `{"body":{...}}`**，path/query/header 仍然顶层平铺
- multipart：**不要**裹 body，平铺
- header 字段：保留 spec 里的大小写
- 数组 query：直接传 JSON array
- 特殊字符 / UTF-8：proxy 自动 encode，不要预先 encode
