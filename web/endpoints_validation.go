package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"

	"mcp-proxy/config"
	appModels "mcp-proxy/models"
	"mcp-proxy/utils"

	"gorm.io/gorm"
)

var validModes = map[string]bool{"http": true, "sse": true, "stdio": true}
var validAuthTypes = map[string]bool{"none": true, "basic": true, "bearer": true, "api_key": true}
var timeoutPattern = regexp.MustCompile(`^\d+[smh]?$`)

// getNextPort 在 max(port)+1 起最多探测 maxProbeAttempts 个端口，跳过被
// 外部进程占用的端口，返回第一个可用的。全部都不可用时返回 maxPort+1
// 让上层 probe 给出明确错误（避免静默无限循环）。
//
// host 应当跟实际启动时使用的一样（空串时默认 0.0.0.0），否则可能出现
// "用 127.0.0.1 探通过但用 0.0.0.0 启动失败"的不一致。
func getNextPort(ctx context.Context, host string) int {
	if host == "" {
		host = "0.0.0.0"
	}
	var maxPort int
	config.MustDB().WithContext(ctx).Model(&appModels.Endpoint{}).Select("COALESCE(MAX(port), 8000)").Scan(&maxPort)
	const maxProbeAttempts = 100
	for offset := 1; offset <= maxProbeAttempts; offset++ {
		p := maxPort + offset
		if p > 65535 {
			break
		}
		if probePortAvailable(host, p) == nil {
			return p
		}
	}
	return maxPort + 1
}

// probePortAvailable 试探性 net.Listen + 立即关闭，验证端口是否可用。
// host 必须与实际启动一致（0.0.0.0 / 127.0.0.1 等），避免 probe 跟实际
// 启动用不同 host 时漏报。
//
// 注意 TOCTOU：close 与真正的 OnStart 之间存在窗口期，外部进程可能在该
// 窗口内抢占端口。这种极小概率场景由 server.startHTTPServer 中同步的
// net.Listen + signalReady 兜底（POST 仍会拿到 5xx 而非静默成功）。
func probePortAvailable(host string, port int) error {
	addr := fmt.Sprintf("%s:%d", host, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("port %d on %s is not available: %v", port, host, err)
	}
	_ = ln.Close()
	return nil
}

func validateEndpoint(req *appModels.Endpoint) error {
	if req.Name == "" {
		return fmt.Errorf("name is required")
	}
	if req.BaseURL == "" {
		return fmt.Errorf("base_url is required")
	}
	if _, err := url.Parse(req.BaseURL); err != nil {
		return fmt.Errorf("base_url is invalid: %v", err)
	}
	if req.GatewayURL != "" {
		if _, err := url.Parse(req.GatewayURL); err != nil {
			return fmt.Errorf("gateway_url is invalid: %v", err)
		}
	}
	if req.Port == 0 {
		return fmt.Errorf("port is required")
	}
	if req.Port < 1 || req.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if req.Mode == "" {
		req.Mode = "http"
	}
	if !validModes[req.Mode] {
		return fmt.Errorf("mode must be one of: http, sse, stdio")
	}
	if req.AuthType == "" {
		req.AuthType = "none"
	}
	if !validAuthTypes[req.AuthType] {
		return fmt.Errorf("auth_type must be one of: none, basic, bearer, api_key")
	}
	if req.Host == "" {
		req.Host = "0.0.0.0"
	}
	if req.Timeout == "" {
		req.Timeout = "10s"
	}
	if !timeoutPattern.MatchString(req.Timeout) {
		return fmt.Errorf("timeout must be in format like 30s, 1m, 2h")
	}
	if req.AuthType != "none" && req.AuthConfig == nil {
		req.AuthConfig = make(map[string]string)
	}
	return nil
}

// checkPortUnique 确保 req.Port 没有被其他 endpoint 占用。
// 注意：仅防"同库内端口冲突"，无法挡住端口被外部进程占用的情况
// （那种场景需要在启动时真正 net.Listen 才能发现）。
func checkPortUnique(ctx context.Context, req *appModels.Endpoint) error {
	var conflict appModels.Endpoint
	err := config.MustDB().WithContext(ctx).
		Where("port = ? AND name <> ?", req.Port, req.Name).
		First(&conflict).Error
	if err == nil {
		return fmt.Errorf("port %d is already used by endpoint %q", req.Port, conflict.Name)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("port uniqueness check failed: %v", err)
	}
	return nil
}

func applyAndPersist(ctx context.Context, w http.ResponseWriter, req, existing *appModels.Endpoint, enabledSet bool) bool {
	db := config.MustDB()
	if existing == nil {
		if req.Port == 0 {
			req.Port = getNextPort(ctx, req.Host)
		}
		if !enabledSet {
			req.Enabled = true
		}
	} else {
		if req.Port == 0 {
			req.Port = existing.Port
		}
		if !enabledSet {
			req.Enabled = existing.Enabled
		}
		req.CreatedAt = existing.CreatedAt
	}
	if err := validateEndpoint(req); err != nil {
		utils.WriteBadRequest(w, err.Error())
		return false
	}
	if err := checkPortUnique(ctx, req); err != nil {
		utils.WriteBadRequest(w, err.Error())
		return false
	}
	// 端口预连：把"启动时才发现的端口冲突"前置到写库前，避免半成功状态。
	// 跳过条件：
	//   - STDIO 模式不占用 TCP 端口
	//   - PUT 时端口未变化（自己正在 listen 着，probe 必然冲突）
	if req.Mode != "stdio" && (existing == nil || existing.Port != req.Port) {
		if err := probePortAvailable(req.Host, req.Port); err != nil {
			utils.WriteBadRequest(w, err.Error())
			return false
		}
	}
	// 必须显式区分 Create 与 Update，并在两种路径都 Select("*")，
	// 否则 GORM 会忽略 bool 零值 (false)，让列默认值 default:true 把 enabled
	// 强行改回 true（导致用户无法以 disabled 状态保存 endpoint）。
	var saveErr error
	if existing == nil {
		saveErr = db.WithContext(ctx).Select("*").Create(req).Error
	} else {
		saveErr = db.WithContext(ctx).Select("*").Updates(req).Error
	}
	if saveErr != nil {
		utils.WriteInternalError(w, saveErr.Error())
		return false
	}
	return true
}

func decodeEndpointWithEnabledCheck(body io.Reader) (appModels.Endpoint, bool, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return appModels.Endpoint{}, false, fmt.Errorf("failed to read request body")
	}
	var req appModels.Endpoint
	if err := json.Unmarshal(data, &req); err != nil {
		return appModels.Endpoint{}, false, fmt.Errorf("invalid json: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err == nil {
		_, enabledSet := raw["enabled"]
		return req, enabledSet, nil
	}
	return req, false, nil
}
