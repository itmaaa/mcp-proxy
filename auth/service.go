package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
	"mcp-proxy/auth/providers"
	"mcp-proxy/config"
	"mcp-proxy/logger"
	"mcp-proxy/utils"
)

// Auth constants
const (
	// AuthHeaderName is the name of the Authorization header
	AuthHeaderName = "Authorization"

	// AuthHeaderPrefix is the prefix for the Authorization header value
	AuthHeaderPrefix = "Bearer "

	// TokenQueryParam is the query parameter name for token
	TokenQueryParam = "token"
)

// AuthContext is the key type for the context
type authContextKey string

const (
	// AuthContextKey is used to store auth info in the request context
	AuthContextKey authContextKey = "auth"
)

// AuthInfo represents the authentication information stored in context
type AuthInfo struct {
	AppID   string
	AppName string
	Token   string
}

// Service represents the authentication service
type Service struct {
	provider *providers.AppJWTProvider
}

// NewService creates a new authentication service
func NewService(cfg *config.AppAuthConfig) (*Service, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}
	if cfg.JWTSecret == "" {
		return nil, fmt.Errorf("jwt_secret is required when auth is enabled")
	}

	expiry := parseDuration(cfg.TokenExpiry, 24*time.Hour)
	provider := providers.NewAppJWTProvider(cfg.JWTSecret, expiry)

	return &Service{
		provider: provider,
	}, nil
}

// Authenticate 是标准的 net/http 中间件签名(func(http.Handler) http.Handler),
// 把 next 包一层 JWT 校验后返回。直接以 method value `s.Authenticate` 形式传
// 给链式组合 API(chi.Use 等)也是兼容的。
func (s *Service) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Debug("Authenticate middleware request",
			zap.String("method", r.Method),
			zap.String("url", r.URL.String()),
			zap.String("remote_addr", r.RemoteAddr),
			zap.String("user_agent", r.UserAgent()),
		)
		token := extractToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
			return
		}

		client, err := s.provider.ValidateAccessToken(r.Context(), token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid_token", err.Error())
			return
		}

		ctx := context.WithValue(r.Context(), AuthContextKey, &AuthInfo{
			AppID:   client.AppID,
			AppName: client.Name,
			Token:   token,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// extractToken extracts the Bearer token from the request
func extractToken(r *http.Request) string {
	authHeader := r.Header.Get(AuthHeaderName)
	if strings.HasPrefix(authHeader, AuthHeaderPrefix) {
		return strings.TrimPrefix(authHeader, AuthHeaderPrefix)
	}
	return r.URL.Query().Get(TokenQueryParam)
}

// writeError writes a JSON error response with optional WWW-Authenticate header.
func writeError(w http.ResponseWriter, status int, code, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="MCP Server", error="%s", error_description="%s"`, code, message))
	}
	utils.WriteError(w, code, message, status)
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
