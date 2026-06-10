package web

import (
	"encoding/json"
	"net/http"

	"gorm.io/gorm"
	"mcp-proxy/config"
	appModels "mcp-proxy/models"
	"mcp-proxy/registry"
	"mcp-proxy/utils"
)

func RegisterToolsAPI(mux *http.ServeMux) {
	db := config.MustDB()
	_ = db.AutoMigrate(&appModels.SwaggerPath{})
	mux.HandleFunc("/mcp/api/tools", handleTools)
}

// GET /mcp/api/tools?service=name
// PUT /mcp/api/tools {service_name, path, enabled}
func handleTools(w http.ResponseWriter, r *http.Request) {
	db := config.MustDB()
	switch r.Method {
	case http.MethodGet:
		service := r.URL.Query().Get("service")
		var rows []appModels.SwaggerPath
		q := db.Model(&appModels.SwaggerPath{})
		if service != "" {
			q = q.Where("service_name = ?", service)
		}
		if err := q.Order("path asc").Find(&rows).Error; err != nil {
			utils.WriteInternalError(w, err.Error())
			return
		}
		utils.WriteJSON(w, rows)
	case http.MethodPut:
		var req struct {
			ServiceName string `json:"service_name"`
			Path        string `json:"path"`
			Enabled     bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.WriteBadRequest(w, "invalid json")
			return
		}
		if req.ServiceName == "" || req.Path == "" {
			utils.WriteBadRequest(w, "service_name and path are required")
			return
		}
		var path appModels.SwaggerPath
		if err := db.Where("service_name = ? AND path = ?", req.ServiceName, req.Path).First(&path).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				utils.WriteNotFound(w, "tool path not found")
			} else {
				utils.WriteInternalError(w, err.Error())
			}
			return
		}
		if err := db.Model(&path).Update("enabled", req.Enabled).Error; err != nil {
			utils.WriteInternalError(w, err.Error())
			return
		}
		// Trigger tools reload for the affected service
		if e := registry.Global.FindByService(req.ServiceName); e != nil && e.Server != nil {
			e.Server.Restart()
		}
		utils.WriteJSON(w, map[string]any{"status": "ok"})
	default:
		utils.WriteMethodNotAllowed(w)
	}
}
