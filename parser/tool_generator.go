package parser

import (
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"mcp-proxy/requester"
)

// bodyWrapNote is appended to the description of any tool that exposes a
// JSON body. It tells the LLM the call-site convention enforced by mcp-proxy:
// body fields live under a top-level "body" key, while path/query/header
// parameters stay flat at the top level. Without this hint weaker LLMs tend
// to flatten body fields onto the top level, which the proxy then routes
// into the query string instead — the canonical "body not transmitted" trap.
const bodyWrapNote = "\nNOTE: Body parameters must be wrapped under top-level \"body\" key, e.g. {\"body\":{...}}. Path/query/header parameters stay at top level."

// generateTool creates an MCP tool from a route configuration. The tool name
// is a snake-cased "method_path" identifier; the description aggregates the
// HTTP signature and the human description; tool options are accumulated by
// inspecting path / query / form / file / body parameters.
func generateTool(route *requester.RouteConfig) mcp.Tool {
	toolName := buildToolName(route.Method, route.Path)

	desc := fmt.Sprintf("%s %s \n %s", route.Method, route.Path, route.Description)
	// 只对 JSON body 工具追加包装提示，multipart (FileUpload/FormFields) 走平铺
	// 语义，没必要也不应该包一层 body。
	if route.Parameters.BodyOpt != nil && route.Parameters.FileUpload == nil {
		desc = desc + bodyWrapNote
	}

	opts := []mcp.ToolOption{
		mcp.WithDescription(desc),
	}
	opts = append(opts, optionsForPathParams(route.Parameters.PathParams)...)
	opts = append(opts, optionsForQueryParams(route.Parameters.QueryParams)...)
	opts = append(opts, optionsForHeaderParams(route.Parameters.HeaderParams)...)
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

// optionsForPathParams emits one option per path parameter, picking the MCP
// primitive that matches the OpenAPI schema type. Path parameters are always
// required by spec.
func optionsForPathParams(params []requester.PathParamInfo) []mcp.ToolOption {
	opts := make([]mcp.ToolOption, 0, len(params))
	for _, param := range params {
		desc := fmt.Sprintf("Path parameter: %s", param.Name)
		if strings.TrimSpace(param.Description) != "" {
			desc = param.Description
		}
		opts = append(opts, paramOption(param.Name, param.Type, "", desc, true))
	}
	return opts
}

// optionsForQueryParams emits one option per query parameter, respecting the
// schema type (string / integer / number / boolean / array) and the spec's
// required flag. Previously every query parameter was emitted as an optional
// string, which mislead clients about list / number / bool inputs.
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
		opts = append(opts, paramOption(param.Name, param.Type, param.ItemsType, desc, param.Required))
	}
	return opts
}

// optionsForHeaderParams emits one option per in:header parameter so the LLM
// can be told to provide a value that the builder later injects into the
// outbound request headers.
func optionsForHeaderParams(headerParams []requester.HeaderParamInfo) []mcp.ToolOption {
	if headerParams == nil {
		return nil
	}
	opts := make([]mcp.ToolOption, 0, len(headerParams))
	for _, param := range headerParams {
		desc := fmt.Sprintf("Header: %s", param.Name)
		if strings.TrimSpace(param.Description) != "" {
			desc = param.Description
		}
		opts = append(opts, paramOption(param.Name, param.Type, "", desc, param.Required))
	}
	return opts
}

// paramOption produces an mcp.ToolOption for a single parameter, mapping the
// OpenAPI primary type onto the corresponding mcp.WithXxx constructor.
// Unknown / empty types fall back to string, mirroring OpenAPI's own default.
func paramOption(name, typ, itemsType, desc string, required bool) mcp.ToolOption {
	propOpts := []mcp.PropertyOption{mcp.Description(desc)}
	if required {
		propOpts = append(propOpts, mcp.Required())
	}
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "integer", "number":
		return mcp.WithNumber(name, propOpts...)
	case "boolean":
		return mcp.WithBoolean(name, propOpts...)
	case "array":
		arrayOpts := propOpts
		if itemsType != "" {
			arrayOpts = append(arrayOpts, mcp.Items(map[string]any{"type": itemsType}))
		}
		return mcp.WithArray(name, arrayOpts...)
	default:
		return mcp.WithString(name, propOpts...)
	}
}

// optionsForFormFields emits one option per multipart form field declared on
// the route, preserving type/required/description metadata from the schema.
func optionsForFormFields(fields []requester.BodyFieldInfo) []mcp.ToolOption {
	if fields == nil {
		return nil
	}
	opts := make([]mcp.ToolOption, 0, len(fields))
	for _, field := range fields {
		opts = append(opts, paramOption(field.Name, field.Type, "", formFieldDescription(field), field.Required))
	}
	return opts
}

func formFieldDescription(field requester.BodyFieldInfo) string {
	if strings.TrimSpace(field.Description) != "" {
		return field.Description
	}
	return fmt.Sprintf("Form field: %s", field.Name)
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
	propOpts := []mcp.PropertyOption{mcp.Description("File to upload")}
	if fu.Required {
		propOpts = append(propOpts, mcp.Required())
	}
	return []mcp.ToolOption{
		mcp.WithString(fieldName, propOpts...),
	}
}
