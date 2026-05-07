package parser

import (
	"strings"

	"mcp-proxy/internal/requester"
	"github.com/getkin/kin-openapi/openapi3"
)

// createRouteConfig creates a route configuration from a path and operation
func (p *SwaggerParser) createRouteConfig(path, method string, operation *openapi3.Operation) *requester.RouteConfig {
	routeConfig := &requester.RouteConfig{
		Path:        path,
		Method:      method,
		Description: operationDescription(operation),
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		// Add operation-specific configuration
		MethodConfig: requester.MethodConfig{
			// Add query parameters
			QueryParams: extractQueryParams(operation),
			BodyFields:  make([]requester.BodyFieldInfo, 0),
		},
	}

	// Add operation-specific headers
	if accept := firstResponseContentType(operation); accept != "" {
		routeConfig.Headers["Accept"] = accept
	}

	if methodHasBody(method) {
		if bodySchema, _ := getFirstBodySchema(operation); bodySchema != nil {
			routeConfig.MethodConfig.BodyFields = extractBodyFields(bodySchema, p.doc)
		}
	}

	return routeConfig
}

// operationDescription picks the most informative human description for an
// operation, preferring the longer Description and falling back to Summary.
func operationDescription(op *openapi3.Operation) string {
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
