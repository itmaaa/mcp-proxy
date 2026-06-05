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

// getNextPort starts from max(port)+1 and probes a bounded range for the first
// available TCP port. If none is free, it returns maxPort+1 and lets the normal
// validation path report the concrete bind error.
//
// host must match the later listen host to avoid probing a different address.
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

// probePortAvailable validates a port with net.Listen followed by immediate
// close, using the same host as the real server start.
//
// There is still a small TOCTOU window; startHTTPServer's real Listen remains
// the final source of truth.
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

// checkPortUnique prevents port conflicts between stored endpoints. External
// process conflicts are detected by the listen probe/start path.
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
	// Probe changed TCP ports before saving to avoid half-created endpoints.
	// STDIO has no TCP port, and unchanged update ports are already listening.
	if req.Mode != "stdio" && (existing == nil || existing.Port != req.Port) {
		if err := probePortAvailable(req.Host, req.Port); err != nil {
			utils.WriteBadRequest(w, err.Error())
			return false
		}
	}
	// Select("*") ensures false bool values are persisted on both create and
	// update paths.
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
