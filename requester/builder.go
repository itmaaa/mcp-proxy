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

	// 默认不启用 body 自动包装兜底——proxy 严格按 inputSchema 处理参数，把
	// 错误信号完整透传给客户端。需要救援弱 LLM 的常见错误调用（顶层平铺 body
	// 字段被自动搬进 {"body":{...}}）时，取消下一行的注释即可启用。autoWrapBodyFields
	// 函数和单测保持就绪，启用/关闭只是一行注释的改动。
	// params = autoWrapBodyFields(b.routeConfig, params)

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

	// Create the HTTP request. nil body 这里要保持 nil 而不是空 bytes.Reader,
	// 否则 GET 请求会被加上 Content-Length: 0 让某些上游识别为有 body 拒掉。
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

// autoWrapBodyFields 兜底救援弱 LLM 的常见错误调用：当 args 顶层平铺了只在
// body schema 里出现的字段（即不与 path/query/header 字段名冲突），且 args
// 里没有显式给出 body 对象时，把这些字段搬进一个新建的 body 对象里。
//
// **当前默认不启用**——BuildRequest 入口处对本函数的调用是注释状态。需要时
// 取消那行注释即可启用，启用后每次救援都会打 Warn 日志方便排查并提醒客户端
// 改正参数格式。
//
// 设计要点：
//   - 仅在 args["body"] 不是 object 时触发（已有正确 body 不动，避免合并冲突）
//   - 仅搬运 "只在 body 出现" 的字段，path/query/header 同名字段保持现有路由
//     语义，避免歧义
//   - multipart 工具 (FileUpload != nil) 不参与，因为 multipart 本来就是平铺
//   - 不是修改入参 map：返回一个新 map（虽然可以原地改，但显式返回更易测试）
//   - 每次触发都打 Warn 日志，方便客户端侧排查并改正
//
// 返回的 params 必须用于后续构造请求；如果没有任何字段需要搬运，原 params
// 原样返回（同一引用）以避免无谓的 map 拷贝。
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

	// 已经"被占用"的顶层名字：path/query/header 字段。这些字段即使和 body 同名
	// 也不应当被搬走，按现有路由规则处理。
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

	// 待搬运字段：在 BodyFields 顶层（不含 dot/array 后缀的拍平嵌套）出现 &&
	// 在 args 顶层出现 && 不被 path/query/header 占用 && 不是保留 key (body / file)。
	// BodyFields 是 dot-notation 拍平形式（user.name / tags[]），fallback 只关心
	// 顶层属性，嵌套字段由调用方自己负责构造。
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

	sort.Strings(moved) // 日志输出稳定，方便测试断言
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

// createRequestBody 把 tool arguments 物化成 []byte 形式的请求 body 以及
// 对应的 Content-Type。返回 []byte 而不是 io.Reader 是为了让 requester 能
// 把 body 直接打到日志里(io.Reader 一旦被 http.Client.Do 读了就消费掉)。
// 调用方把这块字节用 bytes.NewReader 包装后塞给 http.NewRequest 即可。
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
