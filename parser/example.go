package parser

import (
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"mcp-proxy/requester"
)

// ---------------------------------------------------------------------------
// Example value generation: schema -> JSON value usable as a tool-call template
//
// 用途：dashboard / docs UI 展示"这个 tool 应该怎么传 args"——直接 copy-paste
// 就是合法的 MCP `tools/call` arguments 形态，避免用户从扁平 body_fields 表
// 反推时把 body 字段平铺到顶层（这是 P5 假阳性那次踩到的坑）。
//
// 生成优先级（从高到低）：
//   1. schema.Example       — spec 里显式写的样例值
//   2. schema.Default       — spec 里写的 default
//   3. schema.Enum[0]       — enum 的第一个值
//   4. 按 type 给占位符：
//      string  -> "string"
//      integer -> 0
//      number  -> 0
//      boolean -> true
//      array   -> [<items example>]
//      object  -> 递归填 properties
//      其他    -> nil
//
// circular $ref 防护：递归深度 > exampleMaxDepth 时退化成类型字符串占位，
// 避免无限展开导致 stack overflow / 内存爆炸。
// ---------------------------------------------------------------------------

const exampleMaxDepth = 8

// generateExampleFromSchema 是对外入口，给一个 schema 生成 example 值。
// 返回值是 any，最终会被 json.Marshal 成 JSON 落到 dashboard 接口里。
func generateExampleFromSchema(schema *openapi3.SchemaRef) interface{} {
	return generateExample(schema, 0)
}

// generateExample 是递归实现。depth 是当前递归深度，超阈值返回字符串
// 占位避免 circular ref 导致死递归。
func generateExample(schema *openapi3.SchemaRef, depth int) interface{} {
	if schema == nil || schema.Value == nil {
		return nil
	}
	if depth > exampleMaxDepth {
		// 已经太深，给一个 "<...>" 占位让前端能看到这里被截断了
		return "<...>"
	}

	s := schema.Value

	// 优先级 1：显式 example
	if s.Example != nil {
		return s.Example
	}
	// 优先级 2：default
	if s.Default != nil {
		return s.Default
	}
	// 优先级 3：enum 第一个值
	if len(s.Enum) > 0 && s.Enum[0] != nil {
		return s.Enum[0]
	}

	// 优先级 4：composition (allOf/oneOf/anyOf) ——必须先于 type 推导，
	// 因为这种顶层 schema 通常 Type 字段为 nil，否则会被下面的"没类型→空 object"
	// 兜底逻辑直接吃掉。这是 swagger 2.0 spec（特别是 Go gin-swagger 生成的）
	// 里非常常见的模式，比如 "allOf: [<Result>, {properties: {data: ...}}]"
	// 表示"同时满足 Result 基类和扩展 data 字段"。
	if len(s.AllOf) > 0 {
		return mergeAllOfExample(s, depth)
	}
	if len(s.OneOf) > 0 {
		if v, ok := firstNonNilExample(s.OneOf, depth); ok {
			return v
		}
	}
	if len(s.AnyOf) > 0 {
		if v, ok := firstNonNilExample(s.AnyOf, depth); ok {
			return v
		}
	}

	// 优先级 5：按 type 推导
	if s.Type == nil || len(s.Type.Slice()) == 0 {
		// 没有类型信息：如果声明了 properties，仍然按 object 处理；否则给个
		// 空 object 占位（前端能看到 {} 而不是 null）
		if len(s.Properties) > 0 {
			out := make(map[string]interface{}, len(s.Properties))
			for name, propRef := range s.Properties {
				out[name] = generateExample(propRef, depth+1)
			}
			return out
		}
		return map[string]interface{}{}
	}

	switch {
	case s.Type.Includes(openapi3.TypeArray):
		var item interface{}
		if s.Items != nil {
			item = generateExample(s.Items, depth+1)
		} else {
			item = "string"
		}
		return []interface{}{item}

	case s.Type.Includes(openapi3.TypeObject):
		out := make(map[string]interface{}, len(s.Properties))
		for name, propRef := range s.Properties {
			out[name] = generateExample(propRef, depth+1)
		}
		return out

	case s.Type.Includes(openapi3.TypeString):
		// format 提供更准确的占位符
		switch strings.ToLower(s.Format) {
		case "date-time":
			return "2024-01-01T00:00:00Z"
		case "date":
			return "2024-01-01"
		case "uuid":
			return "00000000-0000-0000-0000-000000000000"
		case "email":
			return "user@example.com"
		case "uri", "url":
			return "https://example.com"
		case "binary", "byte":
			return "<binary>"
		}
		return "string"

	case s.Type.Includes(openapi3.TypeInteger), s.Type.Includes(openapi3.TypeNumber):
		return 0

	case s.Type.Includes(openapi3.TypeBoolean):
		return true

	default:
		return nil
	}
}

