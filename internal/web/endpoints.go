package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"mcp-proxy/internal/config"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/utils"
	"gorm.io/gorm"
)

type EndpointsAPI struct {
	DB      *gorm.DB
	Runtime EndpointRuntimeController
}

type EndpointRuntimeController interface {
	ReloadEndpoint(ctx context.Context, name string) error
	SetEndpointEnabled(ctx context.Context, name string, enabled bool) error
	DeleteEndpoint(ctx context.Context, name string) error
}

func NewEndpointsAPI(db *gorm.DB, runtime EndpointRuntimeController) *EndpointsAPI {
	return &EndpointsAPI{DB: db, Runtime: runtime}
}

// RegisterEndpointsAPI initializes GORM from config and registers endpoints routes
func RegisterEndpointsAPI(mux *http.ServeMux, cfg *config.Config, runtime EndpointRuntimeController) {
	if mux == nil || cfg == nil {
		return
	}
	db := config.DB()
	if db == nil {
		if _, err := config.InitGlobalDBFromConfig(cfg); err != nil {
			return
		}
		db = config.DB()
	}
	_ = db.AutoMigrate(&appModels.Endpoint{})
	NewEndpointsAPI(db, runtime).Register(mux)
}

func (api *EndpointsAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("/mcp/api/endpoints", api.collection)
	mux.HandleFunc("/mcp/api/endpoints/", api.item)
}

// validModes and validAuthTypes define allowed values
var validModes = map[string]bool{"http": true, "sse": true, "stdio": true}
var validAuthTypes = map[string]bool{"none": true, "basic": true, "bearer": true, "api_key": true}

// timeoutPattern matches valid Go duration format
var timeoutPattern = regexp.MustCompile(`^\d+[smh]?$`)

// getNextPort returns the next available port (max port + 1)
func (api *EndpointsAPI) getNextPort(ctx context.Context) int {
	var maxPort int
	api.DB.WithContext(ctx).Model(&appModels.Endpoint{}).Select("COALESCE(MAX(port), 8000)").Scan(&maxPort)
	return maxPort + 1
}

// validateEndpoint validates and sets defaults for endpoint fields
func validateEndpoint(req *appModels.Endpoint) error {
	// Required fields
	if req.Name == "" {
		return fmt.Errorf("name is required")
	}
	if req.BaseURL == "" {
		return fmt.Errorf("base_url is required")
	}

	// Validate base_url format
	if _, err := url.Parse(req.BaseURL); err != nil {
		return fmt.Errorf("base_url is invalid: %v", err)
	}

	// Validate gateway_url format if provided
	if req.GatewayURL != "" {
		if _, err := url.Parse(req.GatewayURL); err != nil {
			return fmt.Errorf("gateway_url is invalid: %v", err)
		}
	}

	// Port validation
	if req.Port == 0 {
		return fmt.Errorf("port is required")
	}
	if req.Port < 1 || req.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}

	// Validate mode
	if req.Mode == "" {
		req.Mode = "http"
	}
	if !validModes[req.Mode] {
		return fmt.Errorf("mode must be one of: http, sse, stdio")
	}

	// Validate auth_type
	if req.AuthType == "" {
		req.AuthType = "none"
	}
	if !validAuthTypes[req.AuthType] {
		return fmt.Errorf("auth_type must be one of: none, basic, bearer, api_key")
	}

	// Set default host
	if req.Host == "" {
		req.Host = "0.0.0.0"
	}

	// Set default timeout
	if req.Timeout == "" {
		req.Timeout = "10s"
	}
	// Validate timeout format
	if !timeoutPattern.MatchString(req.Timeout) {
		return fmt.Errorf("timeout must be in format like 30s, 1m, 2h")
	}

	// Validate auth_config based on auth_type
	if req.AuthType != "none" && req.AuthConfig == nil {
		req.AuthConfig = make(map[string]string)
	}

	return nil
}

