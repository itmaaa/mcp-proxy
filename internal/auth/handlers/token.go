package handlers

import (
	"encoding/json"
	"net/http"

	"mcp-proxy/internal/auth/providers"
	"mcp-proxy/internal/logger"
	"go.uber.org/zap"
)

// TokenHandler handles token exchange requests
type TokenHandler struct {
	provider *providers.AppJWTProvider
}

// NewTokenHandler creates a new TokenHandler
func NewTokenHandler(provider *providers.AppJWTProvider) *TokenHandler {
	return &TokenHandler{
		provider: provider,
	}
}

// TokenRequest represents the request body for token exchange
type TokenRequest struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
}

// TokenResponse represents the response for successful token exchange
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

// HandleToken handles POST /auth/token requests
func (h *TokenHandler) HandleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req TokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeTokenError(w, "invalid_request", "Failed to parse request body", http.StatusBadRequest)
		return
	}

	if req.AppID == "" || req.AppSecret == "" {
		writeTokenError(w, "invalid_request", "app_id and app_secret are required", http.StatusBadRequest)
		return
	}

	// Validate credentials
	client, err := h.provider.ValidateAppCredentials(r.Context(), req.AppID, req.AppSecret)
	if err != nil {
		logger.Warn("Invalid app credentials",
			zap.String("app_id", req.AppID),
			zap.Error(err),
		)
		writeTokenError(w, "invalid_client", err.Error(), http.StatusUnauthorized)
		return
	}

	// Generate JWT token
	token, err := h.provider.GenerateToken(req.AppID)
	if err != nil {
		logger.Error("Failed to generate token",
			zap.String("app_id", req.AppID),
			zap.Error(err),
		)
		writeTokenError(w, "server_error", "Failed to generate token", http.StatusInternalServerError)
		return
	}

	logger.Info("Token generated successfully",
		zap.String("app_id", req.AppID),
		zap.String("app_name", client.Name),
	)

	resp := TokenResponse{
		AccessToken: token,
		ExpiresIn:   int64(h.provider.TokenExpiry().Seconds()),
		TokenType:   "Bearer",
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(resp)
}

// writeTokenError writes a JSON error response following OAuth2 error format
func writeTokenError(w http.ResponseWriter, code, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": message,
	})
}