// mergeAllOfExample 处理 allOf：把所有子 schema 生成的 object example merge 成
// 一个对象。约定：
//   - 顶层 schema 自身的 Properties 也并入，兼容 "allOf 同级 properties" 的写法
//   - 子 example 必须是 map 才能合并；非 map（int / string 等）忽略，因为
//     allOf 在标量层面合并语义不明确
//   - 后写入的 key 覆盖先写入的，但实践中 allOf 子项 key 通常不冲突
func mergeAllOfExample(s *openapi3.Schema, depth int) interface{} {
	merged := make(map[string]interface{})
	for name, propRef := range s.Properties {
		merged[name] = generateExample(propRef, depth+1)
	}
	for _, sub := range s.AllOf {
		if sub == nil || sub.Value == nil {
			continue
		}
		ex := generateExample(sub, depth+1)
		m, ok := ex.(map[string]interface{})
		if !ok {
			continue
		}
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

// firstNonNilExample 处理 oneOf / anyOf：取第一个能生成非空 example 的子 schema。
// JSON Schema 语义上 oneOf 是"恰好满足一个"、anyOf 是"至少一个"，但 example 生成
// 只能展示一种形态，统一选第一个有效的。
//
// 返回值：example、是否找到。如果所有子 schema 都生成 nil，返回 (nil, false)，
// 让调用方继续走 type 推导兜底。
func firstNonNilExample(refs openapi3.SchemaRefs, depth int) (interface{}, bool) {
	for _, sub := range refs {
		if sub == nil || sub.Value == nil {
			continue
		}
		ex := generateExample(sub, depth+1)
		if ex != nil {
			return ex, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// Request / Response example assembly
// ---------------------------------------------------------------------------

// buildRequestExample 拼一个完整的"调用 args 模板"，形态跟客户端真正打到
// `tools/call` 时的 arguments 一样：
//   - path / query / header 参数都顶层平铺
//   - JSON body 整体裹一层 "body"
//   - multipart 直接平铺 form 字段 + file 占位
//
// 这刻意跟 BodyFields 的扁平视图区分开——BodyFields 是"字段属性表"用途，
// RequestExample 是"调用契约模板"用途。两者并存让 UI 既能给出可 copy 的
// example，也能保留扁平表格视图。
func buildRequestExample(
	pathParams []requester.PathParamInfo,
	queryParams []requester.QueryParamInfo,
	headerParams []requester.HeaderParamInfo,
	bodySchema *openapi3.SchemaRef,
	formFields []requester.BodyFieldInfo,
	fileUpload *requester.FileUploadConfig,
) interface{} {
	out := make(map[string]interface{})

	for _, p := range pathParams {
		out[p.Name] = placeholderForType(p.Type, "")
	}
	for _, q := range queryParams {
		out[q.Name] = placeholderForType(q.Type, q.ItemsType)
	}
	for _, h := range headerParams {
		out[h.Name] = placeholderForType(h.Type, "")
	}

	// multipart：FormFields + FileUpload 平铺，不裹 body
	if fileUpload != nil || len(formFields) > 0 {
		for _, field := range formFields {
			out[field.Name] = placeholderForType(field.Type, "")
		}
		if fileUpload != nil {
			fieldName := fileUpload.FieldName
			if fieldName == "" {
				fieldName = "file"
			}
			out[fieldName] = "<binary>"
		}
		return out
	}

	// JSON body：裹一层 body
	if bodySchema != nil {
		out["body"] = generateExampleFromSchema(bodySchema)
	}
	return out
}

// placeholderForType 给非 body 字段（path/query/header）生成轻量占位符。
// 这些字段在 OpenAPI 里通常没有 example/default，schema 也比较扁平，所以
// 按 type 直接给值就够了，不走完整 generateExample。
func placeholderForType(typ, itemsType string) interface{} {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "integer", "number":
		return 0
	case "boolean":
		return true
	case "array":
		return []interface{}{placeholderForType(itemsType, "")}
	case "":
		// 没声明类型默认按 string 走（OpenAPI 默认行为也是这样）
		return "string"
	default:
		return "string"
	}
}

// buildResponseExamples 从 operation 的 Responses 里抽 schema 并生成 example。
// 返回 map[statusCode]example——statusCode 是 spec 原始字符串（"200" /
// "default" / "4XX" 等都可能出现），保持原样让前端按需展示。
//
// 只取每个 response 的"第一个 content type"（通常是 application/json），
// 多 content type 的场景 spec 极少见，不值得把数据结构搞复杂。
//
// 兜底语义：如果某个状态码只有 description 没有 content（OpenAPI 里 4XX/5XX
// 通用错误的常见写法），不再静默丢弃整条，而是用一个简短描述字符串占位，
// 让 dashboard 仍能在 status code 列表里看到它。否则 UI 上只剩 200 一个 tab,
// 调用方会误以为这个 tool 不存在错误返回。
func buildResponseExamples(op *openapi3.Operation) map[string]interface{} {
	if op == nil || op.Responses == nil {
		return nil
	}
	out := make(map[string]interface{})
	for code, ref := range op.Responses.Map() {
		if ref == nil || ref.Value == nil {
			continue
		}
		if ex, ok := exampleFromResponseContent(ref.Value); ok {
			out[code] = ex
			continue
		}
		desc := ""
		if ref.Value.Description != nil {
			desc = strings.TrimSpace(*ref.Value.Description)
		}
		if desc == "" {
			desc = "no schema"
		}
		// 用尖括号包起来跟正常 JSON example 区分开,前端 formatJson 渲染成
		// 普通字符串即可,不会跟"真实返回的字符串 body"产生混淆——真实
		// 字符串响应会带引号转义,这里是裸字符串。
		out[code] = "<" + desc + ">"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// exampleFromResponseContent 抽取一个 response 的 example 值。返回 (val, true)
// 表示 spec 里确实给出了 content（不论 example/Examples/schema 哪种形态);
// 返回 (nil, false) 表示 response 没声明 content,调用方应该用 description
// 兜底——这个区分让"声明了 schema 但渲染出空 object" 跟"完全没 content"
// 在 UI 上分别得开。
func exampleFromResponseContent(rv *openapi3.Response) (interface{}, bool) {
	if rv == nil {
		return nil, false
	}
	for _, mt := range rv.Content {
		if mt == nil {
			continue
		}
		// 优先级：mt.Example > mt.Examples 第一项 > schema 推导
		if mt.Example != nil {
			return mt.Example, true
		}
		if len(mt.Examples) > 0 {
			for _, ex := range mt.Examples {
				if ex == nil || ex.Value == nil {
					continue
				}
				return ex.Value.Value, true
			}
		}
		if mt.Schema != nil {
			return generateExampleFromSchema(mt.Schema), true
		}
	}
	return nil, false
}
