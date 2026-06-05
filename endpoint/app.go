package endpoint

import (
	"context"
	"fmt"
	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/parser"
	"mcp-proxy/registry"
	"mcp-proxy/requester"
	"mcp-proxy/server"
	"time"

	"go.uber.org/fx"
	"go.uber.org/zap"
)

// CreateFXApp builds an fx.App for one MCP endpoint. The lifecycle hook
// registers the endpoint synchronously so the registry count is accurate
// before the main goroutine reads it. Only srv.Start (which blocks) runs
// in a goroutine so all endpoint instances start in parallel.
func CreateFXApp(instanceCfg *config.InstanceConfig) (*fx.App, error) {
	if instanceCfg.Server.Mode == config.ServerModeSTDIO {
		instanceCfg.Logging.DisableConsole = true
	}

	var app *fx.App
	app = fx.New(
		fx.NopLogger,
		parser.Module,
		server.Module,
		requester.Module,
		fx.Provide(func() *config.InstanceConfig { return instanceCfg }),
		fx.Invoke(func(lc fx.Lifecycle, srv *server.Server) {
			appCtx, cancel := context.WithCancel(context.Background())
			lc.Append(fx.Hook{
				OnStart: func(ctx context.Context) error {
					logger.Info("启动 FX 应用实例",
						zap.String("name", instanceCfg.Endpoint.Name),
						zap.String("endpoint_version", instanceCfg.Endpoint.Version),
						zap.String("server_version", instanceCfg.Server.Version),
						zap.String("host", instanceCfg.Server.Host),
						zap.String("mode", string(instanceCfg.Server.Mode)),
						zap.Int("port", instanceCfg.Server.Port))

					// srv.Start blocks after listening; Ready lets OnStart fail fast on bind errors.
					startErrCh := make(chan error, 1)
					go func() {
						startErrCh <- srv.Start(appCtx)
					}()

					select {
					case <-srv.Ready():
						// Bind succeeded; runtime errors are handled by the background goroutine.
						registry.Global.AddOrReplace(srv, instanceCfg, app)
						go func() {
							if err := <-startErrCh; err != nil {
								logger.Error("服务器实例退出",
									zap.String("name", instanceCfg.Endpoint.Name),
									zap.Error(err))
								registry.Global.RemoveByService(instanceCfg.Endpoint.Name)
							}
						}()
						return nil
					case err := <-startErrCh:
						// Failure before Ready is a startup failure; cancel because OnStop will not run.
						cancel()
						logger.Error("endpoint 启动失败",
							zap.String("name", instanceCfg.Endpoint.Name),
							zap.String("host", instanceCfg.Server.Host),
							zap.Int("port", instanceCfg.Server.Port),
							zap.Error(err))
						return err
					case <-ctx.Done():
						// Start timed out; cancel the background srv.Start as well.
						cancel()
						return ctx.Err()
					}
				},
				OnStop: func(ctx context.Context) error {
					cancel()
					registry.Global.RemoveByService(instanceCfg.Endpoint.Name)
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

// StartFXApp starts an endpoint app and returns only after the port is ready
// or startup failed.
func StartFXApp(app *fx.App, name string) error {
	startCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Start(startCtx); err != nil {
		return fmt.Errorf("start endpoint %q: %w", name, err)
	}
	return nil
}

func StopFXApp(ctx context.Context, name string) error {
	entry := registry.Global.RemoveByService(name)
	if entry == nil || entry.App == nil {
		return nil
	}
	return entry.App.Stop(ctx)
}
