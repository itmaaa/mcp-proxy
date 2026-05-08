package requester

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"mcp-proxy/config"

	"github.com/google/uuid"

	"mcp-proxy/logger"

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

// NewHTTPRequester creates a new HTTPRequester with default configuration
func NewHTTPRequester(params HTTPRequesterParams) *HTTPRequester {
	return &HTTPRequester{
		client: &http.Client{
			Timeout: 30 * time.Second,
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
		//logger.Info("request route", zap.Any("request", req.URL))
		logger.Info("发送请求",
			zap.String("traceId", traceId),
			zap.String("url", req.URL),
			zap.String("method", req.Method),
			zap.String("content_type", req.ContentType),
			zap.Any("headers", req.HttpRequest.Header),
		)

		// CR if u pass the context to BuildRequest, u dont need this
		// Update the context of the HTTP request
		if ctx != nil && req.HttpRequest != nil {
			req.HttpRequest = req.HttpRequest.WithContext(ctx)
		}

		// Execute request
		resp, err := r.execute(req)
		if err != nil {
			logger.Error("failed to execute request", zap.String("traceId", traceId), zap.Error(err))
			return nil, err
		}
		logger.Info("收到响应",
			zap.String("traceId", traceId),
			zap.Int("status", resp.StatusCode),
			zap.Any("headers", resp.Headers),
			//zap.Int("body_size", len(resp.Body)),
			zap.String("body", string(resp.Body)),
			zap.Error(resp.Error),
		)
		return resp, nil
	}, nil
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
