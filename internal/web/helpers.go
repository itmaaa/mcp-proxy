package web

import (
	"net/http"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/utils"
	"gorm.io/gorm"
)

// ensureDB returns the global *gorm.DB, lazily initializing it from cfg if needed.
// Returns nil if the DB is unavailable. Callers should treat nil as a hard failure.
func ensureDB(cfg *config.Config) *gorm.DB {
	if db := config.DB(); db != nil {
		return db
	}
	if cfg == nil {
		return nil
	}
	if _, err := config.InitGlobalDBFromConfig(cfg); err != nil {
		return nil
	}
	return config.DB()
}

// Error response helpers — keep the JSON shape consistent across all web handlers.
// Codes mirror the conventions already used by AppClientsAPI (see app_clients.go).

func writeBadRequest(w http.ResponseWriter, msg string) {
	utils.WriteError(w, "invalid_request", msg, http.StatusBadRequest)
}

func writeNotFound(w http.ResponseWriter, msg string) {
	utils.WriteError(w, "not_found", msg, http.StatusNotFound)
}

func writeInternalError(w http.ResponseWriter, msg string) {
	utils.WriteError(w, "internal_error", msg, http.StatusInternalServerError)
}

func writeServiceUnavailable(w http.ResponseWriter, msg string) {
	utils.WriteError(w, "service_unavailable", msg, http.StatusServiceUnavailable)
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	utils.WriteError(w, "method_not_allowed", "method not allowed", http.StatusMethodNotAllowed)
}
