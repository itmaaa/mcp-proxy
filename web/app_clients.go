package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"mcp-proxy/config"
	appModels "mcp-proxy/models"
	"mcp-proxy/utils"
)

type AppClientsAPI struct{}

func RegisterAppClientsAPI(mux *http.ServeMux) {
	if config.Cfg == nil || config.Cfg.AppAuth == nil || !config.Cfg.AppAuth.Enabled {
		return
	}
	db := config.MustDB()
	_ = db.AutoMigrate(&appModels.AppClient{})
	AppClientsAPI{}.Register(mux)
}

func (AppClientsAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("/mcp/api/app-clients", collection)
	mux.HandleFunc("/mcp/api/app-clients/", item)
}

func collection(w http.ResponseWriter, r *http.Request) {
	db := config.MustDB()
	switch r.Method {
	case http.MethodGet:
		var clients []appModels.AppClient
		if err := db.Order("name asc").Find(&clients).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range clients {
			clients[i].AppSecret = "***"
		}
		utils.WriteJSON(w, clients)

	case http.MethodPost:
		var req appModels.AppClient
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.WriteError(w, "invalid_request", "Failed to parse request body", http.StatusBadRequest)
			return
		}
		if req.Name == "" {
			utils.WriteError(w, "invalid_request", "name is required", http.StatusBadRequest)
			return
		}
		req.AppID = "app_" + uuid.New().String()[:8]
		req.AppSecret = generateSecret()
		req.Enabled = true
		if err := db.Create(&req).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		utils.WriteJSON(w, req)

	default:
		utils.WriteMethodNotAllowed(w)
	}
}

func item(w http.ResponseWriter, r *http.Request) {
	db := config.MustDB()
	idStr := strings.TrimPrefix(r.URL.Path, "/mcp/api/app-clients/")
	if idStr == "" {
		utils.WriteBadRequest(w, "ID required")
		return
	}

	var id uint
	if err := parseID(idStr, &id); err != nil {
		utils.WriteError(w, "invalid_id", "Invalid ID format", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		var client appModels.AppClient
		if err := db.First(&client, id).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				utils.WriteError(w, "not_found", "AppClient not found", http.StatusNotFound)
			} else {
				utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			}
			return
		}
		client.AppSecret = "***"
		utils.WriteJSON(w, client)

	case http.MethodPut:
		req, enabledSet, err := decodeAppClientWithEnabledCheck(r.Body)
		if err != nil {
			utils.WriteError(w, "invalid_request", "Failed to parse request body", http.StatusBadRequest)
			return
		}
		var client appModels.AppClient
		if err := db.First(&client, id).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				utils.WriteError(w, "not_found", "AppClient not found", http.StatusNotFound)
			} else {
				utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			}
			return
		}
		if req.Name != "" {
			client.Name = req.Name
		}
		if req.Description != "" {
			client.Description = req.Description
		}
		if enabledSet {
			client.Enabled = req.Enabled
		}
		if err := db.Save(&client).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		client.AppSecret = "***"
		utils.WriteJSON(w, client)

	case http.MethodDelete:
		if err := db.Delete(&appModels.AppClient{}, id).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		utils.WriteMethodNotAllowed(w)
	}
}

func generateSecret() string {
	return uuid.New().String()
}

func decodeAppClientWithEnabledCheck(body io.Reader) (appModels.AppClient, bool, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return appModels.AppClient{}, false, err
	}
	var req appModels.AppClient
	if err := json.Unmarshal(data, &req); err != nil {
		return appModels.AppClient{}, false, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err == nil {
		_, enabledSet := raw["enabled"]
		return req, enabledSet, nil
	}
	return req, false, nil
}

func parseID(s string, id *uint) error {
	var i int64
	i, err := json.Number(s).Int64()
	if err != nil {
		return err
	}
	*id = uint(i)
	return nil
}
