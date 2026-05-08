package parser

import (
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"mcp-proxy/requester"
)

// generateTool creates an MCP tool from a route configuration. The tool name
// is a snake-cased "method_path" identifier; the description aggregates the
// HTTP signature and the human description; tool options are accumulated by
// inspecting path / query / form / file / body parameters.
func generateTool(route *requester.RouteConfig) mcp.Tool {
	toolName := buildToolName(route.Method, route.Path)

	opts := []mcp.ToolOption{
		mcp.WithDescription(fmt.Sprintf("%s %s \n %s", route.Method, route.Path, route.Description)),
	}
	opts = append(opts, optionsForPathParams(route.Parameters.PathParams)...)
	opts = append(opts, optionsForQueryParams(route.Parameters.QueryParams)...)
	opts = append(opts, optionsForFormFields(route.Parameters.FormFields)...)
	opts = append(opts, optionsForFileUpload(route.Parameters.FileUpload)...)
	if route.Parameters.BodyOpt != nil {
		opts = append(opts, route.Parameters.BodyOpt)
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

// optionsForPathParams emits one Required string option per path parameter.
func optionsForPathParams(params []requester.PathParamInfo) []mcp.ToolOption {
	opts := make([]mcp.ToolOption, 0, len(params))
	for _, param := range params {
		desc := fmt.Sprintf("Path parameter: %s", param.Name)
		if strings.TrimSpace(param.Description) != "" {
			desc = param.Description
		}
		opts = append(opts, mcp.WithString(param.Name,
			mcp.Required(),
			mcp.Description(desc),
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

// optionsForFileUpload emits the option for routes that declare a multipart
// file upload, using the configured field name.
func optionsForFileUpload(fu *requester.FileUploadConfig) []mcp.ToolOption {
	if fu == nil {
		return nil
	}
	fieldName := fu.FieldName
	if fieldName == "" {
		fieldName = "file"
	}
	return []mcp.ToolOption{
		mcp.WithString(fieldName,
			mcp.Required(),
			mcp.Description("File to upload"),
		),
	}
}
