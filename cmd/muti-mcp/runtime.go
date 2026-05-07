package main

import (
	"context"
	"runtime/debug"
	"time"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	"mcp-proxy/internal/parser"
	"mcp-proxy/internal/registry"
	"mcp-proxy/internal/requester"
	"mcp-proxy/internal/server"
	"go.uber.org/fx"
	"go.uber.org/zap"
)

// endpointRuntimeController orchestrates the lifecycle of per-endpoint FX apps.
// It is the bridge between the web API (which mutates DB rows) and the live
// MCP server processes registered in the ServerRegistry.
type endpointRuntimeController struct {
	cfg *config.Config
	reg *registry.ServerRegistry
}

func newEndpointRuntimeController(cfg *config.Config, reg *registry.ServerRegistry) *endpointRuntimeController {
	return &endpointRuntimeController{cfg: cfg, reg: reg}
}

func (c *endpointRuntimeController) startEndpointConfig(cfg *config.InstanceConfig) error {
	app, err := createEndpointApp(cfg, c.reg)
	if err != nil {
		logger.Error("endpoint 初始化失败，已跳过",
			zap.String("name", cfg.EndpointConfig.Name),
			zap.String("endpoint_version", cfg.EndpointConfig.Version),
			zap.String("host", cfg.Server.Host),
			zap.String("mode", string(cfg.Server.Mode)),
			zap.Int("port", cfg.Server.Port),
			zap.String("base_url", cfg.EndpointConfig.BaseURL),
			zap.String("gateway_url", cfg.EndpointConfig.GatewayURL),
			zap.String("doc_path", cfg.EndpointConfig.DocPath),
			zap.Error(err))
		return err
	}
	return startFXApp(app, cfg.EndpointConfig.Name)
}

func (c *endpointRuntimeController) startEndpointByName(name string) error {
	cfg, enabled, err := c.cfg.LoadInstanceConfigByName(name)
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	return c.startEndpointConfig(cfg)
}

func (c *endpointRuntimeController) stopEndpoint(ctx context.Context, name string) error {
	entry := c.reg.RemoveByService(name)
	if entry == nil || entry.App == nil {
		return nil
	}
	if err := entry.App.Stop(ctx); err != nil {
		return err
	}
	return nil
}

func (c *endpointRuntimeController) ReloadEndpoint(ctx context.Context, name string) error {
	if err := c.stopEndpoint(ctx, name); err != nil {
		return err
	}
	return c.startEndpointByName(name)
}

func (c *endpointRuntimeController) SetEndpointEnabled(ctx context.Context, name string, enabled bool) error {
	if enabled {
		if existing := c.reg.FindByService(name); existing != nil && existing.App != nil {
			return nil
		}
		return c.startEndpointByName(name)
	}
	return c.stopEndpoint(ctx, name)
}

func (c *endpointRuntimeController) DeleteEndpoint(ctx context.Context, name string) error {
	return c.stopEndpoint(ctx, name)
}

// createEndpointApp builds an fx.App for one MCP endpoint. The lifecycle hook
// starts the server in a goroutine so all endpoint instances start in parallel.
func createEndpointApp(cfg *config.InstanceConfig, reg *registry.ServerRegistry) (*fx.App, error) {
	// Override disable_console setting if server mode is stdio
	if cfg.Server.Mode == config.ServerModeSTDIO {
		cfg.Logging.DisableConsole = true
	}

	// Create app with dependencies
	var app *fx.App
	app = fx.New(
		fx.NopLogger,
		parser.Module,
		server.Module,
		requester.Module,
		// Config Provider
		fx.Provide(func() *config.InstanceConfig { return cfg }),
		fx.Provide(func() *config.EndpointConfig { return &cfg.EndpointConfig }),
		// 注册到主进程的注册表
		fx.Provide(func() *registry.ServerRegistry { return reg }),
		fx.Invoke(func(lc fx.Lifecycle, srv *server.Server, r *registry.ServerRegistry) {
			appCtx, cancel := context.WithCancel(context.Background())
			lc.Append(fx.Hook{
				OnStart: func(ctx context.Context) error {
					go func() {
						logger.Info("启动 FX 应用实例",
							zap.String("name", cfg.EndpointConfig.Name),
							zap.String("endpoint_version", cfg.EndpointConfig.Version),
							zap.String("server_version", cfg.Server.Version),
							zap.String("host", cfg.Server.Host),
							zap.String("mode", string(cfg.Server.Mode)),
							zap.Int("port", cfg.Server.Port))

						// 加入注册表
						r.AddOrReplace(srv, cfg, app)

						if err := srv.Start(appCtx); err != nil {
							logger.Error("服务器实例退出",
								zap.String("name", cfg.EndpointConfig.Name),
								zap.Error(err))
							r.RemoveByService(cfg.EndpointConfig.Name)
						}
					}()
					return nil
				},
				OnStop: func(ctx context.Context) error {
					cancel()
					r.RemoveByService(cfg.EndpointConfig.Name)
					return nil
				},
			})
		}),
	)

	if err := app.Err(); err != nil {
		return nil, err
	}
	return app, nil
}

// startFXApp starts the given fx.App with a bounded timeout and installs a
// panic recoverer for whatever runs after fx hands control back to user code.
func startFXApp(app *fx.App, name string) error {
	startCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Start(startCtx); err != nil {
		return err
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("Application panic recovered",
					zap.String("name", name),
					zap.Any("error", r),
					zap.String("stack", string(debug.Stack())))
			}
		}()
		<-app.Done()
	}()
	return nil
}
