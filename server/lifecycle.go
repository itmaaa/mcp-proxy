package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"

	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/server/handler"

	mcpserver "github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

// Start 在配置的模式下启动服务并阻塞直到 ctx 取消或服务出错。
//
// 同步语义（重要）：
//   - HTTP / SSE 模式下 net.Listen 在本 goroutine 内同步完成，失败时
//     Start 立即返回 error，且 Ready() 通道不会关闭；
//   - listen 成功后 Ready() 通道关闭，之后 Serve 在后台 goroutine 内
//     运行，本方法继续阻塞等待 ctx.Done() 或运行期错误；
//   - STDIO 模式没有端口绑定，进入读循环前立即关闭 Ready()。
//
// 这套约定让 fx OnStart hook 能够区分"绑定失败"和"绑定成功后的运行
// 错误"，避免端口冲突这种立即性错误变成静默 200 OK。
func (s *Server) Start(ctx context.Context) error {
	switch s.config.Server.Mode {
	case config.ServerModeSSE:
		return s.startHTTPServer(ctx, "SSE")
	case config.ServerModeHTTP:
		return s.startHTTPServer(ctx, "HTTP")
	case config.ServerModeSTDIO:
		return s.ServeSTDIO(ctx)
	default:
		return fmt.Errorf("unsupported server mode: %s", s.config.Server.Mode)
	}
}

// Ready 返回一个一次性通道，在 net.Listen 成功（HTTP/SSE 模式）或进入
// STDIO 读循环前关闭。listen 失败时通道永远不会关闭，调用方应同时监听
// Start 的返回错误。
func (s *Server) Ready() <-chan struct{} {
	return s.readyCh
}

// signalReady 关闭 readyCh，幂等。
func (s *Server) signalReady() {
	s.readyOnce.Do(func() { close(s.readyCh) })
}

func (s *Server) Restart() {
	// 重建 MCP 实例
	s.mcp = mcpserver.NewMCPServer(s.config.Server.Name, s.config.Server.Version)
	if err := s.setupTools(); err != nil {
		logger.Error("Reload setup tools failed", zap.Error(err))
		return
	}
	// 仅 HTTP/SSE 需要热重启
	switch s.config.Server.Mode {
	case config.ServerModeHTTP:
		s.restartHTTPServer("HTTP")
	case config.ServerModeSSE:
		s.restartHTTPServer("SSE")
	}
}

// startHTTPServer 同步执行 net.Listen，listen 成功后通过 signalReady
// 通知外部"已就绪"，再用 http.Server.Serve 进入运行循环。listen 失败
// 时立即返回 error，调用方（Start 的 goroutine）能把错误同步抛回 fx
// OnStart hook。
func (s *Server) startHTTPServer(ctx context.Context, mode string) error {
	ln, err := net.Listen("tcp", s.addr())
	if err != nil {
		return fmt.Errorf("bind %s failed: %w", s.addr(), err)
	}

	mcpHandler := s.newMCPHandler(mode)
	//将StreamableHTTPServer作为一个http.Handler挂载到另一个http server上，在这个路由器上方便扩展性
	httpSrv := s.newHTTPServer(mcpHandler)
	// 保存引用，便于后续热重载
	s.httpSrv = httpSrv

	// listen 已成功，对外发"就绪"信号
	s.signalReady()

	errChan := make(chan error, 1)

	// Start server in a goroutine
	go func() {
		logger.Info("HTTP Server start Serve",
			zap.String("name", s.config.Endpoint.Name),
			zap.String("mode", mode),
			zap.String("address", ln.Addr().String()),
		)
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errChan <- fmt.Errorf("server error: %w", err)
		}
	}()

	// Wait for context cancellation or server error
	select {
	case <-ctx.Done():
		logger.Info("HTTP Server stop Serve",
			zap.String("name", s.config.Endpoint.Name),
			zap.String("mode", mode),
			zap.String("address", ln.Addr().String()),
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

func (s *Server) restartHTTPServer(mode string) {
	mcpHandler := s.newMCPHandler(mode)
	//将StreamableHTTPServer作为一个http.Handler挂载到另一个http server上，在这个路由器上方便扩展性
	newSrv := s.newHTTPServer(mcpHandler)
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
			zap.String("name", s.config.Endpoint.Name),
			zap.String("mode", mode),
			zap.String("address", newSrv.Addr),
		)
		if err := newSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error after reload", zap.Error(err))
		}
	}()
}

func (s *Server) ServeSTDIO(ctx context.Context) error {
	logger.Info("Starting STDIO server")
	stdioServer := mcpserver.NewStdioServer(s.mcp)
	// STDIO 没有端口绑定动作，对外立即"就绪"
	s.signalReady()
	return stdioServer.Listen(ctx, os.Stdin, os.Stdout)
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
func (s *Server) newHTTPServer(mcpHandler http.Handler) *http.Server {
	return &http.Server{
		Addr:    s.addr(),
		Handler: handler.CreateHTTPHandler(s.auth, mcpHandler),
	}
}
