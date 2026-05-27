package endpoint

import (
	"context"
	"sync"
	"time"

	"go.uber.org/zap"

	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/registry"
)

// reloadPortDrainGrace 是 reload 时 Stop 完到 Start 之间的等待时间。
// fx.App.Stop 返回 ≠ TCP listener 已经真正关闭——OnStop hook 只 cancel
// 了 ctx,server goroutine 还在做 http.Server.Shutdown(等 in-flight 请
// 求耗尽)。在这个窗口里直接重新 bind 同一端口会撞上"Only one usage of
// each socket address"。粗暴 sleep 几秒等端口完全释放,简单且有效。
const reloadPortDrainGrace = 5 * time.Second

// startLocks provides per-endpoint mutexes to prevent concurrent start/reload
// for the same endpoint name, which could otherwise lead to leaked apps.
var startLocks sync.Map

func lockStart(name string) func() {
	m, _ := startLocks.LoadOrStore(name, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// StartAll loads all enabled endpoints from DB and starts them.
func StartAll() {
	instanceConfigs := ToInstanceConfigs()
	for idx, instanceCfg := range instanceConfigs {
		logger.Info("加载 FX 应用实例",
			zap.Int("index", idx),
			zap.String("name", instanceCfg.Endpoint.Name),
			zap.String("endpoint_version", instanceCfg.Endpoint.Version),
			zap.String("server_version", instanceCfg.Server.Version),
			zap.String("host", instanceCfg.Server.Host),
			zap.String("mode", string(instanceCfg.Server.Mode)),
			zap.Int("port", instanceCfg.Server.Port))
		_ = StartEndpoint(instanceCfg)
	}
}

// StartEndpoint creates and starts an MCP endpoint from its instance config.
func StartEndpoint(instanceCfg *config.InstanceConfig) error {
	app, err := CreateFXApp(instanceCfg)
	if err != nil {
		logger.Error("endpoint 初始化失败，已跳过",
			zap.String("name", instanceCfg.Endpoint.Name),
			zap.String("endpoint_version", instanceCfg.Endpoint.Version),
			zap.String("host", instanceCfg.Server.Host),
			zap.String("mode", string(instanceCfg.Server.Mode)),
			zap.Int("port", instanceCfg.Server.Port),
			zap.String("base_url", instanceCfg.Endpoint.BaseURL),
			zap.String("gateway_url", instanceCfg.Endpoint.GatewayURL),
			zap.String("doc_path", instanceCfg.Endpoint.DocPath),
			zap.Error(err))
		return err
	}
	return StartFXApp(app, instanceCfg.Endpoint.Name)
}

// StartEndpointByName loads the latest DB config for name and starts it.
func StartEndpointByName(name string) error {
	instanceCfg, enabled, err := LoadInstanceConfigByName(name)
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	return StartEndpoint(instanceCfg)
}

// StopEndpoint removes and stops a running endpoint by name.
func StopEndpoint(ctx context.Context, name string) error {
	return StopFXApp(ctx, name)
}

// ReloadEndpoint stops the endpoint, clears its swagger cache, and re-starts it.
func ReloadEndpoint(ctx context.Context, name string) error {
	defer lockStart(name)()
	if err := StopEndpoint(ctx, name); err != nil {
		return err
	}
	// Stop 返回 ≠ 端口已释放,见 reloadPortDrainGrace 注释。
	time.Sleep(reloadPortDrainGrace)
	return StartEndpointByName(name)
}

// SetEndpointEnabled starts or stops an endpoint based on the enabled flag.
func SetEndpointEnabled(ctx context.Context, name string, enabled bool) error {
	if enabled {
		defer lockStart(name)()
		if existing := registry.Global.FindByService(name); existing != nil && existing.App != nil {
			return nil
		}
		return StartEndpointByName(name)
	}
	return StopEndpoint(ctx, name)
}

// DeleteEndpoint stops a running endpoint (DB record is deleted separately).
func DeleteEndpoint(ctx context.Context, name string) error {
	return StopEndpoint(ctx, name)
}
