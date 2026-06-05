// Package metrics exposes mcp-proxy Prometheus metrics.
//
// The custom metrics focus on upstream API forwarding latency and errors.
// Labels intentionally use endpoint names, HTTP methods, swagger path
// templates, and coarse status classes to keep cardinality bounded. Runtime
// and process metrics are provided by the default client_golang collectors.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Package-level collectors are registered once with the default Registry.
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
			// Cover local RPC latency through the 30s upstream timeout boundary.
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30},
		},
		upstreamLabels,
	)
)

var upstreamLabels = []string{"endpoint", "method", "path", "status_class"}

func init() {
	prometheus.MustRegister(upstreamRequestsTotal, upstreamRequestDuration)
}

// ObserveUpstream records one upstream HTTP request duration and result.
//
// Call it once after the request completes. statusCode 0 means a transport
// failure and is labelled as status_class="error".
//
// path must be the swagger template, not the concrete URL, to keep labels
// bounded.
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

// classifyStatus folds HTTP status codes into bounded status classes.
// statusCode 0 means the request failed before reaching upstream application
// code and is reported as "error".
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

// Handler returns the /metrics handler backed by the default Registry.
func Handler() http.Handler {
	return promhttp.Handler()
}

// RegisterMetricsAPI mounts the Prometheus scrape endpoint on the given mux.
//
// Keeping the mount local to this module matches the other web API registrars.
func RegisterMetricsAPI(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.Handle("/metrics", Handler())
}
