package requester

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/metrics"

	"github.com/google/uuid"
	"go.uber.org/fx"
	"go.uber.org/zap"
)

// Module provides the requester module dependencies
var Module = fx.Options(
	fx.Provide(
		NewHTTPRequester,
		fx.Annotate(
			NewHTTPAuthManager,
			fx.As(new(AuthManager)),
		),
	),
)

// HTTPRequester handles both request building and execution
type HTTPRequester struct {
	client      *http.Client
	instanceCfg *config.InstanceConfig
	authMgr     AuthManager
}

type HTTPRequesterParams struct {
	fx.In
	InstanceConfig *config.InstanceConfig
	AuthManager    AuthManager
}

// Default proxy-oriented timeout and pool settings for the shared HTTP client.
const (
	defaultRequestTimeout       = 30 * time.Second
	defaultDialTimeout          = 5 * time.Second
	defaultDialKeepAlive        = 30 * time.Second
	defaultTLSHandshakeTimeout  = 5 * time.Second
	defaultResponseHeaderTime   = 10 * time.Second
	defaultExpectContinueTime   = 1 * time.Second
	defaultIdleConnTimeout      = 90 * time.Second
	defaultMaxIdleConns         = 100
	defaultMaxIdleConnsPerHost  = 20
	defaultMaxConnsPerHost      = 50
	defaultLogBodyByteThreshold = 4 * 1024 // Bodies above this size are summarized.
)

// newTunedTransport raises connection-pool limits and sets per-stage timeouts
// so a single slow dial/TLS/header phase fails quickly.
func newTunedTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultDialKeepAlive,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          defaultMaxIdleConns,
		MaxIdleConnsPerHost:   defaultMaxIdleConnsPerHost,
		MaxConnsPerHost:       defaultMaxConnsPerHost,
		IdleConnTimeout:       defaultIdleConnTimeout,
		TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
		ExpectContinueTimeout: defaultExpectContinueTime,
		ResponseHeaderTimeout: defaultResponseHeaderTime,
	}
}

// resolveClientTimeout parses endpoint timeout strings and falls back to the
// default when the setting is empty or invalid.
func resolveClientTimeout(cfg *config.InstanceConfig) time.Duration {
	if cfg == nil {
		return defaultRequestTimeout
	}
	raw := strings.TrimSpace(cfg.Server.Timeout)
	if raw == "" {
		return defaultRequestTimeout
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		logger.Warn("invalid endpoint timeout, falling back to default",
			zap.String("raw", raw),
			zap.Duration("fallback", defaultRequestTimeout),
		)
		return defaultRequestTimeout
	}
	return d
}

// NewHTTPRequester creates a new HTTPRequester with default configuration
func NewHTTPRequester(params HTTPRequesterParams) *HTTPRequester {
	return &HTTPRequester{
		client: &http.Client{
			Transport: newTunedTransport(),
			Timeout:   resolveClientTimeout(params.InstanceConfig),
		},
		instanceCfg: params.InstanceConfig,
		authMgr:     params.AuthManager,
	}
}

// SetTimeout sets the timeout for the HTTP client
func (r *HTTPRequester) SetTimeout(timeout time.Duration) {
	r.client.Timeout = timeout
}

