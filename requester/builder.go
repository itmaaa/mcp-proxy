// Package requester builds and executes the outbound HTTP requests that the
// MCP server proxies on behalf of LLM tool calls.
//
// File layout:
//   - builder.go       — HTTPRequestBuilder type, BuildRequest entry point,
//     URL construction and query string encoding
//   - requester.go     — HTTPRequester (the executor side)
//   - model.go         — shared types and interfaces
package requester

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"mcp-proxy/config"
	"mcp-proxy/utils"
)

// HTTPRequestBuilder implements the RequestBuilder interface
type HTTPRequestBuilder struct {
	endpointCfg *config.EndpointConfig
	authMgr     AuthManager
	routeConfig *RouteConfig
}

// BuildRequest builds a request from a route name and parameters
func (b *HTTPRequestBuilder) BuildRequest(ctx context.Context, params map[string]interface{}) (*Request, error) {
	if b.routeConfig == nil {
		return nil, fmt.Errorf("route config is nil")
	}

	// 在动手拼请求前先校验所有 OpenAPI 标注为 required 的参数都出现在 tool
	// arguments 里。这样错误能在 proxy 边界 fail-fast，避免向上游发出注定
	// 失败的空请求。
	if err := validateRequiredParams(b.routeConfig, params); err != nil {
		return nil, err
	}

	// 构造排除集：path 参数已经在 URL 模板里消费过，header 参数稍后单独
	// 注入到 HTTP 请求头里，二者都不应该再出现在 query string 中。
	// OpenAPI 允许 POST/PUT/PATCH 也带 query 参数（例如 ?confirm=true），
	// 因此 query 拼接对所有方法启用。
	skipKeys := make(map[string]struct{},
		len(b.routeConfig.Parameters.PathParams)+len(b.routeConfig.Parameters.HeaderParams))
	for _, p := range b.routeConfig.Parameters.PathParams {
		skipKeys[p.Name] = struct{}{}
	}
	for _, h := range b.routeConfig.Parameters.HeaderParams {
		skipKeys[h.Name] = struct{}{}
	}

	rawURL := b.buildURL(b.routeConfig.Path, params)
	rawURL = addQueryParams(rawURL, params, skipKeys)

	// Create request body
	body, contentType, err := createRequestBody(b.routeConfig, params)
	if err != nil {
		return nil, fmt.Errorf("failed to create request body: %w", err)
	}

	// Merge headers
	headers := make(map[string]string)
	for k, v := range b.endpointCfg.Headers {
		headers[k] = v
	}
	for k, v := range b.routeConfig.Headers {
		headers[k] = v
	}

	// Create the HTTP request
	httpReq, err := http.NewRequestWithContext(ctx, b.routeConfig.Method, rawURL, body)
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

	// 把 OpenAPI in:header 参数从 tool arguments 里搬到真正的 HTTP 请求头。
	// 这里在固定 Headers 之后、Auth 之前执行，调用方传入的 header 值优先级
	// 高于 endpoint/route 的固定 header，但仍允许 Auth 阶段覆盖（例如自动
	// 注入 Authorization）。
	for _, h := range b.routeConfig.Parameters.HeaderParams {
		if v, ok := params[h.Name]; ok && v != nil {
			httpReq.Header.Set(h.Name, scalarToString(v))
		}
	}

	// Apply authentication
	if err := b.authMgr.ApplyAuth(httpReq); err != nil {
		return nil, fmt.Errorf("failed to apply authentication: %w", err)
	}

	return &Request{
		URL:         rawURL,
		Method:      b.routeConfig.Method,
		Body:        body,
		Headers:     headers,
		ContentType: contentType,
		HttpRequest: httpReq,
	}, nil
}

func (b *HTTPRequestBuilder) buildURL(path string, params map[string]interface{}) string {
	baseURL := b.endpointCfg.BaseURL
	if strings.TrimSpace(b.endpointCfg.GatewayURL) != "" {
		baseURL = b.endpointCfg.GatewayURL
	}
	u := utils.JoinURLPath(baseURL, path)
	return replacePathParams(u, params)
}

