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

	// Keep the JSON body schema for RequestExample; multipart stays flat.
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
				// BodyFields is a flattened UI detail table. BodyOpt preserves the
				// original schema shape for MCP input validation and nested bodies.
				routeConfig.Parameters.BodyFields = extractBodyFields(schemaRef)
				routeConfig.Parameters.BodyOpt = schemaToMCPOptions(schemaRef, "body", operation.RequestBody.Value.Required)
				routeConfig.Parameters.BodyRequired = operation.RequestBody.Value.Required
				bodySchema = schemaRef
			}
		}
	}

	// Build dashboard examples separately from the LLM input schema.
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
	// 1) Seed path params from the URL template.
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

	// 2) Enrich and classify operation parameters by their In value.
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
				// Tolerate specs that declare an in:path parameter not present in the URL.
				info = &requester.PathParamInfo{Name: v.Name, Required: true, Type: "string"}
				pathSet[v.Name] = info
			}
			info.Description = strings.TrimSpace(v.Description)
			info.Required = true // OpenAPI requires path parameters to be required.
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

	// 3) Emit path params in URL-template order.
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
	// Append unusual spec-only path params so they are not dropped.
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
