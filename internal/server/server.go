// Package server provides the core MCP (Model Control Protocol) server implementation.
package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"mcp-proxy/internal/auth"
	"mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/parser"
	"mcp-proxy/internal/requester"
	"mcp-proxy/internal/server/handler"
	"mcp-proxy/internal/server/tool"
	"mcp-proxy/internal/utils"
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

// Info 返回当前服务器信息快照（不含工具列表）
func (s *Server) Info() ServerInfo {
	return ServerInfo{
		ServerName:    s.config.Server.Name,
		ServerVersion: s.config.Server.Version,
		Host:          s.config.Server.Host,
		Port:          s.config.Server.Port,
		Mode:          string(s.config.Server.Mode),
		EndpointName:  s.config.EndpointConfig.Name,
		EndpointVer:   s.config.EndpointConfig.Version,
		BaseURL:       s.config.EndpointConfig.BaseURL,
		GatewayURL:    s.config.EndpointConfig.GatewayURL,
		DocPath:       s.config.EndpointConfig.DocPath,
	}
}

// ListTools 返回工具列表快照
func (s *Server) ListTools() []ToolInfo {
	routes := s.parser.GetRouteTools()
	// 读取路径启用状态（按服务名+path），若 DB 不可用则全部为 false
	enabledMap := s.loadPathEnabledMap()
	tools := make([]ToolInfo, 0, len(routes))
	for _, rt := range routes {
		fullURL := utils.JoinURLPath(s.config.EndpointConfig.BaseURL, rt.RouteConfig.Path)
		gatewayURL := ""
		if strings.TrimSpace(s.config.EndpointConfig.GatewayURL) != "" {
			gatewayURL = utils.JoinURLPath(s.config.EndpointConfig.GatewayURL, rt.RouteConfig.Path)
		}
		hasBody := rt.RouteConfig.Method == "POST" || rt.RouteConfig.Method == "PUT" || rt.RouteConfig.Method == "PATCH"
		var fu *FileUploadInfo
		if rt.RouteConfig.MethodConfig.FileUpload != nil {
			fu = &FileUploadInfo{
				FieldName:    rt.RouteConfig.MethodConfig.FileUpload.FieldName,
				AllowedTypes: rt.RouteConfig.MethodConfig.FileUpload.AllowedTypes,
				MaxSize:      rt.RouteConfig.MethodConfig.FileUpload.MaxSize,
			}
		}
		tools = append(tools, ToolInfo{
			Name:             rt.Tool.Name,
			Description:      rt.Tool.Description,
			Method:           rt.RouteConfig.Method,
			Path:             rt.RouteConfig.Path,
			FullURL:          fullURL,
			GatewayURL:       gatewayURL,
			RouteDescription: rt.RouteConfig.Description,
			Headers:          rt.RouteConfig.Headers,
			Parameters:       rt.RouteConfig.Parameters,
			QueryParams:      rt.RouteConfig.MethodConfig.QueryParams,
			BodyFields:       rt.RouteConfig.MethodConfig.BodyFields,
			FormFields:       rt.RouteConfig.MethodConfig.FormFields,
			FileUpload:       fu,
			HasRequestBody:   hasBody,
			Enabled:          enabledMap[rt.RouteConfig.Path],
		})
	}
	return tools
}

// loadPathEnabledMap returns the SwaggerPath rows for this server's service
// indexed by path. The boolean value is the row's Enabled flag. Returns an
// empty map (not nil) when the DB is unavailable so callers can use
// `len(map) == 0` to detect "no DB constraint" vs "DB says everything off".
func (s *Server) loadPathEnabledMap() map[string]bool {
	out := map[string]bool{}
	db := config.DB()
	if db == nil {
		return out
	}
	var rows []appModels.SwaggerPath
	_ = db.Where("service_name = ?", s.config.EndpointConfig.Name).Find(&rows).Error
	for _, r := range rows {
		out[r.Path] = r.Enabled
	}
	return out
}

func (s *Server) setupTools() error {
	if err := s.parser.Init(s.config); err != nil {
		return fmt.Errorf("failed to initialize parser: %w", err)
	}

	routes := s.parser.GetRouteTools()
	// 仅为启用状态的路径注册工具
	enabledMap := s.loadPathEnabledMap()
	for _, route := range routes {
		// When the DB has any rows for this service we honor them: a path is
		// only registered if its row is explicitly enabled. When the DB is
		// unavailable (empty map) we fall back to registering everything.
		if len(enabledMap) > 0 && !enabledMap[route.RouteConfig.Path] {
			continue
		}
		tool := route.Tool
		executor, err := s.requester.BuildRouteExecutor(route.RouteConfig)
		if err != nil {
			logger.Error("Failed to build route executor", zap.String("tool", tool.Name), zap.Error(err))
			continue
		}

		s.mcp.AddTool(tool, s.tool.CreateHandler(&tool, executor))
	}
	return nil
}

