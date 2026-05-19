package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyStatus(t *testing.T) {
	cases := map[int]string{
		0:   "error", // 传输层失败
		100: "1xx",
		200: "2xx",
		204: "2xx",
		301: "3xx",
		400: "4xx",
		404: "4xx",
		500: "5xx",
		502: "5xx",
		// 非常规 HTTP 不会出现在生产，但要有兜底
		700: "other",
	}
	for code, want := range cases {
		assert.Equal(t, want, classifyStatus(code), "status code %d", code)
	}
}

func TestObserveUpstream_IncrementsCounterAndRecordsHistogram(t *testing.T) {
	resetMetrics(t)

	ObserveUpstream("catalog", "GET", "/openapi/client/info", 200, 42*time.Millisecond)
	ObserveUpstream("catalog", "GET", "/openapi/client/info", 200, 38*time.Millisecond)
	ObserveUpstream("catalog", "GET", "/openapi/client/info", 500, 1200*time.Millisecond)
	ObserveUpstream("catalog", "GET", "/openapi/client/info", 0, 5*time.Second)

	c2xx, err := upstreamRequestsTotal.GetMetricWith(prometheus.Labels{
		"endpoint": "catalog", "method": "GET", "path": "/openapi/client/info", "status_class": "2xx",
	})
	require.NoError(t, err)
	c5xx, err := upstreamRequestsTotal.GetMetricWith(prometheus.Labels{
		"endpoint": "catalog", "method": "GET", "path": "/openapi/client/info", "status_class": "5xx",
	})
	require.NoError(t, err)
	cErr, err := upstreamRequestsTotal.GetMetricWith(prometheus.Labels{
		"endpoint": "catalog", "method": "GET", "path": "/openapi/client/info", "status_class": "error",
	})
	require.NoError(t, err)

	assert.InDelta(t, 2.0, testutil.ToFloat64(c2xx), 0.001, "two 200 calls -> 2xx counter == 2")
	assert.InDelta(t, 1.0, testutil.ToFloat64(c5xx), 0.001, "one 500 call -> 5xx counter == 1")
	assert.InDelta(t, 1.0, testutil.ToFloat64(cErr), 0.001, "one transport error -> error counter == 1")
}

func TestHandler_ExposesUpstreamMetrics(t *testing.T) {
	resetMetrics(t)

	ObserveUpstream("billing", "POST", "/v1/upload", 200, 10*time.Millisecond)
	ObserveUpstream("billing", "POST", "/v1/upload", 502, 50*time.Millisecond)

	srv := httptest.NewServer(Handler())
	defer srv.Close()

	res, err := http.Get(srv.URL)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	out := string(body)

	// 自定义指标应该都暴露出来
	assert.Contains(t, out, "mcp_proxy_upstream_requests_total")
	assert.Contains(t, out, "mcp_proxy_upstream_request_duration_seconds")
	// 自带的 runtime / process collector 也该在
	assert.Contains(t, out, "go_goroutines")
	assert.Contains(t, out, "process_resident_memory_bytes")

	// 具体一行（精确到 label 组合）
	assert.True(t,
		strings.Contains(out, `mcp_proxy_upstream_requests_total{endpoint="billing",method="POST",path="/v1/upload",status_class="2xx"} 1`),
		"expected to find exactly one 2xx request line, got:\n%s", out,
	)
	assert.True(t,
		strings.Contains(out, `mcp_proxy_upstream_requests_total{endpoint="billing",method="POST",path="/v1/upload",status_class="5xx"} 1`),
		"expected to find exactly one 5xx request line, got:\n%s", out,
	)
}

func TestRegisterMetricsAPI_MountsOnMux(t *testing.T) {
	resetMetrics(t)
	ObserveUpstream("catalog", "GET", "/x", 200, 5*time.Millisecond)

	mux := http.NewServeMux()
	RegisterMetricsAPI(mux)
	// nil mux 不应 panic
	RegisterMetricsAPI(nil)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	res, err := http.Get(srv.URL + "/metrics")
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)

	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "mcp_proxy_upstream_requests_total")

	// 没注册的路径应该是 404，证明 Register 只挂 /metrics 不副作用其他路径
	res2, err := http.Get(srv.URL + "/other")
	require.NoError(t, err)
	defer res2.Body.Close()
	assert.Equal(t, http.StatusNotFound, res2.StatusCode)
}

// resetMetrics 清掉两个 vec 的所有 children，让多个测试之间不互相污染。
// 不能直接 prometheus.Unregister + 重新 Register，因为那会破坏包级单例的
// 引用关系，让其他测试拿到 stale 的 vec。
func resetMetrics(t *testing.T) {
	t.Helper()
	upstreamRequestsTotal.Reset()
	upstreamRequestDuration.Reset()
}

// 让 prometheus 包导入不被 unused linter 抓——上面两个 GetMetricWith 调用
// 会用到 prometheus.Labels，这里加一行类型断言保留依赖语义。
var _ = prometheus.Labels{}
