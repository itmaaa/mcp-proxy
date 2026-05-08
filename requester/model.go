package requester

import (
	"context"
	"io"
	"net/http"

	"github.com/mark3labs/mcp-go/mcp"
)

// RouteExecutor is a function that can execute a route with params
type RouteExecutor func(ctx context.Context, params map[string]interface{}) (*Response, error)

// Request represents a fully built HTTP request
type Request struct {
	URL         string
	Method      string
	Body        io.Reader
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
}

// Params holds parameter configurations for a route
type Params struct {
	// For path parameters
	PathParams []PathParamInfo `json:"path_params,omitempty"`

	// For GET requests
	QueryParams []QueryParamInfo `json:"query_params,omitempty"`

	// For JSON request bodies
	BodyFields []BodyFieldInfo `json:"body_fields,omitempty"`

	// Pre-built MCP tool option for the request body
	BodyOpt mcp.ToolOption `json:"-"`

	// For multipart/form-data
	FormFields []string `json:"form_fields,omitempty"`

	// For file uploads
	FileUpload *FileUploadConfig `json:"file_upload,omitempty"`
}

// PathParamInfo holds path parameter metadata for display and request building.
type PathParamInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// QueryParamInfo holds query parameter metadata for display and request building.
type QueryParamInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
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
}
