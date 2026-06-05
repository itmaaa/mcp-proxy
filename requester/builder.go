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
	"sort"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"mcp-proxy/config"
	"mcp-proxy/logger"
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

	// Body auto-wrapping stays disabled by default so the proxy enforces the
	// MCP input schema strictly. Uncomment this only if clients need temporary
	// rescue for flattened JSON body fields.
	// params = autoWrapBodyFields(b.routeConfig, params)

	// Validate required tool arguments before building the outbound request, so
	// invalid calls fail at the proxy boundary and never hit upstream.
	if err := validateRequiredParams(b.routeConfig, params); err != nil {
		return nil, err
	}

	// Path params are consumed by the URL template and header params are moved
	// into request headers, so neither should also appear in the query string.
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
	bodyBytes, contentType, err := createRequestBody(b.routeConfig, params)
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

	// Keep empty bodies as nil to avoid Content-Length: 0 on GET requests.
	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	httpReq, err := http.NewRequestWithContext(ctx, b.routeConfig.Method, rawURL, bodyReader)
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

	// Move OpenAPI in:header parameters from tool args into the outbound
	// request headers. Auth still runs last and may override them.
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
		Body:        bodyBytes,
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

// autoWrapBodyFields can rescue flattened JSON body fields by moving
// top-level body-only args into a new "body" object. It is currently disabled
// in BuildRequest and leaves multipart calls unchanged.
func autoWrapBodyFields(rc *RouteConfig, params map[string]interface{}) map[string]interface{} {
	if rc == nil || params == nil {
		return params
	}
	if rc.Parameters.FileUpload != nil {
		return params
	}
	if len(rc.Parameters.BodyFields) == 0 {
		return params
	}
	if existing, ok := params["body"]; ok {
		if _, isObj := existing.(map[string]interface{}); isObj {
			return params
		}
	}

	// Path/query/header names keep their route semantics even if body fields
	// reuse the same top-level name.
	occupied := make(map[string]struct{},
		len(rc.Parameters.PathParams)+len(rc.Parameters.QueryParams)+len(rc.Parameters.HeaderParams))
	for _, p := range rc.Parameters.PathParams {
		occupied[p.Name] = struct{}{}
	}
	for _, q := range rc.Parameters.QueryParams {
		occupied[q.Name] = struct{}{}
	}
	for _, h := range rc.Parameters.HeaderParams {
		occupied[h.Name] = struct{}{}
	}

	// Only move flat top-level body fields. Dot-notation BodyFields describe
	// nested properties, which callers must still construct explicitly.
	seen := make(map[string]struct{}, len(rc.Parameters.BodyFields))
	var moved []string
	for _, bf := range rc.Parameters.BodyFields {
		name := bf.Name
		if name == "" || name == "body" || name == "file" {
			continue
		}
		if strings.ContainsAny(name, ".[") {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		if _, isOccupied := occupied[name]; isOccupied {
			continue
		}
		if _, present := params[name]; !present {
			continue
		}
		moved = append(moved, name)
	}

	if len(moved) == 0 {
		return params
	}

	sort.Strings(moved) // Stable log output and test assertions.
	bodyObj := make(map[string]interface{}, len(moved))
	out := make(map[string]interface{}, len(params)-len(moved)+1)
	for k, v := range params {
		out[k] = v
	}
	for _, name := range moved {
		bodyObj[name] = out[name]
		delete(out, name)
	}
	out["body"] = bodyObj

	logger.Warn("auto-wrapped flat body fields into \"body\" object; please update client to send {\"body\":{...}} explicitly, or set endpoint.strict_body_wrap=true to disable this fallback",
		zap.String("method", rc.Method),
		zap.String("path", rc.Path),
		zap.Strings("fields", moved),
	)
	return out
}

// validateRequiredParams checks every OpenAPI-required path/query/header/form
// and body argument before the proxy creates an upstream request. Missing
// values are returned together so callers can fix them in one pass.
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
	for _, f := range rc.Parameters.FormFields {
		if f.Required && !isProvided(params, f.Name) {
			missing = append(missing, "form."+f.Name)
		}
	}
	if rc.Parameters.FileUpload != nil && rc.Parameters.FileUpload.Required {
		fieldName := rc.Parameters.FileUpload.FieldName
		if fieldName == "" {
			fieldName = "file"
		}
		if !isProvided(params, fieldName) {
			missing = append(missing, "form."+fieldName)
		}
	}
	if rc.Parameters.BodyRequired && !isProvided(params, "body") {
		missing = append(missing, "body")
	}
	if body, ok := params["body"].(map[string]interface{}); ok {
		missing = append(missing, missingRequiredBodyFields(body, rc.Parameters.BodyFields)...)
	} else if isProvided(params, "body") {
		missing = append(missing, missingRequiredBodyFields(map[string]interface{}{}, rc.Parameters.BodyFields)...)
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required parameter(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

func missingRequiredBodyFields(body map[string]interface{}, fields []BodyFieldInfo) []string {
	missing := make([]string, 0)
	for _, field := range fields {
		if !field.Required || field.Name == "" {
			continue
		}
		if !shouldValidateBodyField(body, field.Name) {
			continue
		}
		if !isBodyFieldProvided(body, field.Name) {
			missing = append(missing, "body."+field.Name)
		}
	}
	return missing
}

func shouldValidateBodyField(body map[string]interface{}, fieldPath string) bool {
	parentPath := parentBodyFieldPath(fieldPath)
	if parentPath == "" {
		return true
	}
	parent, ok := bodyFieldValue(body, parentPath)
	return ok && parent != nil
}

func parentBodyFieldPath(fieldPath string) string {
	cut := -1
	for i := 0; i < len(fieldPath); i++ {
		if fieldPath[i] == '.' || fieldPath[i] == '[' {
			cut = i
			break
		}
	}
	if cut <= 0 {
		return ""
	}
	return fieldPath[:cut]
}

func isBodyFieldProvided(body map[string]interface{}, fieldPath string) bool {
	value, ok := bodyFieldValue(body, fieldPath)
	if !ok {
		return false
	}
	if value == nil {
		return false
	}
	if s, ok := value.(string); ok && s == "" {
		return false
	}
	return true
}

func bodyFieldValue(body map[string]interface{}, fieldPath string) (interface{}, bool) {
	cur := interface{}(body)
	for _, segment := range strings.Split(fieldPath, ".") {
		if segment == "" {
			return nil, false
		}
		arraySegment := strings.HasSuffix(segment, "[]")
		key := strings.TrimSuffix(segment, "[]")
		obj, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		next, ok := obj[key]
		if !ok {
			return nil, false
		}
		if arraySegment {
			items, ok := next.([]interface{})
			if !ok || len(items) == 0 {
				return nil, false
			}
			next = items[0]
		}
		cur = next
	}
	return cur, true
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

// replacePathParams fills URL-template placeholders and path-escapes each
// value as a single segment.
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

// addQueryParams appends non-body/file/skipped args as query parameters. Array
// values use OpenAPI's default form+explode style: ?ids=1&ids=2.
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

// appendQueryValue writes scalars once and arrays as repeated query keys.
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

// scalarToString returns a stable string form for scalar query/header values.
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

// createRequestBody materializes tool arguments into body bytes plus the
// matching Content-Type. Bytes are kept so logging can inspect them before the
// HTTP client consumes the request body.
func createRequestBody(routeConfig *RouteConfig, params map[string]interface{}) ([]byte, string, error) {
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
			return jsonData, "application/json", nil
		}
		return nil, "", nil

	default:
		if params != nil {
			jsonData, err := json.Marshal(params)
			if err != nil {
				return nil, "", fmt.Errorf("failed to marshal request body: %w", err)
			}
			return jsonData, "application/json", nil
		}
		return nil, "", nil
	}
}

func createMultipartBody(routeConfig *RouteConfig, params map[string]interface{}) ([]byte, string, error) {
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
		if value, exists := params[field.Name]; exists {
			if err := writer.WriteField(field.Name, fmt.Sprintf("%v", value)); err != nil {
				return nil, "", fmt.Errorf("failed to write form field: %w", err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("failed to close multipart writer: %w", err)
	}

	return body.Bytes(), writer.FormDataContentType(), nil
}
