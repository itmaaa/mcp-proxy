// Package handler provides HTTP request handling for the MCP server.
package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"mcp-proxy/auth"
)

// CreateHTTPHandler creates an HTTP handler with authentication middleware.
// Auth routes (/auth/token) are registered on Dashboard, not here.
func CreateHTTPHandler(auth *auth.Service, mcpHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", ServeHealth)

	if auth != nil {
		mux.Handle("/", auth.Authenticate()(mcpHandler))
	} else {
		mux.Handle("/", mcpHandler)
	}

	return mux
}

// ServeHealth responds to health check requests.
func ServeHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	response := map[string]interface{}{
		"status":    "healthy",
		"service":   "mcp-proxy",
		"timestamp": time.Now().Unix(),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(response)
}
