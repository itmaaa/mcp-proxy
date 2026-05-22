package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"mcp-proxy/logger"
	"mcp-proxy/registry"

	"go.uber.org/zap"
)

// HealthProbe 周期性探测每个已注册 endpoint 的上游可达性,把结果写回
// registry entry 上,供 dashboard /mcp/api/endpoints 直接读取——避免把同步
// HTTP 探测放到 dashboard handler 里阻塞响应。
//
// 设计取舍:
//   - 探测的是 base_url + doc_path(swagger spec 路径),理由:reload 时本来
//     就要拉这个,2xx = 上游进程在线;不去探各路由,因为路由对 method/auth
//     都敏感,假阳/假阴都会被放大。
//   - 周期默认 30s,一次 dashboard 打开对应至多一轮老数据,可接受。频率
//     再短上游会被无故打扰。
//   - 探测之间是并发的(每个 endpoint 一个 goroutine),整体一轮的耗时由
//     最慢的那个 endpoint 决定,不会被串行拖到 N×timeout。
//   - 探测客户端使用独立 http.Client(短超时 5s),不复用业务 requester
//     的 transport,以隔离健康检查流量与业务流量的连接池。
type HealthProbe struct {
	interval time.Duration
	timeout  time.Duration
	client   *http.Client

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewHealthProbe 构造健康探测器。interval=0 时使用默认 30s,timeout=0
// 时使用默认 5s。
func NewHealthProbe(interval, timeout time.Duration) *HealthProbe {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HealthProbe{
		interval: interval,
		timeout:  timeout,
		client: &http.Client{
			Timeout: timeout,
		},
	}
}

// Start 在后台 goroutine 里跑探测循环。立刻执行一次首轮探测,之后每
// interval 一次。Stop 调用前 Start 只允许调一次。
func (h *HealthProbe) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	h.cancel = cancel

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		// 首轮立刻探一次,让 dashboard 启动后就能看到状态而不是先看到一片
		// "等待首次探测"灰色。
		h.probeAll(ctx)
		ticker := time.NewTicker(h.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.probeAll(ctx)
			}
		}
	}()
}

// Stop 终止探测循环并等待最后一轮收尾。多次调用安全。
func (h *HealthProbe) Stop() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.wg.Wait()
}

// probeAll 对当前 registry 里所有条目并发触发一次探测。
func (h *HealthProbe) probeAll(ctx context.Context) {
	entries := registry.Global.List()
	if len(entries) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, e := range entries {
		if e == nil || e.Config == nil {
			continue
		}
		wg.Add(1)
		go func(entry *registry.Entry) {
			defer wg.Done()
			h.probeOne(ctx, entry)
		}(e)
	}
	wg.Wait()
}

// probeOne 探测单个 entry。无论结果如何都写一次 ProbeStatus,失败时
// Err 提供一行人类可读摘要(展示在 dashboard tooltip)。
func (h *HealthProbe) probeOne(ctx context.Context, e *registry.Entry) {
	cfg := e.Config
	url, ok := buildProbeURL(cfg.Endpoint.BaseURL, cfg.Endpoint.DocPath)
	if !ok {
		e.SetProbe(registry.ProbeStatus{
			OK:  false,
			At:  time.Now().UTC(),
			Err: "missing base_url or doc_path",
		})
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      err.Error(),
			Duration: time.Since(start),
		})
		return
	}
	req.Header.Set("Accept", "application/json")

	resp, err := h.client.Do(req)
	dur := time.Since(start)
	if err != nil {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      summarizeProbeErr(err),
			Duration: dur,
		})
		logger.Debug("health probe failed",
			zap.String("name", cfg.Endpoint.Name),
			zap.String("url", url),
			zap.Duration("duration", dur),
			zap.Error(err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      fmt.Sprintf("HTTP %d", resp.StatusCode),
			Duration: dur,
		})
		return
	}

	e.SetProbe(registry.ProbeStatus{
		OK:       true,
		At:       time.Now().UTC(),
		Duration: dur,
	})
}

// buildProbeURL 把 base_url + doc_path 拼成完整探测 URL。两端任一为空
// 都视为无法探测。
func buildProbeURL(baseURL, docPath string) (string, bool) {
	b := strings.TrimSpace(baseURL)
	p := strings.TrimSpace(docPath)
	if b == "" || p == "" {
		return "", false
	}
	return strings.TrimRight(b, "/") + "/" + strings.TrimLeft(p, "/"), true
}

// summarizeProbeErr 把 net 包冗长的 error 缩成一行 dashboard 可展示
// 的简短描述。具体类型映射跟 requester.go 里的逻辑保持一致,避免用户
// 在两处看到不同措辞。
func summarizeProbeErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	// Linux: "connection refused"; Windows: "connectex: No connection
	// could be made because the target machine actively refused it"。
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "actively refused"),
		strings.Contains(msg, "WSAECONNREFUSED"):
		return "connection refused"
	case strings.Contains(msg, "no such host"):
		return "dns lookup failed"
	case strings.Contains(msg, "i/o timeout"):
		return "timeout"
	}
	return msg
}
