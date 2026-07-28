package auth

import (
	"net/http"
	"time"

	"mcp-proxy/internal/auth/handlers"
	"mcp-proxy/internal/auth/middleware"
	"mcp-proxy/internal/auth/providers"
	"mcp-proxy/internal/config"
	"gorm.io/gorm"
)

// Service represents the authentication service
type Service struct {
	provider *providers.AppJWTProvider
	handler  *handlers.TokenHandler
}

// NewService creates a new authentication service
func NewService(cfg *config.AppAuthConfig, db *gorm.DB) (*Service, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}

	expiry := parseDuration(cfg.TokenExpiry, 24*time.Hour)
	provider := providers.NewAppJWTProvider(cfg.JWTSecret, expiry, db)

	return &Service{
		provider: provider,
		handler:  handlers.NewTokenHandler(provider),
	}, nil
}

// RegisterRoutes registers authentication routes
func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/auth/token", s.handler.HandleToken)
}

// Authenticate returns the authentication middleware
func (s *Service) Authenticate() func(http.Handler) http.Handler {
	return middleware.Authenticate(s.provider)
}

// GetProvider returns the JWT provider
func (s *Service) GetProvider() *providers.AppJWTProvider {
	return s.provider
}

// parseDuration parses a duration string with default fallback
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
