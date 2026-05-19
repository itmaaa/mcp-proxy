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

	// 优先级 4：按 type 推导
	if s.Type == nil || len(s.Type.Slice()) == 0 {
		// 没有类型信息——空 object 比 nil 更安全（前端能看到一个 {} 占位）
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
	formFields []string,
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
		for _, name := range formFields {
			out[name] = "string"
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
// 只取每个 response 的"第一个 content type"（通常是 application/json，跟
// firstResponseContentType 的现有逻辑一致），多 content type 的场景 spec
// 极少见，不值得为它把数据结构搞复杂。
func buildResponseExamples(op *openapi3.Operation) map[string]interface{} {
	if op == nil || op.Responses == nil {
		return nil
	}
	out := make(map[string]interface{})
	for code, ref := range op.Responses.Map() {
		if ref == nil || ref.Value == nil {
			continue
		}
		for _, mt := range ref.Value.Content {
			if mt == nil {
				continue
			}
			// 优先级：mt.Example > mt.Examples 第一项 > schema 推导
			if mt.Example != nil {
				out[code] = mt.Example
				break
			}
			if len(mt.Examples) > 0 {
				for _, ex := range mt.Examples {
					if ex == nil || ex.Value == nil {
						continue
					}
					out[code] = ex.Value.Value
					break
				}
				if _, ok := out[code]; ok {
					break
				}
			}
			if mt.Schema != nil {
				out[code] = generateExampleFromSchema(mt.Schema)
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
