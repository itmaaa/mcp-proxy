// Package server provides the core MCP (Model Control Protocol) server implementation.
//
// The package is split across three files:
//   - server.go      — types, construction, dependency-injection wiring
//   - tool_setup.go  — building MCP tools from the parsed swagger and exposing
//     the runtime tool / endpoint information snapshot
//   - lifecycle.go   — Start / ServeXxx entry points, hot-reload, graceful
//     shutdown, and the helpers that build per-mode HTTP servers
package server

import (
	"fmt"
	"net/http"
	"time"

	"mcp-proxy/internal/auth"
	"mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	"mcp-proxy/internal/parser"
	"mcp-proxy/internal/requester"
	"mcp-proxy/internal/server/handler"
	"mcp-proxy/internal/server/tool"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"go.uber.org/fx"
	"go.uber.org/zap"
)

const (
	// shutdownTimeout is the maximum time to wait for server shutdown
	shutdownTimeout = 5 * time.Second
)

// Server represents the MCP server instance that handles tool management,
// authentication, and request processing. It supports multiple operation modes
// including SSE, HTTP, and STDIO.
type Server struct {
	config    *config.InstanceConfig
	parser    parser.Parser
	mcp       *mcpserver.MCPServer
	requester *requester.HTTPRequester
	auth      *auth.Service
	handler   *handler.Handler
	tool      *tool.Handler
	httpSrv   *http.Server
}

// ToolInfo 提供用于外部展示的工具信息快照
type ToolInfo struct {
	Name             string                     `json:"name"`
	Description      string                     `json:"description"`
	Method           string                     `json:"method"`
	Path             string                     `json:"path"`
	FullURL          string                     `json:"full_url,omitempty"`
	GatewayURL       string                     `json:"gateway_url,omitempty"`
	RouteDescription string                     `json:"route_description,omitempty"`
	Headers          map[string]string          `json:"headers,omitempty"`
	Parameters       map[string]string          `json:"parameters,omitempty"`
	QueryParams      []requester.QueryParamInfo `json:"query_params,omitempty"`
	BodyFields       []requester.BodyFieldInfo  `json:"body_fields,omitempty"`
	FormFields       []string                   `json:"form_fields,omitempty"`
	FileUpload       *FileUploadInfo            `json:"file_upload,omitempty"`
	HasRequestBody   bool                       `json:"has_request_body,omitempty"`
	Enabled          bool                       `json:"enabled,omitempty"`
}

// FileUploadInfo 文件上传配置
type FileUploadInfo struct {
	FieldName    string   `json:"field_name"`
	AllowedTypes []string `json:"allowed_types"`
	MaxSize      int64    `json:"max_size"`
}

// ServerInfo 提供用于外部展示的服务信息快照
type ServerInfo struct {
	ServerName    string     `json:"server_name"`
	ServerVersion string     `json:"server_version"`
	Host          string     `json:"host"`
	Port          int        `json:"port"`
	Mode          string     `json:"mode"`
	EndpointName  string     `json:"endpoint_name"`
	EndpointVer   string     `json:"endpoint_version"`
	BaseURL       string     `json:"base_url"`
	GatewayURL    string     `json:"gateway_url"`
	DocPath       string     `json:"doc_path"`
	Tools         []ToolInfo `json:"tools,omitempty"`
}

// NewServer creates a new MCP server instance with the provided configuration.
// It initializes the server with the given parser and requester, and sets up
// authentication if enabled in the configuration.
func NewServer(cfg *config.InstanceConfig, p parser.Parser, requester *requester.HTTPRequester) *Server {
	srv, err := buildServer(cfg, p, requester)
	if err != nil {
		logger.Fatal("Failed to create server", zap.Error(err))
	}
	return srv
}

func buildServer(cfg *config.InstanceConfig, p parser.Parser, requester *requester.HTTPRequester) (*Server, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if p == nil {
		return nil, fmt.Errorf("parser cannot be nil")
	}
	if requester == nil {
		return nil, fmt.Errorf("requester cannot be nil")
	}

	mcpServer := mcpserver.NewMCPServer(
		cfg.Server.Name,
		cfg.Server.Version,
	)

	srv := &Server{
		config:    cfg,
		parser:    p,
		mcp:       mcpServer,
		requester: requester,
	}

	if cfg.AppAuth != nil && cfg.AppAuth.Enabled {
		if err := srv.setupAuth(); err != nil {
			return nil, fmt.Errorf("failed to setup authentication: %w", err)
		}
	}

	// Initialize handlers
	srv.handler = handler.NewHandler(srv.auth)
	srv.tool = tool.NewHandler(srv.auth != nil)

	if err := srv.setupTools(); err != nil {
		return nil, fmt.Errorf("failed to setup tools: %w", err)
	}

	return srv, nil
}

func (s *Server) setupAuth() error {
	authService, err := auth.NewService(s.config.AppAuth, config.DB())
	if err != nil {
		return fmt.Errorf("failed to create auth service: %w", err)
	}

	s.auth = authService
	return nil
}

// Module provides the MCP server dependencies
var Module = fx.Module("mcp_server",
	fx.Provide(
		buildServer,
	),
)