// BuildRouteExecutor creates a function that can execute requests for a specific route
func (r *HTTPRequester) BuildRouteExecutor(config *RouteConfig) (RouteExecutor, error) {
	builder := &HTTPRequestBuilder{
		endpointCfg: &r.instanceCfg.Endpoint,
		authMgr:     r.authMgr,
		routeConfig: config,
	}

	// Return a function that builds and executes the request
	return func(ctx context.Context, params map[string]interface{}) (*Response, error) {
		req, err := builder.BuildRequest(ctx, params)
		if err != nil {
			return nil, err
		}

		traceId := strings.ReplaceAll(uuid.New().String(), "-", "")
		// endpoint + tool makes multi-endpoint request logs directly searchable.
		logger.Info("发送请求",
			zap.String("traceId", traceId),
			zap.String("endpoint", r.instanceCfg.Endpoint.Name),
			zap.String("tool", config.ToolName),
			zap.String("url", req.URL),
			zap.String("method", req.Method),
			zap.String("content_type", req.ContentType),
			zap.Any("headers", req.HttpRequest.Header),
			zap.Int("body_size", len(req.Body)),
			bodyLogField("body", req.Body, req.ContentType),
		)

		// CR if u pass the context to BuildRequest, u dont need this
		// Update the context of the HTTP request
		if ctx != nil && req.HttpRequest != nil {
			req.HttpRequest = req.HttpRequest.WithContext(ctx)
		}

		// Metrics use the swagger path template instead of concrete URLs to
		// keep label cardinality bounded.
		start := time.Now()
		resp, err := r.execute(req)
		var statusCode int
		if resp != nil {
			statusCode = resp.StatusCode
		}
		metrics.ObserveUpstream(
			r.instanceCfg.Endpoint.Name,
			config.Method,
			config.Path,
			statusCode,
			time.Since(start),
		)
		if err != nil {
			logger.Error("failed to execute request",
				zap.String("traceId", traceId),
				zap.String("endpoint", r.instanceCfg.Endpoint.Name),
				zap.String("tool", config.ToolName),
				zap.Error(err))
			return nil, err
		}
		logger.Info("收到响应",
			zap.String("traceId", traceId),
			zap.String("endpoint", r.instanceCfg.Endpoint.Name),
			zap.String("tool", config.ToolName),
			zap.Int("status", resp.StatusCode),
			zap.Any("headers", resp.Headers),
			zap.Int("body_size", len(resp.Body)),
			bodyLogField("body", resp.Body, resp.Headers.Get("Content-Type")),
			zap.Error(resp.Error),
		)
		return resp, nil
	}, nil
}

// bodyLogField formats request/response bodies for zap logs: skip empty
// bodies, hide multipart binaries, summarize large payloads, and log JSON as a
// structured value when it parses cleanly.
func bodyLogField(key string, body []byte, contentType string) zap.Field {
	if len(body) == 0 {
		return zap.Skip()
	}
	if strings.HasPrefix(strings.ToLower(contentType), "multipart/") {
		return zap.String(key, "<multipart binary skipped>")
	}
	if len(body) > defaultLogBodyByteThreshold {
		_, snippet := summarizeBodyForLog(body)
		return zap.String(key, snippet)
	}
	if looksLikeJSON(body) {
		var v interface{}
		if err := json.Unmarshal(body, &v); err == nil {
			return zap.Any(key, v)
		}
	}
	return zap.String(key, string(body))
}

// looksLikeJSON uses the first non-space byte as a cheap JSON precheck.
func looksLikeJSON(body []byte) bool {
	for _, b := range body {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '{', '[':
			return true
		default:
			return false
		}
	}
	return false
}

// summarizeBodyForLog keeps large payloads from flooding logs.
func summarizeBodyForLog(body []byte) (int, string) {
	size := len(body)
	if size <= defaultLogBodyByteThreshold {
		return size, string(body)
	}
	head := 256
	if head > size {
		head = size
	}
	prefix := string(body[:head])
	return size, prefix + "...<truncated>"
}

// execute performs the actual HTTP request execution
func (r *HTTPRequester) execute(req *Request) (*Response, error) {
	// Use the pre-built HTTP request
	httpReq := req.HttpRequest

	// Execute request
	resp, err := r.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() {
		// CR: Its importnat to read the whole body
		if closeErr := resp.Body.Close(); closeErr != nil {
			err = fmt.Errorf("failed to close response body: %w", closeErr)
		}
	}()

	// Read response
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	return &Response{
		StatusCode: resp.StatusCode,
		Body:       bodyBytes,
		Headers:    resp.Header,
	}, nil
}
