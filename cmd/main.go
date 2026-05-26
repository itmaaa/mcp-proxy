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

	// 启动主进程 HTTP 服务，提供聚合接口
	dashboardSrv := startDashboardServer()

	// 启动上游健康探测后台 goroutine,30s 一轮(详见 endpoint/healthprobe.go)。
	// 必须在 dashboard 启动后再起,否则首次探测的写回时点 dashboard 还
	// 没就绪,无功——不过等一下 ticker 也无所谓。
	healthProbe := endpoint.NewHealthProbe(0, 0)
	healthProbe.Start(context.Background())

	// 等待中断信号
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	// 优雅关闭聚合服务
	{
		ctx, cancel := context.WithTimeout(context.Background(), dashboardShutdownTimeout)
		defer cancel()
		_ = dashboardSrv.Shutdown(ctx)
	}

	// 停掉健康探测,等当前一轮收尾。Stop 内部 cancel + WaitGroup 等待,
	// 不会比 endpointShutdownTimeout 更慢,所以放这里串行最简单。
	healthProbe.Stop()

	// 优雅关闭所有应用（各自内部会关闭其 HTTP/SSE/STDIO 服务）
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

// 启动主进程 HTTP 服务，暴露聚合接口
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

	// Prometheus 指标暴露在 /metrics——mcp_proxy_upstream_*（自定义）
	// 加 client_golang 默认的 go_* / process_* runtime 指标。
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
