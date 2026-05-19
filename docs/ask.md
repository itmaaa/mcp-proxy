# 客户端如何把参数放到 tool 调用的正确位置？

> **问题**：在客户端问一个问题，提供了一个参数比如用户 id，客户端识别到 tool 的
> inputSchema 是一个 body，会把这个 id 放到 body 中作为一个字段吗？也就是怎么把
> 参数放到正确的位置？

MCP 协议本身不做任何"自动塞参数"的事，能不能传对完全看客户端（也就是 LLM）的
function-calling 能力 + inputSchema 的描述质量。

## 谁负责把"自然语言"翻译成 args？

整个链路是这样的：

```
用户："帮我查一下用户42的资料"
   ↓
MCP Host（Claude Desktop / Cursor / 你的 agent）
   ↓ 把对话 + 所有 tool 的 inputSchema 一起塞给 LLM
LLM（GPT-4o / Claude / Qwen）
   ↓ 决定调哪个 tool + 生成符合 inputSchema 的 arguments JSON
MCP Client → tools/call 请求
   ↓
mcp-proxy（你的服务）
   ↓ 按 tool-call-guide §2 表分发到 path/query/header/body
上游 HTTP API
```

**proxy 收到啥就处理啥，不会做任何"猜测式修正"**。所以 id 能不能正确进 body 的
某个字段，决定权在 LLM 身上，不在 proxy。

## LLM 大概率怎么处理？三种结果

假设上游是 `POST /users/query`，body schema 是 `{"user_id": int, "include_orders": bool}`，
proxy 生成的 inputSchema 长这样：

```json
{
  "properties": {
    "body": {
      "type": "object",
      "properties": {
        "user_id":        {"type":"integer","description":"target user id"},
        "include_orders": {"type":"boolean"}
      },
      "required": ["user_id"]
    }
  }
}
```

用户说"查用户 42"，LLM 可能产生的 args：

| LLM 输出 | 结果 |
|---|---|
| ✅ `{"body":{"user_id":42}}` | 上游收到 `POST /users/query` body=`{"user_id":42}`，正确 |
| ❌ `{"user_id":42}` | proxy 把 user_id 当 query → 上游收到 `POST /users/query?user_id=42` body=空，被 P7 拦截：`missing required parameter(s): body` |
| ❌ `{"id":42}` | 字段名错，被拦截：`missing required parameter(s): body` |
| ❌ `{"body":{"id":42}}` | body 倒是裹了，但子字段名错，**proxy 不会拦**（schema 里 user_id required 但子字段校验是上游做的），上游可能 400 |

现代 LLM（Claude 3.5+ / GPT-4o / Qwen2.5）在 function-calling 场景下，**第一种
正确情形占绝大多数**——它们能读懂 nested schema，知道 required 字段，会自动
把 `42` 包进 `body.user_id`。但是：

- 国产中小模型 / 早期模型 经常把 body 字段平铺（最常见的错误）
- 字段名歧义大时（spec 里叫 `id`，但用户说"用户 id"），LLM 可能猜成 `user_id`
  这种"自以为合理"的名字
- description 缺失时，LLM 完全靠字段名猜语义，错误率飙升

## 在 proxy 侧能做什么来提高 LLM 准确率？

mcp-proxy 这边能做的事是**把 OpenAPI 的元信息尽可能完整地透传给 LLM**：

1. **description 全量透传** — spec 里 description 写得越详细，LLM 越不会乱猜
   （"target user id, integer ≥1" 比啥都不写好十倍）
2. **required 标记准确** — 让 LLM 知道哪些必须填
3. **类型严格** — `type: "integer"` 而不是 `string`，LLM 会传 `42` 不会传 `"42"`
4. **enum 显式列举** — `status` 可选 `published/draft`，写到 enum 里，LLM 不会
   瞎编 `active`
5. **工具命名贴近意图** — 当前是 `<method>_<path>` 拼接（`get_users_id`），LLM
   选工具时基本够用；如果一个 endpoint 有多个 OpenAPI operation，`operationId`
   写好

这些**都是上游 OpenAPI spec 的责任**，proxy 只是搬运工。spec 写得烂，LLM 调用
错误率就高，proxy 救不了。

## 兜底：proxy 已经做的两道防线

即使 LLM 出错，proxy 这边也有两层保护避免"错误请求悄悄打到上游"：

1. **必填校验（P7 修的那个）** — args 里如果缺了 spec 标 required 的字段
   （path / query / header / body 任何一类），proxy 在构造 HTTP 请求**之前**
   就拒绝，返回带前缀的错误消息（`missing required parameter(s): body`），
   LLM 看到错误能 retry
2. **位置严格分发** — 不会把 body 字段瞎塞到 query，也不会反过来；分发规则是
   确定的（参考 [`tool-call-guide.md`](./tool-call-guide.md) §2 表）

所以 LLM 把 id 放错位置时，**最坏的结果是收到一条清晰的错误信息**，而不是
"上游收到一个语义错误的请求然后默默成功"。这点对调试很重要。

## 实操建议

如果你担心客户端传参不稳定，按这个优先级排查：

1. 拿一个具体 prompt + tool 跑一次，看 MCP 客户端实际生成的 `arguments`
   （多数客户端有 debug 日志或可以从 proxy 端看 `tools/call` 请求体）
2. 对照 `tools/list` 里的 inputSchema，看是结构错（body 没裹）还是字段名错
3. 如果是**结构错** → 大概率是模型能力不足，换更强的 LLM 或者补 description
4. 如果是**字段名错** → 改 OpenAPI spec 的字段名 / 加 description 让语义更明确

简而言之：**proxy 是确定性的搬运工，LLM 是不确定性的翻译官，让翻译官少出错的
关键是把 spec（双语词典）写好**。