func (api *EndpointsAPI) collection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var list []appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).Order("name asc").Find(&list).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		utils.WriteJSON(w, list)
	case http.MethodPost:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Auto-assign port if not provided
		if req.Port == 0 {
			req.Port = api.getNextPort(r.Context())
		}
		// Set default enabled if not explicitly set
		if !enabledSet {
			req.Enabled = true
		}
		// Validate and set defaults
		if err := validateEndpoint(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := api.DB.WithContext(r.Context()).Save(&req).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req.Enabled && api.Runtime != nil {
			if err := api.Runtime.SetEndpointEnabled(r.Context(), req.Name, true); err != nil {
				http.Error(w, "saved but failed to start endpoint: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
		utils.WriteJSON(w, map[string]any{"status": "ok", "port": req.Port})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (api *EndpointsAPI) item(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/mcp/api/endpoints/")
	if name == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	if strings.HasSuffix(name, "/enabled") {
		api.toggleEnabled(w, r, strings.TrimSuffix(name, "/enabled"))
		return
	}
	if strings.HasSuffix(name, "/reload") {
		api.reload(w, r, strings.TrimSuffix(name, "/reload"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		var ep appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		utils.WriteJSON(w, ep)
	case http.MethodPut:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var existing appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).First(&existing, "name = ?", name).Error; err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		// Preserve port if not provided
		if req.Port == 0 {
			req.Port = existing.Port
		}
		// Preserve enabled when client did not send the field explicitly
		if !enabledSet {
			req.Enabled = existing.Enabled
		}
		if err := validateEndpoint(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.CreatedAt = existing.CreatedAt
		if err := api.DB.WithContext(r.Context()).Save(&req).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	case http.MethodDelete:
		if api.Runtime != nil {
			if err := api.Runtime.DeleteEndpoint(r.Context(), name); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		if err := api.DB.WithContext(r.Context()).Delete(&appModels.Endpoint{}, "name = ?", name).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (api *EndpointsAPI) toggleEnabled(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	var ep appModels.Endpoint
	if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	previous := ep.Enabled
	ep.Enabled = payload.Enabled
	if err := api.DB.WithContext(r.Context()).Save(&ep).Error; err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if api.Runtime != nil {
		if err := api.Runtime.SetEndpointEnabled(r.Context(), name, payload.Enabled); err != nil {
			ep.Enabled = previous
			_ = api.DB.WithContext(r.Context()).Save(&ep).Error
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	utils.WriteJSON(w, map[string]any{"status": "ok", "enabled": ep.Enabled})
}

func (api *EndpointsAPI) reload(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var ep appModels.Endpoint
	if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if !ep.Enabled {
		http.Error(w, "endpoint is disabled", http.StatusBadRequest)
		return
	}
	if err := api.DB.WithContext(r.Context()).Delete(&appModels.SwaggerDoc{}, "name = ?", name).Error; err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if api.Runtime != nil {
		if err := api.Runtime.ReloadEndpoint(r.Context(), name); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	utils.WriteJSON(w, map[string]string{"status": "ok"})
}

func decodeEndpoint(body io.Reader) (appModels.Endpoint, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return appModels.Endpoint{}, fmt.Errorf("failed to read request body")
	}
	var req appModels.Endpoint
	if err := json.Unmarshal(data, &req); err != nil {
		return appModels.Endpoint{}, fmt.Errorf("invalid json: %v", err)
	}
	return req, nil
}

// decodeEndpointWithEnabledCheck decodes endpoint and checks if "enabled" field was explicitly set
func decodeEndpointWithEnabledCheck(body io.Reader) (appModels.Endpoint, bool, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return appModels.Endpoint{}, false, fmt.Errorf("failed to read request body")
	}
	var req appModels.Endpoint
	if err := json.Unmarshal(data, &req); err != nil {
		return appModels.Endpoint{}, false, fmt.Errorf("invalid json: %v", err)
	}
	// Check if "enabled" field exists in raw JSON
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err == nil {
		_, enabledSet := raw["enabled"]
		return req, enabledSet, nil
	}
	return req, false, nil
}
