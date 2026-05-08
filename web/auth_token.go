package web

import (
	"encoding/json"
	"net/http"
	"time"

	"mcp-proxy/auth/providers"
	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/utils"

	"go.uber.org/zap"
)

type tokenRequest struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

// RegisterAuthTokenAPI registers the POST /auth/token endpoint.
func RegisterAuthTokenAPI(mux *http.ServeMux) {
	if config.Cfg == nil || config.Cfg.AppAuth == nil || !config.Cfg.AppAuth.Enabled {
		mux.HandleFunc("POST /auth/token", dummyTokenHandler)
		return
	}
	expiry := parseDuration(config.Cfg.AppAuth.TokenExpiry, 24*time.Hour)
	provider := providers.NewAppJWTProvider(config.Cfg.AppAuth.JWTSecret, expiry)

	mux.HandleFunc("POST /auth/token", func(w http.ResponseWriter, r *http.Request) {
		var req tokenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.WriteError(w, "invalid_request", "Failed to parse request body", http.StatusBadRequest)
			return
		}

		if req.AppID == "" || req.AppSecret == "" {
			utils.WriteError(w, "invalid_request", "app_id and app_secret are required", http.StatusBadRequest)
			return
		}

		client, err := provider.ValidateAppCredentials(r.Context(), req.AppID, req.AppSecret)
		if err != nil {
			logger.Warn("Invalid app credentials", zap.String("app_id", req.AppID), zap.Error(err))
			utils.WriteError(w, "invalid_client", err.Error(), http.StatusUnauthorized)
			return
		}

		token, err := provider.GenerateToken(req.AppID)
		if err != nil {
			logger.Error("Failed to generate token", zap.String("app_id", req.AppID), zap.Error(err))
			utils.WriteError(w, "server_error", "Failed to generate token", http.StatusInternalServerError)
			return
		}

		logger.Info("Token generated successfully",
			zap.String("app_id", req.AppID),
			zap.String("app_name", client.Name),
		)

		resp := tokenResponse{
			AccessToken: token,
			ExpiresIn:   int64(provider.TokenExpiry().Seconds()),
			TokenType:   "Bearer",
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(resp)
	})
}

func dummyTokenHandler(w http.ResponseWriter, r *http.Request) {
	resp := tokenResponse{
		AccessToken: "dummy-token",
		ExpiresIn:   86400,
		TokenType:   "Bearer",
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(resp)
}

func parseDuration(s string, defaultVal time.Duration) time.Duration {
	if s == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return defaultVal
	}
	return d
}
