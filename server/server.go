// Package server provides the core MCP (Model Control Protocol) server implementation.
//
// The package is split across three files:
//   - server.go      — types, construction, dependency-injection wiring
//   - tool.go  — building MCP tools from the parsed swagger and exposing
//     the runtime tool / endpoint information snapshot
//   - lifecycle.go   — Start / ServeXxx entry points, hot-reload, graceful
//     shutdown, and the helpers that build per-mode HTTP servers
package server

import (
	"fmt"
	"mcp-proxy/logger"
	appModels "mcp-proxy/models"
	"mcp-proxy/server/handler"
	"net/http"
	"sync"
	"time"

	"mcp-proxy/auth"
	"mcp-proxy/config"
	"mcp-proxy/parser"
	"mcp-proxy/requester"

	mcpserver "github.com/mark3labs/mcp-go/server"
	"go.uber.org/fx"
	"go.uber.org/zap"
)

// Module provides the MCP server dependencies
var Module = fx.Module("mcp_server",
	fx.Provide(
		buildServer,
	),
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
	requester *requester.HTTPRequester
	auth      *auth.Service
	mcp       *mcpserver.MCPServer
	httpSrv   *http.Server

	// readyCh 在 Start 完成端口绑定（HTTP/SSE 模式 net.Listen 成功后）或
	// 进入 STDIO 读循环前关闭，用来让 fx OnStart hook 同步等到"服务已就
	// 绪"事件，从而把端口绑定失败这种错误冒泡回 HTTP handler。
	// readyOnce 确保 Restart 等场景下多次调用 startHTTPServer 时只 close
	// 一次（向已关闭通道写或重复关闭会 panic）。
	readyCh   chan struct{}
	readyOnce sync.Once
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
		readyCh:   make(chan struct{}),
	}

	if cfg.AppAuth != nil && cfg.AppAuth.Enabled {
		if err := srv.setupAuth(); err != nil {
			return nil, fmt.Errorf("failed to setup authentication: %w", err)
		}
	}

	if err := srv.setupTools(); err != nil {
		return nil, fmt.Errorf("failed to setup tools: %w", err)
	}

	return srv, nil
}

func (s *Server) setupAuth() error {
	authService, err := auth.NewService(s.config.AppAuth)
	if err != nil {
		return fmt.Errorf("failed to create auth service: %w", err)
	}

	s.auth = authService
	return nil
}

func (s *Server) setupTools() error {
	if err := s.parser.Init(s.config); err != nil {
		return fmt.Errorf("failed to initialize parser: %w", err)
	}

	routes := s.parser.GetRouteTools()
	// 仅为启用状态的路径注册工具
	enabledMap := s.LoadEnabledPathMap()
	for _, route := range routes {
		// When the DB has any rows for this service we honor them: a path is
		// only registered if its row is explicitly enabled. When the DB is
		// unavailable (empty map) we fall back to registering everything.
		if len(enabledMap) > 0 && !enabledMap[route.RouteConfig.Path] {
			continue
		}
		t := route.Tool
		executor, err := s.requester.BuildRouteExecutor(route.RouteConfig)
		if err != nil {
			logger.Error("Failed to build route executor", zap.String("tool", t.Name), zap.Error(err))
			continue
		}

		s.mcp.AddTool(t, handler.CreateToolHandler(&t, executor))
	}
	return nil
}

// LoadEnabledPathMap returns the SwaggerPath rows for this server's service
// indexed by path. The boolean value is the row's Enabled flag. Returns an
// empty map (not nil) when the DB is unavailable so callers can use
// `len(map) == 0` to detect "no DB constraint" vs "DB says everything off".
func (s *Server) LoadEnabledPathMap() map[string]bool {
	out := map[string]bool{}
	db := config.MustDB()
	var rows []appModels.SwaggerPath
	_ = db.Where("service_name = ?", s.config.Endpoint.Name).Find(&rows).Error
	for _, r := range rows {
		out[r.Path] = r.Enabled
	}
	return out
}

// Config exposes the server's instance configuration.
func (s *Server) Config() *config.InstanceConfig { return s.config }

// Parser exposes the server's swagger parser.
func (s *Server) Parser() parser.Parser { return s.parser }

// Requester exposes the server's HTTP requester.
func (s *Server) Requester() *requester.HTTPRequester { return s.requester }
