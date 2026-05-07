package server

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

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

func (s *Server) ServeSSE(ctx context.Context) error {
	logger.Info("Starting SSE server")
	return s.serveHTTP(ctx, "SSE")
}

func (s *Server) ServeHTTP(ctx context.Context) error {
	//logger.Info("Starting HTTP server")
	//将StreamableHTTPServer作为一个http.Handler挂载到另一个http server上，在这个路由器上方便扩展性
	return s.serveHTTP(ctx, "HTTP")
}

func (s *Server) ServeSTDIO(ctx context.Context) error {
	logger.Info("Starting STDIO server")
	stdioServer := mcpserver.NewStdioServer(s.mcp)
	return stdioServer.Listen(ctx, os.Stdin, os.Stdout)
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
