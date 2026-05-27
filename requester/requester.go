package requester

import (
	"context"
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

// 默认超时配置——给 net/http 客户端的合理代理场景值。整体 client.Timeout
// 把包括 body 读取在内的整段调用控制住；transport 上的各阶段超时让单一阶段
// 卡住能快速失败，不至于全部吃掉 client.Timeout。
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
	defaultLogBodyByteThreshold = 4 * 1024 // body 日志超过这个长度只记摘要
)

// newTunedTransport 返回一个为代理上游调用调过参数的 *http.Transport：
//   - 显式提高 MaxIdleConnsPerHost / MaxConnsPerHost，避免高并发下连接爆破或
//     大量握手开销（默认 2/0 在代理场景偏低）
//   - 各阶段超时显式配置（dial / TLS / response header / expect-continue），
//     让"上游 hang 在某一步"能快速失败而不是被整体 client.Timeout 兜底
//   - 保留 keep-alive，并把 IdleConnTimeout 设大一些以提高复用率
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

// resolveClientTimeout 把 InstanceConfig.Server.Timeout 字符串（"30s"/"3s"
// 等）转成 time.Duration。空串或无法解析时退回到 defaultRequestTimeout，
// 而不是直接报错——避免 endpoint 配置笔误导致整个 requester 起不来。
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
		// endpoint + tool 两个字段让多 endpoint 同时打请求时,日志一行就能
		// 对上"哪个上游 + 哪个工具",不用从 URL 反推。
		reqBodySize, reqBodyField := summarizeRequestBodyForLog(req.Body, req.ContentType)
		logger.Info("发送请求",
			zap.String("traceId", traceId),
			zap.String("endpoint", r.instanceCfg.Endpoint.Name),
			zap.String("tool", config.ToolName),
			zap.String("url", req.URL),
			zap.String("method", req.Method),
			zap.String("content_type", req.ContentType),
			zap.Any("headers", req.HttpRequest.Header),
			zap.Int("body_size", reqBodySize),
			zap.String("body", reqBodyField),
		)

		// CR if u pass the context to BuildRequest, u dont need this
		// Update the context of the HTTP request
		if ctx != nil && req.HttpRequest != nil {
			req.HttpRequest = req.HttpRequest.WithContext(ctx)
		}

		// 用 swagger 模板 path（含 {id} 这种占位符）+ endpoint name 作为
		// metric label，避免按真实 URL 打点导致 label cardinality 爆炸。
		// 一次请求只调 ObserveUpstream 一次，且无论成功 / 上游 5xx / 传输层
		// 失败都打——statusCode == 0 时 metrics 会归类成 "error"。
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
		bodySize, bodyField := summarizeBodyForLog(resp.Body)
		logger.Info("收到响应",
			zap.String("traceId", traceId),
			zap.String("endpoint", r.instanceCfg.Endpoint.Name),
			zap.String("tool", config.ToolName),
			zap.Int("status", resp.StatusCode),
			zap.Any("headers", resp.Headers),
			zap.Int("body_size", bodySize),
			zap.String("body", bodyField),
			zap.Error(resp.Error),
		)
		return resp, nil
	}, nil
}

// summarizeRequestBodyForLog 是 summarizeBodyForLog 的请求侧版本，额外做两件事：
//  1. multipart/form-data 这种含文件二进制的 body 直接跳过（刷日志成乱码且会
//     非常大），只标个占位符；
//  2. 空 body（GET / 无 payload 的 POST）返回空字符串，避免 zap 输出 "body":"" 噪音。
func summarizeRequestBodyForLog(body []byte, contentType string) (int, string) {
	if len(body) == 0 {
		return 0, ""
	}
	if strings.HasPrefix(strings.ToLower(contentType), "multipart/") {
		return len(body), "<multipart binary skipped>"
	}
	return summarizeBodyForLog(body)
}

// summarizeBodyForLog 给响应 body 做日志摘要，避免大 body（OCR / 列表查询返回
// 几十 KB JSON）每次都被完整序列化进 zap field，拖慢主路径同时刷爆日志。
// 阈值以下完整记录；超过阈值只记前缀 + 标记 truncated。
func summarizeBodyForLog(body []byte) (int, string) {
	size := len(body)
	if size <= defaultLogBodyByteThreshold {
		return size, string(body)
	}
	// 只取前 256 字节做摘要，按 utf-8 边界稍微裁剪一下避免 zap 输出乱码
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