// validateRequiredParams 检查 OpenAPI 标了 required=true 的所有参数
// (path / query / header / body) 是否都出现在 tool arguments 里。任何缺失
// 都汇总成单条错误返回，方便调用方一次看到全部问题。
//
// "已提供" 的判定：key 存在 && 值非 nil && （若为 string）非空串。空串视为
// 缺失，因为 OpenAPI required 的语义是"必须提供有意义的值"。
func validateRequiredParams(rc *RouteConfig, params map[string]interface{}) error {
	var missing []string
	for _, p := range rc.Parameters.PathParams {
		if p.Required && !isProvided(params, p.Name) {
			missing = append(missing, "path."+p.Name)
		}
	}
	for _, q := range rc.Parameters.QueryParams {
		if q.Required && !isProvided(params, q.Name) {
			missing = append(missing, "query."+q.Name)
		}
	}
	for _, h := range rc.Parameters.HeaderParams {
		if h.Required && !isProvided(params, h.Name) {
			missing = append(missing, "header."+h.Name)
		}
	}
	if rc.Parameters.BodyRequired && !isProvided(params, "body") {
		missing = append(missing, "body")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required parameter(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

// isProvided reports whether a tool argument is considered present for the
// purposes of required-parameter validation.
func isProvided(params map[string]interface{}, key string) bool {
	v, ok := params[key]
	if !ok || v == nil {
		return false
	}
	if s, ok := v.(string); ok && s == "" {
		return false
	}
	return true
}

// replacePathParams 把 URL 模板里的 {name} 占位符替换成 params[name] 的值，
// 并对值做 path-segment 级别的 URL 编码（空格→%20，/→%2F 等）。
//
// 每个 path 参数语义上是单一 segment，因此即使值里含 `/`，也应该编码而不是
// 解释成子路径。
func replacePathParams(rawURL string, params map[string]interface{}) string {
	for key, value := range params {
		placeholder := fmt.Sprintf("{%s}", key)
		if !strings.Contains(rawURL, placeholder) {
			continue
		}
		encoded := url.PathEscape(fmt.Sprintf("%v", value))
		rawURL = strings.ReplaceAll(rawURL, placeholder, encoded)
	}
	return rawURL
}

// addQueryParams 把 params 里非 body/file/path 的字段拼成 query string。
//   - skipKeys 用于排除已经在 URL path 模板里消费过的 key，避免 path 参数被
//     重复塞进 query。
//   - 数组类型按 OpenAPI 默认风格 form+explode 输出（?ids=1&ids=2&ids=3），
//     而不是 Go 默认的 `[1 2 3]` 字面量。
func addQueryParams(baseURL string, params map[string]interface{}, skipKeys map[string]struct{}) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}

	q := u.Query()
	for key, value := range params {
		if key == "body" || key == "file" {
			continue
		}
		if _, skip := skipKeys[key]; skip {
			continue
		}
		appendQueryValue(q, key, value)
	}
	u.RawQuery = q.Encode()

	return u.String()
}

// appendQueryValue 处理标量与数组：标量直接 Set，数组按 form+explode 多次 Add。
func appendQueryValue(q url.Values, key string, value interface{}) {
	switch v := value.(type) {
	case []interface{}:
		for _, item := range v {
			q.Add(key, scalarToString(item))
		}
	case []string:
		for _, item := range v {
			q.Add(key, item)
		}
	case []int:
		for _, item := range v {
			q.Add(key, strconv.Itoa(item))
		}
	case []int64:
		for _, item := range v {
			q.Add(key, strconv.FormatInt(item, 10))
		}
	case []float64:
		for _, item := range v {
			q.Add(key, strconv.FormatFloat(item, 'f', -1, 64))
		}
	default:
		q.Set(key, scalarToString(v))
	}
}

// scalarToString 给标量值生成稳定的 string 表示。对 float64 用 -1 精度保留
// 整数显示形式（10 而不是 10.0），对其他类型用 fmt.Sprint。
func scalarToString(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func createRequestBody(routeConfig *RouteConfig, params map[string]interface{}) (io.Reader, string, error) {
	switch routeConfig.Method {
	case "GET":
		return nil, "", nil

	case "POST", "PUT", "PATCH":
		if routeConfig.Parameters.FileUpload != nil {
			return createMultipartBody(routeConfig, params)
		}

		if body, ok := params["body"]; ok {
			jsonData, err := json.Marshal(body)
			if err != nil {
				return nil, "", fmt.Errorf("failed to marshal request body: %w", err)
			}
			return bytes.NewBuffer(jsonData), "application/json", nil
		}
		return nil, "", nil

	default:
		if params != nil {
			jsonData, err := json.Marshal(params)
			if err != nil {
				return nil, "", fmt.Errorf("failed to marshal request body: %w", err)
			}
			return bytes.NewBuffer(jsonData), "application/json", nil
		}
		return nil, "", nil
	}
}

func createMultipartBody(routeConfig *RouteConfig, params map[string]interface{}) (io.Reader, string, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	if file, ok := params[routeConfig.Parameters.FileUpload.FieldName].(multipart.File); ok {
		part, err := writer.CreateFormFile(routeConfig.Parameters.FileUpload.FieldName, "file")
		if err != nil {
			return nil, "", fmt.Errorf("failed to create form file: %w", err)
		}
		if _, err := io.Copy(part, file); err != nil {
			return nil, "", fmt.Errorf("failed to copy file: %w", err)
		}
	}

	for _, field := range routeConfig.Parameters.FormFields {
		if value, exists := params[field]; exists {
			if err := writer.WriteField(field, fmt.Sprintf("%v", value)); err != nil {
				return nil, "", fmt.Errorf("failed to write form field: %w", err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("failed to close multipart writer: %w", err)
	}

	return body, writer.FormDataContentType(), nil
}
