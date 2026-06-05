package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mcp-proxy/config"
	"mcp-proxy/endpoint"
	"mcp-proxy/logger"
	"mcp-proxy/metrics"
	"mcp-proxy/registry"
	"mcp-proxy/web"

	"github.com/spf13/pflag"
	"go.uber.org/zap"
)

const (
	dashboardShutdownTimeout = 5 * time.Second
	endpointShutdownTimeout  = 10 * time.Second
	defaultDashboardHost     = "0.0.0.0"
	defaultDashboardPort     = 18081
)

func main() {
	// Initialize all command-line flags
	// Early-parse only --version so it works even before config.Load registers other flags.
	// We tolerate unknown flags here because --config is registered later inside config.Load.
	showVersion := pflag.BoolP("version", "v", false, "Show version information")
	pflag.CommandLine.ParseErrorsWhitelist.UnknownFlags = true
	pflag.Parse()
	pflag.CommandLine.ParseErrorsWhitelist.UnknownFlags = false
	if *showVersion {
		fmt.Println(config.GetVersionInfo())
		os.Exit(0)
	}

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Initialize logger
	if err := logger.InitLogger(&cfg.Logging); err != nil {
		log.Fatalf("Failed to initialize logger: %v", err)
	}

	endpoint.StartAll()

	logger.Info("MCP PROXY SERVER STARTED", zap.Int("FX APP NUMBERS:", len(registry.Global.List())))

	// Start the dashboard HTTP server.
	dashboardSrv := startDashboardServer()

	// Start health probing after the dashboard is ready to receive probe updates.
	healthProbe := endpoint.NewHealthProbe(0, 0)
	healthProbe.Start(context.Background())

	// Wait for shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	// Stop the dashboard first so it no longer accepts mutations.
	{
		ctx, cancel := context.WithTimeout(context.Background(), dashboardShutdownTimeout)
		defer cancel()
		_ = dashboardSrv.Shutdown(ctx)
	}

	// Stop health probing before shutting down endpoint apps.
	healthProbe.Stop()

	// Stop all endpoint apps.
	for i, entry := range registry.Global.List() {
		if entry == nil || entry.App == nil {
			continue
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), endpointShutdownTimeout)
		defer cancel()

		if err := entry.App.Stop(shutdownCtx); err != nil {
			logger.Error("关闭 FX 应用失败",
				zap.Int("index", i),
				zap.Error(err))
		}
	}

	logger.Warn("MCP PROXY SERVER EXITED")
}

// startDashboardServer exposes the dashboard and aggregate APIs.
func startDashboardServer() *http.Server {
	host := config.Cfg.Server.Host
	if host == "" {
		host = defaultDashboardHost
	}
	port := config.Cfg.Server.Port
	if port == 0 {
		port = defaultDashboardPort
	}
	addr := fmt.Sprintf("%s:%d", host, port)

	mux := http.NewServeMux()
	web.RegisterEndpointsAPI(mux)
	web.RegisterToolsAPI(mux)
	web.RegisterAppClientsAPI(mux)
	web.RegisterServersAPI(mux)
	web.RegisterAdminAPI(mux)
	web.RegisterOpenAPIDocs(mux)
	web.RegisterWebAssets(mux)

	// Register auth token route if AppAuth is enabled
	web.RegisterAuthTokenAPI(mux)

	// /metrics exposes custom upstream metrics plus the default Go/process collectors.
	metrics.RegisterMetricsAPI(mux)

	httpSrv := &http.Server{
		Addr:    addr,
		Handler: web.AdminGuard(mux),
	}

	go func() {
		logger.Info("Dashboard server started",
			zap.String("addr", addr),
			zap.String("endpoint", "/mcp/servers"),
			zap.String("metrics", "/metrics"))
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("Dashboard server error", zap.Error(err))
		}
	}()

	return httpSrv
}
