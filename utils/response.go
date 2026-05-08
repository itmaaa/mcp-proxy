package utils

import (
	"encoding/json"
	"net/http"

	"go.uber.org/zap"
	"mcp-proxy/logger"
)

// WriteJSON writes a JSON response with standard Content-Type header.
func WriteJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		logger.Error("Failed to encode JSON response", zap.Error(err))
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// WriteError writes a JSON error response with the given code, message and status.
func WriteError(w http.ResponseWriter, code, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": message,
	}); err != nil {
		logger.Error("Failed to encode error response", zap.Error(err))
	}
}

// Standard error response helpers for HTTP handlers.
func WriteBadRequest(w http.ResponseWriter, msg string) {
	WriteError(w, "invalid_request", msg, http.StatusBadRequest)
}

func WriteNotFound(w http.ResponseWriter, msg string) {
	WriteError(w, "not_found", msg, http.StatusNotFound)
}

func WriteInternalError(w http.ResponseWriter, msg string) {
	WriteError(w, "internal_error", msg, http.StatusInternalServerError)
}

func WriteServiceUnavailable(w http.ResponseWriter, msg string) {
	WriteError(w, "service_unavailable", msg, http.StatusServiceUnavailable)
}

func WriteMethodNotAllowed(w http.ResponseWriter) {
	WriteError(w, "method_not_allowed", "method not allowed", http.StatusMethodNotAllowed)
}
