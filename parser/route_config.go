package parser

import (
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"mcp-proxy/requester"
)

// createRouteConfig creates a route configuration from a path and operation.
func createRouteConfig(path, method string, operation *openapi3.Operation) *requester.RouteConfig {
	pathParams, queryParams, headerParams := extractInParams(path, operation)
	routeConfig := &requester.RouteConfig{
		Path:        path,
		Method:      method,
		Description: extractDescription(operation),
		Headers:     map[string]string{},
		Parameters: requester.Params{
			PathParams:   pathParams,
			QueryParams:  queryParams,
			HeaderParams: headerParams,
			BodyFields:   make([]requester.BodyFieldInfo, 0),
		},
	}

	// Add operation-specific headers
	if accept := firstResponseContentType(operation); accept != "" {
		routeConfig.Headers["Accept"] = accept
	}

	// 收集 body schema 的引用，留给 buildRequestExample 用——multipart 时
	// 这里依然是 nil，buildRequestExample 走平铺分支。
	var bodySchema *openapi3.SchemaRef

	if methodHasBody(method) {
		contentType, schemaRef := getRequestBodyContentType(operation)
		if contentType != "" {
			routeConfig.Headers["Content-Type"] = contentType
			if contentType == "multipart/form-data" {
				formFields, fileUpload := extractMultipartConfig(schemaRef)
				routeConfig.Parameters.FormFields = formFields
				routeConfig.Parameters.FileUpload = fileUpload
			} else {
				/*BodyFields 是拍平给人看的（UI 上的 tool 卡片），只能知道"有哪些字段、什么类型"。而 schemaToMCPOptions 保留原始 Schema 的完整结构，把它翻译成 MCP 的 mcp.WithObject / mcp.WithString 等选项，告诉 LLM 请求体应该长什么样——嵌套对象、数组元素类型、约束条件都需要原始 Schema 才能还原。能还原。*/
				routeConfig.Parameters.BodyFields = extractBodyFields(schemaRef)
				routeConfig.Parameters.BodyOpt = schemaToMCPOptions(schemaRef, "body", operation.RequestBody.Value.Required)
				routeConfig.Parameters.BodyRequired = operation.RequestBody.Value.Required
				bodySchema = schemaRef
			}
		}
	}

	// 生成"调用 args 模板"和按状态码分组的响应 example。这两个字段是给
	// dashboard/docs UI 看的，跟 LLM 的 inputSchema 是两套数据。
	routeConfig.RequestExample = buildRequestExample(
		routeConfig.Parameters.PathParams,
		routeConfig.Parameters.QueryParams,
		routeConfig.Parameters.HeaderParams,
		bodySchema,
		routeConfig.Parameters.FormFields,
		routeConfig.Parameters.FileUpload,
	)
	routeConfig.ResponseExamples = buildResponseExamples(operation)

	return routeConfig
}

// extractDescription picks the most informative human description for an
// operation, preferring the longer Description and falling back to Summary.
func extractDescription(op *openapi3.Operation) string {
	// Add operation description if available
	if op.Description != "" {
		return op.Description
	}
	// Fallback to summary if description is not available
	return op.Summary
}

// firstResponseContentType returns the first content type advertised by any
// response of the operation, or "" if none is declared.
func firstResponseContentType(op *openapi3.Operation) string {
	if op.Responses == nil {
		return ""
	}
	// Get the first response's content type
	for _, response := range op.Responses.Map() {
		if response.Value == nil || response.Value.Content == nil {
			continue
		}
		for contentType := range response.Value.Content {
			return contentType
		}
	}
	return ""
}

