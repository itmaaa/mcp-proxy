// Package web hosts the dashboard / management HTTP API for mcp-proxy:
// CRUD over endpoints, swagger paths, and app clients. Each resource has its
// own *_handlers file; resource-specific helpers live in *_validation.go.
package web

import (
	"context"
	"encoding/json"
	"net/http"

	"mcp-proxy/internal/config"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/utils"
	"gorm.io/gorm"
)

// EndpointsAPI exposes /mcp/api/endpoints* and writes through to the
// EndpointRuntimeController so that DB mutations result in live FX-app
// lifecycle changes.
type EndpointsAPI struct {
	DB      *gorm.DB
	Runtime EndpointRuntimeController
}

// EndpointRuntimeController is the surface that the web layer needs from the
// runtime: start/stop/reload an endpoint by name. main.go provides the
// concrete implementation.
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
	db := ensureDB(cfg)
	if db == nil {
		return
	}
	_ = db.AutoMigrate(&appModels.Endpoint{})
	NewEndpointsAPI(db, runtime).Register(mux)
}

func (api *EndpointsAPI) Register(mux *http.ServeMux) {
	// Go 1.22+ ServeMux selects the most specific matching pattern, so the
	// /enabled and /reload routes win over /{name} for those URLs.
	mux.HandleFunc("/mcp/api/endpoints", api.collection)
	mux.HandleFunc("/mcp/api/endpoints/{name}", api.item)
	mux.HandleFunc("/mcp/api/endpoints/{name}/enabled", api.toggleEnabled)
	mux.HandleFunc("/mcp/api/endpoints/{name}/reload", api.reload)
}

func (api *EndpointsAPI) collection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var list []appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).Order("name asc").Find(&list).Error; err != nil {
			writeInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, list)
	case http.MethodPost:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			writeBadRequest(w, err.Error())
			return
		}
		if req.Port == 0 {
			req.Port = api.getNextPort(r.Context())
		}
		if !enabledSet {
			req.Enabled = true
		}
		if err := validateEndpoint(&req); err != nil {
			writeBadRequest(w, err.Error())
			return
		}
		if err := api.DB.WithContext(r.Context()).Save(&req).Error; err != nil {
			writeInternalError(w, err.Error())
			return
		}
		if req.Enabled && api.Runtime != nil {
			if err := api.Runtime.SetEndpointEnabled(r.Context(), req.Name, true); err != nil {
				writeInternalError(w, "saved but failed to start endpoint: "+err.Error())
				return
			}
		}
		utils.WriteJSON(w, map[string]any{"status": "ok", "port": req.Port})
	default:
		writeMethodNotAllowed(w)
	}
}

func (api *EndpointsAPI) item(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeBadRequest(w, "name required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		var ep appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
			writeNotFound(w, err.Error())
			return
		}
		utils.WriteJSON(w, ep)
	case http.MethodPut:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			writeBadRequest(w, err.Error())
			return
		}
		var existing appModels.Endpoint
		if err := api.DB.WithContext(r.Context()).First(&existing, "name = ?", name).Error; err != nil {
			writeNotFound(w, err.Error())
			return
		}
		if req.Port == 0 {
			req.Port = existing.Port
		}
		if !enabledSet {
			req.Enabled = existing.Enabled
		}
		if err := validateEndpoint(&req); err != nil {
			writeBadRequest(w, err.Error())
			return
		}
		req.CreatedAt = existing.CreatedAt
		if err := api.DB.WithContext(r.Context()).Save(&req).Error; err != nil {
			writeInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	case http.MethodDelete:
		if api.Runtime != nil {
			if err := api.Runtime.DeleteEndpoint(r.Context(), name); err != nil {
				writeInternalError(w, err.Error())
				return
			}
		}
		if err := api.DB.WithContext(r.Context()).Delete(&appModels.Endpoint{}, "name = ?", name).Error; err != nil {
			writeInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	default:
		writeMethodNotAllowed(w)
	}
}

func (api *EndpointsAPI) toggleEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeMethodNotAllowed(w)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		writeBadRequest(w, "name required")
		return
	}
	var payload struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeBadRequest(w, "invalid json")
		return
	}
	var ep appModels.Endpoint
	if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		writeNotFound(w, err.Error())
		return
	}
	previous := ep.Enabled
	ep.Enabled = payload.Enabled
	if err := api.DB.WithContext(r.Context()).Save(&ep).Error; err != nil {
		writeInternalError(w, err.Error())
		return
	}
	if api.Runtime != nil {
		if err := api.Runtime.SetEndpointEnabled(r.Context(), name, payload.Enabled); err != nil {
			ep.Enabled = previous
			_ = api.DB.WithContext(r.Context()).Save(&ep).Error
			writeInternalError(w, err.Error())
			return
		}
	}
	utils.WriteJSON(w, map[string]any{"status": "ok", "enabled": ep.Enabled})
}

func (api *EndpointsAPI) reload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		writeBadRequest(w, "name required")
		return
	}
	var ep appModels.Endpoint
	if err := api.DB.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		writeNotFound(w, err.Error())
		return
	}
	if !ep.Enabled {
		writeBadRequest(w, "endpoint is disabled")
		return
	}
	if err := api.DB.WithContext(r.Context()).Delete(&appModels.SwaggerDoc{}, "name = ?", name).Error; err != nil {
		writeInternalError(w, err.Error())
		return
	}
	if api.Runtime != nil {
		if err := api.Runtime.ReloadEndpoint(r.Context(), name); err != nil {
			writeInternalError(w, err.Error())
			return
		}
	}
	utils.WriteJSON(w, map[string]string{"status": "ok"})
}
