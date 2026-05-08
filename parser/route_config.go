package parser

import (
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"mcp-proxy/requester"
)

// createRouteConfig creates a route configuration from a path and operation.
func createRouteConfig(path, method string, operation *openapi3.Operation) *requester.RouteConfig {
	routeConfig := &requester.RouteConfig{
		Path:        path,
		Method:      method,
		Description: extractDescription(operation),
		Headers:     map[string]string{},
		// Add operation-specific configuration
		Parameters: requester.Params{
			// Add query parameters
			PathParams:  extractPathParams(path),
			QueryParams: extractQueryParams(operation),
			BodyFields:  make([]requester.BodyFieldInfo, 0),
		},
	}

	// Add operation-specific headers
	if accept := firstResponseContentType(operation); accept != "" {
		routeConfig.Headers["Accept"] = accept
	}

	if methodHasBody(method) {
		contentType, schemaRef := getRequestBodyContentType(operation)
		if contentType == "" {
			return routeConfig
		}
		routeConfig.Headers["Content-Type"] = contentType
		if contentType == "multipart/form-data" {
			formFields, fileUpload := extractMultipartConfig(schemaRef)
			routeConfig.Parameters.FormFields = formFields
			routeConfig.Parameters.FileUpload = fileUpload
		} else {
			/*BodyFields 是拍平给人看的（UI 上的 tool 卡片），只能知道"有哪些字段、什么类型"。而 schemaToMCPOptions 保留原始 Schema 的完整结构，把它翻译成 MCP 的 mcp.WithObject / mcp.WithString 等选项，告诉 LLM 请求体应该长什么样——嵌套对象、数组元素类型、约束条件都需要原始 Schema 才能还原。能还原。*/
			routeConfig.Parameters.BodyFields = extractBodyFields(schemaRef)
			routeConfig.Parameters.BodyOpt = schemaToMCPOptions(schemaRef, "body", operation.RequestBody.Value.Required)
		}
	}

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

// extractQueryParams converts the operation's `in: query` parameters to the
// project's QueryParamInfo representation.
func extractQueryParams(op *openapi3.Operation) []requester.QueryParamInfo {
	out := make([]requester.QueryParamInfo, 0)
	for _, param := range op.Parameters {
		if param.Value == nil || param.Value.In != "query" {
			continue
		}
		out = append(out, requester.QueryParamInfo{
			Name:        param.Value.Name,
			Description: strings.TrimSpace(param.Value.Description),
		})
	}
	return out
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

// extractPathParams extracts path parameters from a URL path template and
// returns them as PathParamInfo slice.
func extractPathParams(path string) []requester.PathParamInfo {
	var params []requester.PathParamInfo
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
			params = append(params, requester.PathParamInfo{Name: name})
		}
	}
	return params
}
