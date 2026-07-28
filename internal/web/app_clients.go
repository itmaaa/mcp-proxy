package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"mcp-proxy/internal/config"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AppClientsAPI struct {
	DB *gorm.DB
}

func NewAppClientsAPI(db *gorm.DB) *AppClientsAPI {
	return &AppClientsAPI{DB: db}
}

func RegisterAppClientsAPI(mux *http.ServeMux, cfg *config.Config) {
	if mux == nil || cfg == nil || cfg.AppAuth == nil || !cfg.AppAuth.Enabled {
		return
	}
	db := config.DB()
	if db == nil {
		if _, err := config.InitGlobalDBFromConfig(cfg); err != nil {
			return
		}
		db = config.DB()
	}
	_ = db.AutoMigrate(&appModels.AppClient{})
	NewAppClientsAPI(db).Register(mux)
}

func (api *AppClientsAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("/mcp/api/app-clients", api.collection)
	mux.HandleFunc("/mcp/api/app-clients/", api.item)
}

func (api *AppClientsAPI) collection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var clients []appModels.AppClient
		if err := api.DB.Order("name asc").Find(&clients).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		// Hide secrets in response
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
		// Generate AppID and AppSecret
		req.AppID = "app_" + uuid.New().String()[:8]
		req.AppSecret = generateSecret()
		req.Enabled = true
		if err := api.DB.Create(&req).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		utils.WriteJSON(w, req)

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (api *AppClientsAPI) item(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/mcp/api/app-clients/")
	if idStr == "" {
		http.Error(w, "ID required", http.StatusBadRequest)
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
		if err := api.DB.First(&client, id).Error; err != nil {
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
		var req appModels.AppClient
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.WriteError(w, "invalid_request", "Failed to parse request body", http.StatusBadRequest)
			return
		}
		var client appModels.AppClient
		if err := api.DB.First(&client, id).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				utils.WriteError(w, "not_found", "AppClient not found", http.StatusNotFound)
			} else {
				utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			}
			return
		}
		// Update fields
		if req.Name != "" {
			client.Name = req.Name
		}
		if req.Description != "" {
			client.Description = req.Description
		}
		client.Enabled = req.Enabled
		if err := api.DB.Save(&client).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		client.AppSecret = "***"
		utils.WriteJSON(w, client)

	case http.MethodDelete:
		if err := api.DB.Delete(&appModels.AppClient{}, id).Error; err != nil {
			utils.WriteError(w, "database_error", err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// generateSecret generates a random secret string
func generateSecret() string {
	return uuid.New().String()
}

// parseID parses a string ID into uint
func parseID(s string, id *uint) error {
	var i int64
	i, err := json.Number(s).Int64()
	if err != nil {
		return err
	}
	*id = uint(i)
	return nil
}
