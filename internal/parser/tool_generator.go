package parser

import (
	"fmt"
	"strings"

	"mcp-proxy/internal/logger"
	"mcp-proxy/internal/requester"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

// generateTool creates an MCP tool from a route configuration. The tool name
// is a snake-cased "method_path" identifier; the description aggregates the
// HTTP signature and the human description; tool options are accumulated by
// inspecting path / query / form / file / body parameters.
func (p *SwaggerParser) generateTool(route *requester.RouteConfig) mcp.Tool {
	toolName := buildToolName(route.Method, route.Path)

	opts := []mcp.ToolOption{
		mcp.WithDescription(fmt.Sprintf("%s %s \n %s", route.Method, route.Path, route.Description)),
	}
	opts = append(opts, optionsForPathParams(route.Path)...)
	opts = append(opts, optionsForQueryParams(route.MethodConfig.QueryParams)...)
	opts = append(opts, optionsForFormFields(route.MethodConfig.FormFields)...)
	opts = append(opts, optionsForFileUpload(route.MethodConfig.FileUpload)...)
	// Add body parameter if it's a POST/PUT/PATCH request
	if methodHasBody(route.Method) {
		p.addBodyParameter(route, &opts)
	}

	return mcp.NewTool(toolName, opts...)
}

// buildToolName produces the snake_cased "<method>_<path>" identifier MCP
// tools are addressed by. Path separators and brace markers from path
// templates are stripped so the result is a valid identifier.
func buildToolName(method, path string) string {
	p := strings.TrimPrefix(path, "/")
	p = strings.ReplaceAll(p, "/", "_")
	p = strings.ReplaceAll(p, "{", "")
	p = strings.ReplaceAll(p, "}", "")
	return strings.ToLower(fmt.Sprintf("%s_%s", method, p))
}

// optionsForPathParams emits one Required string option per "{name}"
// placeholder found in the URL path.
func optionsForPathParams(path string) []mcp.ToolOption {
	params := extractPathParams(path)
	opts := make([]mcp.ToolOption, 0, len(params))
	for _, param := range params {
		opts = append(opts, mcp.WithString(param,
			mcp.Required(),
			mcp.Description(fmt.Sprintf("Path parameter: %s", param)),
		))
	}
	return opts
}

// optionsForQueryParams emits one optional string option per declared query
// parameter, preferring the spec's own description when present.
func optionsForQueryParams(queryParams []requester.QueryParamInfo) []mcp.ToolOption {
	if queryParams == nil {
		return nil
	}
	opts := make([]mcp.ToolOption, 0, len(queryParams))
	for _, param := range queryParams {
		desc := fmt.Sprintf("Query parameter: %s", param.Name)
		if strings.TrimSpace(param.Description) != "" {
			desc = param.Description
		}
		opts = append(opts, mcp.WithString(param.Name,
			mcp.Description(desc),
		))
	}
	return opts
}

// optionsForFormFields emits one optional string option per multipart form
// field declared on the route.
func optionsForFormFields(fields []string) []mcp.ToolOption {
	if fields == nil {
		return nil
	}
	opts := make([]mcp.ToolOption, 0, len(fields))
	for _, field := range fields {
		opts = append(opts, mcp.WithString(field,
			mcp.Description(fmt.Sprintf("Form field: %s", field)),
		))
	}
	return opts
}

// optionsForFileUpload emits the synthetic "file" option for routes that
// declare a multipart file upload.
func optionsForFileUpload(fu *requester.FileUploadConfig) []mcp.ToolOption {
	if fu == nil {
		return nil
	}
	return []mcp.ToolOption{
		mcp.WithString("file",
			mcp.Required(),
			mcp.Description("File to upload"),
		),
	}
}

// addBodyParameter adds body parameters to the tool options
func (p *SwaggerParser) addBodyParameter(route *requester.RouteConfig, opts *[]mcp.ToolOption) {
	// Find the operation for this route
	pathItem := p.doc.Paths.Find(route.Path)
	if pathItem == nil {
		logger.Debug("No path item found", zap.String("path", route.Path))
		return
	}

	var operation *openapi3.Operation
	switch route.Method {
	case "POST":
		operation = pathItem.Post
	case "PUT":
		operation = pathItem.Put
	case "PATCH":
		operation = pathItem.Patch
	}
	if operation == nil {
		logger.Debug("No operation found",
			zap.String("path", route.Path),
			zap.String("method", route.Method))
		return
	}

	// Find the request body
	schema, required := getFirstBodySchema(operation)
	if schema != nil {
		bodyOpt := schemaToMCPOptions(schema, "body", required, p.doc)
		*opts = append(*opts, bodyOpt)
	}
}

// getFirstBodySchema extracts the request body schema for an operation. When
// multiple media types are declared, their property maps are merged into a
// single synthetic object schema so the LLM still gets something usable.
func getFirstBodySchema(operation *openapi3.Operation) (*openapi3.SchemaRef, bool) {
	if operation.RequestBody != nil && operation.RequestBody.Value != nil {
		content := operation.RequestBody.Value.Content

		// If there's no content, return nil
		if len(content) == 0 {
			return nil, false
		}

		// If there's only one content type, return its schema
		if len(content) == 1 {
			for _, mediaType := range content {
				return mediaType.Schema, operation.RequestBody.Value.Required
			}
		}

		// If there are multiple content types, merge their schemas
		mergedSchema := &openapi3.SchemaRef{
			Value: &openapi3.Schema{
				Type:       &openapi3.Types{"object"},
				Properties: make(openapi3.Schemas),
			},
		}

		// Merge all schemas
		for _, mediaType := range content {
			if mediaType.Schema != nil && mediaType.Schema.Value != nil {
				for propName, propSchema := range mediaType.Schema.Value.Properties {
					mergedSchema.Value.Properties[propName] = propSchema
				}
			}
		}

		return mergedSchema, operation.RequestBody.Value.Required
	}
	return nil, false
}

// extractPathParams extracts path parameters from a URL path
func extractPathParams(path string) []string {
	var params []string
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			param := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
			params = append(params, param)
		}
	}
	return params
}
