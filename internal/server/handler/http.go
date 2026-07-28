// Package handler provides HTTP request handling for the MCP server.
package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"mcp-proxy/internal/auth"
)

// Handler manages HTTP request handling and middleware configuration.
type Handler struct {
	auth *auth.Service
}

// NewHandler creates a new HTTP handler.
func NewHandler(auth *auth.Service) *Handler {
	return &Handler{
		auth: auth,
	}
}

// CreateHTTPHandler creates an HTTP handler with the appropriate middleware stack.
// If authentication is enabled, it adds authentication middleware to protected routes.
func (h *Handler) CreateHTTPHandler(mcpHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", ServeHTTP)

	// Set up authentication routes and middleware if enabled
	if h.auth != nil {
		h.auth.RegisterRoutes(mux)
		mux.Handle("/", h.auth.Authenticate()(mcpHandler))
		return mux
	} else {
		mux.Handle("/", mcpHandler)
		//logger.Info("Running without authentication")
		return mux
	}
}

func ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 只响应 GET 请求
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
