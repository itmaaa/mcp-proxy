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

// Start runs the configured transport and blocks until ctx is cancelled or the
// server fails. HTTP/SSE bind synchronously so startup errors surface to fx.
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

// Ready closes once the transport is usable. Bind failures leave it open.
func (s *Server) Ready() <-chan struct{} {
	return s.readyCh
}

// signalReady closes readyCh once.
func (s *Server) signalReady() {
	s.readyOnce.Do(func() { close(s.readyCh) })
}

func (s *Server) Restart() {
	// Rebuild the MCP instance before re-registering tools.
	s.mcp = mcpserver.NewMCPServer(s.config.Server.Name, s.config.Server.Version)
	if err := s.setupTools(); err != nil {
		logger.Error("Reload setup tools failed", zap.Error(err))
		return
	}
	// Only HTTP/SSE have a live HTTP server to swap.
	switch s.config.Server.Mode {
	case config.ServerModeHTTP:
		s.restartHTTPServer("HTTP")
	case config.ServerModeSSE:
		s.restartHTTPServer("SSE")
	}
}

// startHTTPServer binds before signaling readiness, then serves until shutdown.
func (s *Server) startHTTPServer(ctx context.Context, mode string) error {
	ln, err := net.Listen("tcp", s.addr())
	if err != nil {
		return fmt.Errorf("bind %s failed: %w", s.addr(), err)
	}

	mcpHandler := s.newMCPHandler(mode)
	// Mount the MCP transport under the project HTTP middleware.
	httpSrv := s.newHTTPServer(mcpHandler)
	// Keep the server reference for later hot reload.
	s.httpSrv = httpSrv

	// Bind succeeded; callers can now treat the endpoint as ready.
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
	newSrv := s.newHTTPServer(mcpHandler)
	old := s.httpSrv
	s.httpSrv = newSrv
	// Shut down the old instance after swapping the reference.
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
	// STDIO has no port binding phase.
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
