package web

import (
	"encoding/json"
	"net/http"

	"gorm.io/gorm"
	"mcp-proxy/config"
	"mcp-proxy/endpoint"
	appModels "mcp-proxy/models"
	"mcp-proxy/utils"
)

// RegisterEndpointsAPI registers endpoints routes.
func RegisterEndpointsAPI(mux *http.ServeMux) {
	db := config.MustDB()
	_ = db.AutoMigrate(&appModels.Endpoint{}, &appModels.SwaggerDoc{})
	mux.HandleFunc("/mcp/api/endpoints", handleEndpointsCollection)
	mux.HandleFunc("/mcp/api/endpoints/{name}", handleEndpointsItem)
	mux.HandleFunc("/mcp/api/endpoints/{name}/enabled", handleEndpointsToggleEnabled)
	mux.HandleFunc("/mcp/api/endpoints/{name}/reload", handleEndpointsReload)
}

func handleEndpointsCollection(w http.ResponseWriter, r *http.Request) {
	db := config.MustDB()
	switch r.Method {
	case http.MethodGet:
		var list []appModels.Endpoint
		if err := db.WithContext(r.Context()).Order("name asc").Find(&list).Error; err != nil {
			utils.WriteInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, list)
	case http.MethodPost:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			utils.WriteBadRequest(w, err.Error())
			return
		}
		if !applyAndPersist(r.Context(), w, &req, nil, enabledSet) {
			return
		}
		if req.Enabled {
			if err := endpoint.SetEndpointEnabled(r.Context(), req.Name, true); err != nil {
				utils.WriteInternalError(w, "saved but failed to start endpoint: "+err.Error())
				return
			}
		}
		utils.WriteJSON(w, map[string]any{"status": "ok", "port": req.Port})
	default:
		utils.WriteMethodNotAllowed(w)
	}
}

func handleEndpointsItem(w http.ResponseWriter, r *http.Request) {
	db := config.MustDB()
	name := r.PathValue("name")
	if name == "" {
		utils.WriteBadRequest(w, "name required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		var ep appModels.Endpoint
		if err := db.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
			utils.WriteNotFound(w, err.Error())
			return
		}
		utils.WriteJSON(w, ep)
	case http.MethodPut:
		req, enabledSet, err := decodeEndpointWithEnabledCheck(r.Body)
		if err != nil {
			utils.WriteBadRequest(w, err.Error())
			return
		}
		var existing appModels.Endpoint
		if err := db.WithContext(r.Context()).First(&existing, "name = ?", name).Error; err != nil {
			utils.WriteNotFound(w, err.Error())
			return
		}
		if !applyAndPersist(r.Context(), w, &req, &existing, enabledSet) {
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	case http.MethodDelete:
		if err := endpoint.DeleteEndpoint(r.Context(), name); err != nil {
			utils.WriteInternalError(w, err.Error())
			return
		}
		// 在同一事务中清理 endpoint 及其关联的 swagger_docs / swagger_paths，
		// 避免再次以同名创建时复用旧缓存与 path 开关状态。
		if err := db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
			if err := tx.Delete(&appModels.Endpoint{}, "name = ?", name).Error; err != nil {
				return err
			}
			if err := tx.Delete(&appModels.SwaggerDoc{}, "name = ?", name).Error; err != nil {
				return err
			}
			if err := tx.Delete(&appModels.SwaggerPath{}, "service_name = ?", name).Error; err != nil {
				return err
			}
			return nil
		}); err != nil {
			utils.WriteInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, map[string]string{"status": "ok"})
	default:
		utils.WriteMethodNotAllowed(w)
	}
}

func handleEndpointsToggleEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		utils.WriteMethodNotAllowed(w)
		return
	}
	db := config.MustDB()
	name := r.PathValue("name")
	if name == "" {
		utils.WriteBadRequest(w, "name required")
		return
	}
	var payload struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		utils.WriteBadRequest(w, "invalid json")
		return
	}
	var ep appModels.Endpoint
	if err := db.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		utils.WriteNotFound(w, err.Error())
		return
	}
	previous := ep.Enabled
	ep.Enabled = payload.Enabled
	// 必须 Select("enabled") 才能让 GORM 写入 false 值（避免被 default:true 覆盖）。
	if err := db.WithContext(r.Context()).Model(&ep).Select("enabled").Updates(&ep).Error; err != nil {
		utils.WriteInternalError(w, err.Error())
		return
	}
	if err := endpoint.SetEndpointEnabled(r.Context(), name, payload.Enabled); err != nil {
		ep.Enabled = previous
		_ = db.WithContext(r.Context()).Model(&ep).Select("enabled").Updates(&ep).Error
		utils.WriteInternalError(w, err.Error())
		return
	}
	utils.WriteJSON(w, map[string]any{"status": "ok", "enabled": ep.Enabled})
}

func handleEndpointsReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		utils.WriteMethodNotAllowed(w)
		return
	}
	db := config.MustDB()
	name := r.PathValue("name")
	if name == "" {
		utils.WriteBadRequest(w, "name required")
		return
	}
	var ep appModels.Endpoint
	if err := db.WithContext(r.Context()).First(&ep, "name = ?", name).Error; err != nil {
		utils.WriteNotFound(w, err.Error())
		return
	}
	if !ep.Enabled {
		utils.WriteBadRequest(w, "endpoint is disabled")
		return
	}
	if err := db.WithContext(r.Context()).Delete(&appModels.SwaggerDoc{}, "name = ?", name).Error; err != nil {
		utils.WriteInternalError(w, err.Error())
		return
	}
	if err := endpoint.ReloadEndpoint(r.Context(), name); err != nil {
		utils.WriteInternalError(w, err.Error())
		return
	}
	utils.WriteJSON(w, map[string]string{"status": "ok"})
}
