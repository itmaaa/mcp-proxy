// Package requester builds and executes the outbound HTTP requests that the
// MCP server proxies on behalf of LLM tool calls.
//
// File layout:
//   - builder.go       — HTTPRequestBuilder type, BuildRequest entry point,
//     URL construction and query string encoding
//   - body_builder.go  — request-body construction (JSON, multipart) used by
//     BuildRequest
//   - client.go        — HTTPRequester (the executor side)
//   - types.go         — shared types and interfaces
package requester

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/utils"

	"go.uber.org/fx"
)

// HTTPRequestBuilderParams holds the parameters for creating an HTTPRequestBuilder
type HTTPRequestBuilderParams struct {
	fx.In
	EndpointConfig *config.EndpointConfig
	AuthManager    AuthManager
	RouteConfig    *RouteConfig
}

// HTTPRequestBuilder implements the RequestBuilder interface
type HTTPRequestBuilder struct {
	serviceCfg  *config.EndpointConfig
	authMgr     AuthManager
	routeConfig *RouteConfig
}

// NewHTTPRequestBuilder creates a new HTTPRequestBuilder
func NewHTTPRequestBuilder(params HTTPRequestBuilderParams) *HTTPRequestBuilder {
	return &HTTPRequestBuilder{
		serviceCfg:  params.EndpointConfig,
		authMgr:     params.AuthManager,
		routeConfig: params.RouteConfig,
	}
}

// BuildRequest builds a request from a route name and parameters
func (b *HTTPRequestBuilder) BuildRequest(ctx context.Context, params map[string]interface{}) (*Request, error) {
	if b.routeConfig == nil {
		return nil, fmt.Errorf("route config is nil")
	}
	// Build URL
	url := b.buildURL(b.routeConfig.Path, params)

	// Add query parameters for GET requests
	if b.routeConfig.Method == "GET" {
		url = b.addQueryParams(url, params)
		//url = b.addQueryParamsUnEncode(url, params)
	}

	// Create request body
	body, contentType, err := b.createRequestBody(b.routeConfig, params)
	if err != nil {
		return nil, fmt.Errorf("failed to create request body: %w", err)
	}

	// Merge headers
	headers := make(map[string]string)
	for k, v := range b.serviceCfg.Headers {
		headers[k] = v
	}
	for k, v := range b.routeConfig.Headers {
		headers[k] = v
	}

	// Create the HTTP request
	httpReq, err := http.NewRequestWithContext(ctx, b.routeConfig.Method, url, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	// Add headers
	for key, value := range headers {
		httpReq.Header.Set(key, value)
	}
	if contentType != "" {
		httpReq.Header.Set("Content-Type", contentType)
	}

	// Apply authentication
	if err := b.authMgr.ApplyAuth(httpReq); err != nil {
		return nil, fmt.Errorf("failed to apply authentication: %w", err)
	}

	return &Request{
		URL:         url,
		Method:      b.routeConfig.Method,
		Body:        body,
		Headers:     headers,
		ContentType: contentType,
		HttpRequest: httpReq,
	}, nil
}

func (b *HTTPRequestBuilder) buildURL(path string, params map[string]interface{}) string {
	baseURL := b.serviceCfg.BaseURL
	if strings.TrimSpace(b.serviceCfg.GatewayURL) != "" {
		baseURL = b.serviceCfg.GatewayURL
	}
	// utils.JoinURLPath normalises the boundary slash so a trailing '/' on
	// baseURL plus a leading '/' on path don't produce '//' in the final URL.
	url := utils.JoinURLPath(baseURL, path)
	return replacePathParams(url, params)
}

// replacePathParams substitutes "{key}" placeholders inside url with the
// matching values from params. Non-matching params (e.g. body, file, query
// fields) are simply ignored — the placeholder set comes from the URL, not
// from params.
func replacePathParams(url string, params map[string]interface{}) string {
	for key, value := range params {
		placeholder := fmt.Sprintf("{%s}", key)
		url = strings.ReplaceAll(url, placeholder, fmt.Sprintf("%v", value))
	}
	return url
}

func (b *HTTPRequestBuilder) addQueryParams(baseURL string, params map[string]interface{}) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}

	q := u.Query()
	for key, value := range params {
		// Skip body and file parameters
		if key == "body" || key == "file" {
			continue
		}
		q.Set(key, fmt.Sprintf("%v", value))
	}
	u.RawQuery = q.Encode()

	return u.String()
}

func (b *HTTPRequestBuilder) addQueryParamsUnEncode(baseURL string, params map[string]interface{}) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}

	// 手动构建查询字符串，不进行编码
	var queryParts []string
	for key, value := range params {
		// Skip body and file parameters
		if key == "body" || key == "file" {
			continue
		}
		// 直接拼接，不进行 URL 编码
		queryParts = append(queryParts, fmt.Sprintf("%s=%v", key, value))
	}

	if len(queryParts) > 0 {
		u.RawQuery = strings.Join(queryParts, "&")
	}

	return u.String()
}
