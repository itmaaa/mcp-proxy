// Package metrics 暴露 mcp-proxy 的 Prometheus 指标。
//
// 设计原则：
//   - 只关注 proxy 的核心行为——往上游 API 转发请求的性能与错误率。
//     入站（MCP server / dashboard 自身的请求）暂不打点，因为
//     mark3labs/mcp-go 的 transport 不便插 middleware，硬塞改动较大。
//   - label cardinality 严格控制：
//     * `endpoint`        — 配置里的 endpoint name，数量等于 endpoint 表行数
//     * `method`          — 7 个 HTTP 动词上限
//     * `path`            — swagger 模板（"/users/{id}"），不是真实 URL，避免爆炸
//     * `status_class`    — 5 个值：2xx/3xx/4xx/5xx/error
//     四个 label 相乘上限可控：endpoint(O(10)) * method(O(5)) * path(O(100)) * 5 = O(25k)
//     在单个 endpoint <= 200 个 route 的常见规模下都是几千量级，远低于 Prom 推荐
//     的 10 万 cardinality 警戒线。
//   - 进程级指标（goroutine 数 / heap / CPU / FD 等）由 client_golang 默认 Registry
//     里的 GoCollector / ProcessCollector 自动提供，这里不重复实现。
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// 全部使用包级单例，避免每次调用查 registry。所有 Vec 都在 init() 时
// 注册到默认 Registry，这样 promhttp.Handler() 不需额外配置就能吐出来。
var (
	upstreamRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "mcp_proxy",
			Subsystem: "upstream",
			Name:      "requests_total",
			Help:      "Total number of upstream HTTP requests sent by the proxy, labelled by endpoint name, HTTP method, path template and status class (2xx/3xx/4xx/5xx/error).",
		},
		upstreamLabels,
	)

	upstreamRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "mcp_proxy",
			Subsystem: "upstream",
			Name:      "request_duration_seconds",
			Help:      "Duration of upstream HTTP requests in seconds, from the moment the proxy starts dialing until the response body is fully read. status_class=\"error\" covers transport-level failures (connection refused, dial timeout, etc.).",
			// 自定义 buckets：覆盖从局域网毫秒级 RPC 到 30s 上游 hang 的整个跨度。
			// 默认 buckets (0.005..10s) 上限太低，吃不到 client.Timeout（30s）边界。
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30},
		},
		upstreamLabels,
	)
)

var upstreamLabels = []string{"endpoint", "method", "path", "status_class"}

func init() {
	prometheus.MustRegister(upstreamRequestsTotal, upstreamRequestDuration)
}

// ObserveUpstream 记录一次上游 HTTP 请求的耗时和结果。
//
// 调用方应在请求完成后立即调用，且只调一次。statusCode 传 0 表示请求在传输层
// 失败（连接拒绝 / dial 超时 / TLS 握手失败等），status_class 会被打成 "error"，
// 这样 4xx 业务错误和"上游不可达"错误能在监控里清晰区分。
//
// path 必须是 swagger 模板形式（"/users/{id}"），不是替换占位符后的真实 URL，
// 否则 label cardinality 会随请求 PV 线性爆炸。RouteConfig.Path 天然就是模板，
// 调用方直接传它即可。
func ObserveUpstream(endpoint, method, path string, statusCode int, duration time.Duration) {
	class := classifyStatus(statusCode)
	labels := prometheus.Labels{
		"endpoint":     endpoint,
		"method":       method,
		"path":         path,
		"status_class": class,
	}
	upstreamRequestsTotal.With(labels).Inc()
	upstreamRequestDuration.With(labels).Observe(duration.Seconds())
}

// classifyStatus 把 HTTP status code 折叠成 5 个 status class，控制 label
// cardinality 同时保留判断"是否成功 / 是哪类错误"的能力。
//   - statusCode == 0 表示传输层失败（请求都没到上游应用层），归类为 "error"
//   - 其他按首位数字归到 1xx/2xx/3xx/4xx/5xx
func classifyStatus(statusCode int) string {
	if statusCode == 0 {
		return "error"
	}
	switch statusCode / 100 {
	case 1:
		return "1xx"
	case 2:
		return "2xx"
	case 3:
		return "3xx"
	case 4:
		return "4xx"
	case 5:
		return "5xx"
	default:
		return "other"
	}
}

// Handler 返回 /metrics 路径用的 http.Handler，使用 client_golang 的默认
// Registry。一般不直接调用，由 RegisterMetricsAPI 挂载；保留这个函数主要给
// 单测或自定义 mux 路径用。
func Handler() http.Handler {
	return promhttp.Handler()
}

// RegisterMetricsAPI 把 Prometheus 抓取端点挂到给定 mux 上。
//
// 风格跟 web.RegisterEndpointsAPI / web.RegisterServersAPI 等保持一致：
// cmd/main.go 不直接 mux.Handle，每个模块各自暴露注册函数，路径改动收敛
// 在模块内。
func RegisterMetricsAPI(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.Handle("/metrics", Handler())
}
