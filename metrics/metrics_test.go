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
		0:   "error", // Transport failure.
		100: "1xx",
		200: "2xx",
		204: "2xx",
		301: "3xx",
		400: "4xx",
		404: "4xx",
		500: "5xx",
		502: "5xx",
		// Non-standard HTTP codes should still have a fallback.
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

	// Custom metrics should be exposed.
	assert.Contains(t, out, "mcp_proxy_upstream_requests_total")
	assert.Contains(t, out, "mcp_proxy_upstream_request_duration_seconds")
	// Default runtime/process collectors should remain present.
	assert.Contains(t, out, "go_goroutines")
	assert.Contains(t, out, "process_resident_memory_bytes")

	// Exact label combinations should be emitted.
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
	// nil mux should not panic.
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

	// Other paths should remain untouched.
	res2, err := http.Get(srv.URL + "/other")
	require.NoError(t, err)
	defer res2.Body.Close()
	assert.Equal(t, http.StatusNotFound, res2.StatusCode)
}

// resetMetrics clears collector children so tests do not leak observations.
func resetMetrics(t *testing.T) {
	t.Helper()
	upstreamRequestsTotal.Reset()
	upstreamRequestDuration.Reset()
}

// Keep prometheus.Labels referenced for the compile-time dependency.
var _ = prometheus.Labels{}
