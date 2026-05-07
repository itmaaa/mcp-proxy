package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"

	appModels "mcp-proxy/internal/models"
)

// validModes lists the server modes that may be set on an endpoint.
var validModes = map[string]bool{"http": true, "sse": true, "stdio": true}

// validAuthTypes lists the auth schemes that may be set on an endpoint.
var validAuthTypes = map[string]bool{"none": true, "basic": true, "bearer": true, "api_key": true}

// timeoutPattern matches valid Go duration format (e.g. "30s", "1m", "2h").
var timeoutPattern = regexp.MustCompile(`^\d+[smh]?$`)

// getNextPort returns the next available port (max port currently used + 1).
// Falls back to 8001 when there are no rows yet (COALESCE(MAX(port), 8000) + 1).
func (api *EndpointsAPI) getNextPort(ctx context.Context) int {
	var maxPort int
	api.DB.WithContext(ctx).Model(&appModels.Endpoint{}).Select("COALESCE(MAX(port), 8000)").Scan(&maxPort)
	return maxPort + 1
}

// validateEndpoint validates the endpoint payload and fills in defaults for
// any optional fields that the caller omitted. It mutates the input so the
// caller can persist it directly.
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

// decodeEndpointWithEnabledCheck decodes endpoint and reports whether the
// "enabled" field was explicitly present in the JSON payload.
//
// PUT semantics need the second flag because we want to preserve the existing
// row's Enabled value when the client did not send the field at all (vs.
// sending it as false).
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
