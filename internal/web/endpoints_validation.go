package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

// applyAndPersist runs the shared "merge defaults → validate → save" pipeline
// for both POST (create) and PUT (update) on /mcp/api/endpoints. existing must
// be nil on creates and non-nil on updates; enabledSet indicates whether the
// client explicitly sent the "enabled" field in the JSON payload (so we can
// distinguish "use default" from "client said false").
//
// On failure it writes the JSON error response and returns false; the caller
// should bail out immediately. On success returns true.
func (api *EndpointsAPI) applyAndPersist(
	ctx context.Context,
	w http.ResponseWriter,
	req, existing *appModels.Endpoint,
	enabledSet bool,
) bool {
	if existing == nil {
		// Create: assign next free port and default Enabled=true when omitted.
		if req.Port == 0 {
			req.Port = api.getNextPort(ctx)
		}
		if !enabledSet {
			req.Enabled = true
		}
	} else {
		// Update: preserve port, enabled and creation time when omitted.
		if req.Port == 0 {
			req.Port = existing.Port
		}
		if !enabledSet {
			req.Enabled = existing.Enabled
		}
		req.CreatedAt = existing.CreatedAt
	}
	if err := validateEndpoint(req); err != nil {
		writeBadRequest(w, err.Error())
		return false
	}
	if err := api.DB.WithContext(ctx).Save(req).Error; err != nil {
		writeInternalError(w, err.Error())
		return false
	}
	return true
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