// ReloadToolsFromDB 重新构建 MCPServer 工具集合并在 HTTP/SSE 模式下热重启监听
func (s *Server) ReloadToolsFromDB() {
	// 重建 MCP 实例
	s.mcp = mcpserver.NewMCPServer(s.config.Server.Name, s.config.Server.Version)
	if err := s.setupTools(); err != nil {
		logger.Error("Reload setup tools failed", zap.Error(err))
		return
	}
	// 仅 HTTP/SSE 需要热重启
	switch s.config.Server.Mode {
	case config.ServerModeHTTP:
		s.restartHTTP("HTTP")
	case config.ServerModeSSE:
		s.restartHTTP("SSE")
	}
}

// addr returns the host:port string for the configured server.
func (s *Server) addr() string {
	return fmt.Sprintf("%s:%d", s.config.Server.Host, s.config.Server.Port)
}

// newMCPHandler builds the underlying MCP transport handler for the given mode
// ("SSE" or "HTTP"). Other modes fall back to the streamable HTTP transport.
func (s *Server) newMCPHandler(mode string) http.Handler {
	if mode == "SSE" {
		return mcpserver.NewSSEServer(s.mcp)
	}
	return mcpserver.NewStreamableHTTPServer(s.mcp)
}

// newHTTPServer wraps an MCP transport handler with the project HTTP middleware
// chain and binds it to the configured address.
func (s *Server) newHTTPServer(base http.Handler) *http.Server {
	return &http.Server{
		Addr:    s.addr(),
		Handler: s.handler.CreateHTTPHandler(base),
	}
}

func (s *Server) restartHTTP(mode string) {
	// 将 handler 和新 server（先创建并赋值引用）
	newSrv := s.newHTTPServer(s.newMCPHandler(mode))
	old := s.httpSrv
	s.httpSrv = newSrv
	// 再优雅关闭旧实例，释放端口
	if old != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		_ = old.Shutdown(ctx)
		cancel()
	}
	go func() {
		logger.Info("HTTP Server reload ListenAndServe",
			zap.String("name", s.config.EndpointConfig.Name),
			zap.String("mode", mode),
			zap.String("address", newSrv.Addr),
		)
		if err := newSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error after reload", zap.Error(err))
		}
	}()
}

func (s *Server) ServeSSE(ctx context.Context) error {
	logger.Info("Starting SSE server")
	return s.serveHTTP(ctx, "SSE")
}

func (s *Server) ServeHTTP(ctx context.Context) error {
	//logger.Info("Starting HTTP server")
	//将StreamableHTTPServer作为一个http.Handler挂载到另一个http server上，在这个路由器上方便扩展性
	return s.serveHTTP(ctx, "HTTP")
}

func (s *Server) serveHTTP(ctx context.Context, mode string) error {
	httpSrv := s.newHTTPServer(s.newMCPHandler(mode))
	// 保存引用，便于后续热重载
	s.httpSrv = httpSrv

	// Channel for server errors
	errChan := make(chan error, 1)

	// Start server in a goroutine
	go func() {
		logger.Info("HTTP Server start ListenAndServe",
			zap.String("name", s.config.EndpointConfig.Name),
			zap.String("mode", mode),
			zap.String("address", httpSrv.Addr),
		)

		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- fmt.Errorf("server error: %w", err)
		}
	}()

	// Wait for context cancellation or server error
	select {
	case <-ctx.Done():
		logger.Info("HTTP Server stop ListenAndServe",
			zap.String("name", s.config.EndpointConfig.Name),
			zap.String("mode", mode),
			zap.String("address", httpSrv.Addr),
		)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("server shutdown error: %w", err)
		}
		return nil

	case err := <-errChan:
		return err
	}
}

func (s *Server) ServeSTDIO(ctx context.Context) error {
	logger.Info("Starting STDIO server")
	stdioServer := mcpserver.NewStdioServer(s.mcp)
	return stdioServer.Listen(ctx, os.Stdin, os.Stdout)
}

// Start starts the server in the configured mode (SSE, HTTP, or STDIO).
// It returns an error if the server fails to start or encounters an error
// during operation.
func (s *Server) Start(ctx context.Context) error {
	//logger.Info("Starting server",
	//	zap.String("mode", string(s.config.Server.Mode)),
	//	zap.String("version", s.config.Server.Version),
	//)

	switch s.config.Server.Mode {
	case config.ServerModeSSE:
		return s.ServeSSE(ctx)
	case config.ServerModeHTTP:
		return s.ServeHTTP(ctx)
	case config.ServerModeSTDIO:
		return s.ServeSTDIO(ctx)
	default:
		return fmt.Errorf("unsupported server mode: %s", s.config.Server.Mode)
	}
}

// Module provides the MCP server dependencies
var Module = fx.Module("mcp_server",
	fx.Provide(
		buildServer,
	),
)