// extractInParams classifies the operation's parameters by their `in` location
// in a single pass, returning path / query / header slices.
//
// Path parameters are seeded from the URL template ("/foo/{id}") so a route
// is still callable even when the OpenAPI spec omits the matching
// parameters[]; any matching parameters[].in=path entry then enriches the
// seed with description / type. Query and header parameters are taken
// directly from the operation. Path-param order follows the URL template so
// the generated tool description lists them in the natural reading order.
func extractInParams(path string, op *openapi3.Operation) (
	pathParams []requester.PathParamInfo,
	queryParams []requester.QueryParamInfo,
	headerParams []requester.HeaderParamInfo,
) {
	// 1) 先从 URL 模板抽 path 占位符，建立默认 PathParamInfo（兜底）
	pathSet := make(map[string]*requester.PathParamInfo)
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if !(strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")) {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
		pathSet[name] = &requester.PathParamInfo{
			Name:     name,
			Required: true,
			Type:     "string",
		}
	}

	// 2) 遍历 op.Parameters，按 In 分类填充详细信息
	queryParams = make([]requester.QueryParamInfo, 0)
	headerParams = make([]requester.HeaderParamInfo, 0)
	for _, p := range op.Parameters {
		if p == nil || p.Value == nil {
			continue
		}
		v := p.Value
		switch v.In {
		case "path":
			info, ok := pathSet[v.Name]
			if !ok {
				// URL 模板里没声明，但 spec 里出现了——容错添加
				info = &requester.PathParamInfo{Name: v.Name, Required: true, Type: "string"}
				pathSet[v.Name] = info
			}
			info.Description = strings.TrimSpace(v.Description)
			info.Required = true // OpenAPI 强制要求 path 参数 required=true
			if t := schemaPrimaryType(v.Schema); t != "" {
				info.Type = t
			}
		case "query":
			queryParams = append(queryParams, requester.QueryParamInfo{
				Name:        v.Name,
				Description: strings.TrimSpace(v.Description),
				Required:    v.Required,
				Type:        schemaPrimaryType(v.Schema),
				ItemsType:   schemaItemsType(v.Schema),
			})
		case "header":
			headerParams = append(headerParams, requester.HeaderParamInfo{
				Name:        v.Name,
				Description: strings.TrimSpace(v.Description),
				Required:    v.Required,
				Type:        schemaPrimaryType(v.Schema),
			})
		}
	}

	// 3) 按 URL 模板顺序输出 pathParams，保证客户端看到的顺序与路径一致
	pathParams = make([]requester.PathParamInfo, 0, len(pathSet))
	seen := make(map[string]struct{}, len(pathSet))
	for _, part := range parts {
		if !(strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")) {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
		if info, ok := pathSet[name]; ok {
			pathParams = append(pathParams, *info)
			seen[name] = struct{}{}
		}
	}
	// spec 声明了 in:path 但 URL 模板里没有的，附在末尾（极少见，但保证不丢）
	for name, info := range pathSet {
		if _, ok := seen[name]; ok {
			continue
		}
		pathParams = append(pathParams, *info)
	}
	return
}

// schemaPrimaryType returns the first JSON-Schema type listed by the schema,
// or "" when none can be determined. Used to map OpenAPI types onto MCP
// primitive options.
func schemaPrimaryType(s *openapi3.SchemaRef) string {
	if s == nil || s.Value == nil || s.Value.Type == nil {
		return ""
	}
	types := s.Value.Type.Slice()
	if len(types) == 0 {
		return ""
	}
	return types[0]
}

// schemaItemsType returns the primary type of an array schema's items, or ""
// when the schema is not an array or has no items definition.
func schemaItemsType(s *openapi3.SchemaRef) string {
	if s == nil || s.Value == nil || s.Value.Items == nil {
		return ""
	}
	return schemaPrimaryType(s.Value.Items)
}

// methodHasBody reports whether the HTTP method conventionally carries a
// request body that the parser should describe to the LLM.
func methodHasBody(method string) bool {
	return method == "POST" || method == "PUT" || method == "PATCH"
}

// getRequestBodyContentType returns the first content type and its schema from
// the operation's request body, or ("", nil) if none is declared.
func getRequestBodyContentType(operation *openapi3.Operation) (string, *openapi3.SchemaRef) {
	if operation.RequestBody == nil || operation.RequestBody.Value == nil {
		return "", nil
	}
	for contentType, mt := range operation.RequestBody.Value.Content {
		return contentType, mt.Schema
	}
	return "", nil
}

