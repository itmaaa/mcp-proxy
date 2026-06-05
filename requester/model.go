package requester

import (
	"context"
	"net/http"

	"github.com/mark3labs/mcp-go/mcp"
)

// RouteExecutor is a function that can execute a route with params
type RouteExecutor func(ctx context.Context, params map[string]interface{}) (*Response, error)

// Request represents a fully built HTTP request
type Request struct {
	URL    string
	Method string
	// Body is materialized as bytes so it can be logged before http.Client
	// consumes the request stream.
	Body        []byte
	Headers     map[string]string
	ContentType string
	HttpRequest *http.Request // The actual HTTP request
}

// Response represents an HTTP response
type Response struct {
	StatusCode int
	Body       []byte
	Headers    http.Header
	Error      error
}

// RouteConfig holds the configuration for a specific route
type RouteConfig struct {
	Path        string            `json:"path"`
	Method      string            `json:"method"`
	Description string            `json:"description,omitempty"`
	Headers     map[string]string `json:"headers"`
	Parameters  Params            `json:"parameters"`

	// ToolName is filled by the parser so requester logs can name the MCP tool.
	ToolName string `json:"tool_name,omitempty"`

	// RequestExample mirrors the tools/call arguments shape for dashboard use.
	RequestExample interface{} `json:"request_example,omitempty"`

	// ResponseExamples are keyed by the raw OpenAPI status code string.
	ResponseExamples map[string]interface{} `json:"response_examples,omitempty"`
}

// Params holds parameter configurations for a route
type Params struct {
	// For path parameters
	PathParams []PathParamInfo `json:"path_params,omitempty"`

	// For URL query string parameters
	QueryParams []QueryParamInfo `json:"query_params,omitempty"`

	// For OpenAPI in:header parameters (injected into outbound request headers)
	HeaderParams []HeaderParamInfo `json:"header_params,omitempty"`

	// For JSON request bodies
	BodyFields []BodyFieldInfo `json:"body_fields,omitempty"`

	// Pre-built MCP tool option for the request body
	BodyOpt mcp.ToolOption `json:"-"`

	// BodyRequired mirrors OpenAPI RequestBody.Required and lets the builder
	// reject tool calls that omit the body argument before hitting upstream.
	BodyRequired bool `json:"body_required,omitempty"`

	// For multipart/form-data
	FormFields []BodyFieldInfo `json:"form_fields,omitempty"`

	// For file uploads
	FileUpload *FileUploadConfig `json:"file_upload,omitempty"`
}

// PathParamInfo holds path parameter metadata for display and request building.
//
// Type is the JSON-Schema primary type (string|integer|number|boolean) read
// from the OpenAPI spec; an empty Type falls back to string. Path parameters
// are always required by OpenAPI semantics, but Required is kept explicit so
// downstream code does not need to special-case the location.
type PathParamInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Type        string `json:"type,omitempty"`
}

// QueryParamInfo holds query parameter metadata for display and request building.
//
// Type is the JSON-Schema primary type; ItemsType is set when Type=="array"
// and carries the element's primary type. Required mirrors the OpenAPI flag
// so the generator can mark the corresponding MCP option as required.
type QueryParamInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Type        string `json:"type,omitempty"`
	ItemsType   string `json:"items_type,omitempty"`
}

// HeaderParamInfo holds in:header parameter metadata. The builder reads tool
// arguments matching these names and injects them as outbound HTTP headers
// (rather than as query string entries) when assembling the upstream request.
type HeaderParamInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Type        string `json:"type,omitempty"`
}

// BodyFieldInfo holds request body field metadata for display.
type BodyFieldInfo struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
}

// FileUploadConfig holds configuration for file uploads
type FileUploadConfig struct {
	FieldName    string   `json:"field_name"`
	AllowedTypes []string `json:"allowed_types"`
	MaxSize      int64    `json:"max_size"`
	Required     bool     `json:"required,omitempty"`
}
