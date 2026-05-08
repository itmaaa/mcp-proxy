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

					// srv.Start 一旦成功 listen 就会进入阻塞 Serve 循环，所以
					// 必须放到后台 goroutine；通过 srv.Ready() 同步等到"已就
					// 绪"事件，端口绑定失败时会从 startErrCh 拿到错误并冒泡
					// 回 fx OnStart，再回到 POST handler 给客户端 5xx。
					startErrCh := make(chan error, 1)
					go func() {
						startErrCh <- srv.Start(appCtx)
					}()

					select {
					case <-srv.Ready():
						// 端口绑定成功，注册到 registry；运行期错误交由后台
						// goroutine 处理（移除 registry 条目即可，fx.App 此
						// 时已 Start 完成，主动 Stop 不属于这里的职责）。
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
						// Ready 之前就退出 = 启动失败（多半是端口冲突）。
						// fx 在 OnStart 失败时不会调用本 hook 的 OnStop，必须
						// 手动 cancel 以避免 appCtx 泄漏。
						cancel()
						logger.Error("endpoint 启动失败",
							zap.String("name", instanceCfg.Endpoint.Name),
							zap.String("host", instanceCfg.Server.Host),
							zap.Int("port", instanceCfg.Server.Port),
							zap.Error(err))
						return err
					case <-ctx.Done():
						// fx 的 startCtx 超时（默认 10s）。同样需要手动 cancel
						// appCtx，把后台 srv.Start 也拉下来。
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

// StartFXApp 在 10s 超时内启动给定的 fx.App。OnStart hook 同步完成端口
// 绑定与 registry 注册，因此本方法返回 nil 即表示 endpoint 端口已 listen
// 成功；返回 error 则代表 endpoint 启动失败（端口冲突、配置错误等），
// 调用方应将错误透传给 HTTP handler 让客户端立刻看到失败原因。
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
