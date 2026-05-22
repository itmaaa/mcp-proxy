package web

import (
	"encoding/json"
	"net/http"
	"time"

	"gorm.io/gorm"
	"mcp-proxy/config"
	"mcp-proxy/endpoint"
	appModels "mcp-proxy/models"
	"mcp-proxy/registry"
	"mcp-proxy/utils"
)

// endpointView 是 GET /mcp/api/endpoints 的响应单元,在 DB row 之上叠加
// dashboard 关心的运行时状态。把它定义成 web 层私有结构,避免给 GORM
// model 加非持久化字段污染存储语义。
type endpointView struct {
	appModels.Endpoint
	// Status 给前端 .dot 上色用,枚举:
	//   green  — endpoint 已启动 + 上游可达
	//   yellow — endpoint 已启动 + 上游不可达(超时/refused/5xx)
	//   red    — endpoint 启用但启动失败,不在 registry 里
	//   gray   — 未启用,或刚启动尚未完成首轮探测
	Status      string     `json:"status"`
	ProbeAt     *time.Time `json:"probe_at,omitempty"`
	ProbeError  string     `json:"probe_error,omitempty"`
	ProbeMillis int64      `json:"probe_ms,omitempty"`
}

// computeEndpointStatus 把 DB 行 + registry 里的 probe 结果合成成单字
// 状态枚举,详细规则见 endpointView.Status 的注释。
func computeEndpointStatus(ep *appModels.Endpoint) endpointView {
	view := endpointView{Endpoint: *ep}
	if !ep.Enabled {
		view.Status = "gray"
		return view
	}
	entry := registry.Global.FindByService(ep.Name)
	if entry == nil {
		view.Status = "red"
		return view
	}
	probe := entry.Probe()
	if probe.At.IsZero() {
		// 启动成功但 health probe 还没跑完首轮,先按"未知"展示,
		// 几秒后会自动转绿/黄。
		view.Status = "gray"
		return view
	}
	at := probe.At
	view.ProbeAt = &at
	view.ProbeMillis = probe.Duration.Milliseconds()
	if probe.OK {
		view.Status = "green"
	} else {
		view.Status = "yellow"
		view.ProbeError = probe.Err
	}
	return view
}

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
		views := make([]endpointView, 0, len(list))
		for i := range list {
			views = append(views, computeEndpointStatus(&list[i]))
		}
		utils.WriteJSON(w, views)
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
