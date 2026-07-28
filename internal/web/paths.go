package web

import (
	"encoding/json"
	"net/http"

	"mcp-proxy/internal/config"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/registry"
)

type PathsAPI struct {
	reg *registry.ServerRegistry
}

func RegisterPathsAPI(mux *http.ServeMux, cfg *config.Config, reg *registry.ServerRegistry) {
	if mux == nil || cfg == nil {
		return
	}
	if config.DB() == nil {
		if _, err := config.InitGlobalDBFromConfig(cfg); err != nil {
			return
		}
	}
	_ = config.DB().AutoMigrate(&appModels.SwaggerPath{})
	api := &PathsAPI{reg: reg}
	mux.HandleFunc("/mcp/api/paths", api.collection)
}

// GET /mcp/api/paths?service=name
// PUT /mcp/api/paths {service_name, path, enabled}
func (p *PathsAPI) collection(w http.ResponseWriter, r *http.Request) {
	db := config.DB()
	if db == nil {
		http.Error(w, "db not ready", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		service := r.URL.Query().Get("service")
		var rows []appModels.SwaggerPath
		q := db.Model(&appModels.SwaggerPath{})
		if service != "" {
			q = q.Where("service_name = ?", service)
		}
		if err := q.Order("path asc").Find(&rows).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(rows)
	case http.MethodPut:
		var req struct {
			ServiceName string `json:"service_name"`
			Path        string `json:"path"`
			Enabled     bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if req.ServiceName == "" || req.Path == "" {
			http.Error(w, "service_name and path are required", http.StatusBadRequest)
			return
		}
		if err := db.Model(&appModels.SwaggerPath{}).
			Where("service_name = ? AND path = ?", req.ServiceName, req.Path).
			Update("enabled", req.Enabled).Error; err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// 触发对应服务的工具重载
		if p.reg != nil {
			if e := p.reg.FindByService(req.ServiceName); e != nil && e.Server != nil {
				e.Server.ReloadToolsFromDB()
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
