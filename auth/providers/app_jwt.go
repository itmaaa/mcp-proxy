package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"gorm.io/gorm"
	"mcp-proxy/config"
	appModels "mcp-proxy/models"
)

// AppJWTProvider handles JWT token generation and validation for app clients
type AppJWTProvider struct {
	jwtSecret   []byte
	tokenExpiry time.Duration
}

// NewAppJWTProvider creates a new JWT provider for app authentication
func NewAppJWTProvider(secret string, expiry time.Duration) *AppJWTProvider {
	return &AppJWTProvider{
		jwtSecret:   []byte(secret),
		tokenExpiry: expiry,
	}
}

// GenerateToken creates a new JWT token for a given app_id
func (p *AppJWTProvider) GenerateToken(appID string) (string, error) {
	now := time.Now()
	claims := map[string]interface{}{
		"app_id": appID,
		"iat":    jwt.NewNumericDate(now),
		"exp":    jwt.NewNumericDate(now.Add(p.tokenExpiry)),
	}

	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.HS256,
		Key:       p.jwtSecret,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create signer: %w", err)
	}

	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		return "", fmt.Errorf("failed to serialize token: %w", err)
	}

	return token, nil
}

// ValidateAccessToken validates a JWT token and returns the app client.
func (p *AppJWTProvider) ValidateAccessToken(ctx context.Context, token string) (*appModels.AppClient, error) {
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.HS256})
	if err != nil {
		return nil, fmt.Errorf("invalid token format: %w", err)
	}

	var claims map[string]interface{}
	if err := parsed.Claims(p.jwtSecret, &claims); err != nil {
		return nil, fmt.Errorf("token verification failed: %w", err)
	}

	// Validate expiry
	if exp, ok := claims["exp"].(float64); ok && time.Now().After(time.Unix(int64(exp), 0)) {
		return nil, fmt.Errorf("token expired")
	}

	appID, _ := claims["app_id"].(string)
	if appID == "" {
		return nil, fmt.Errorf("invalid token: missing app_id")
	}

	// Lookup app client in database
	var client appModels.AppClient
	if err := config.MustDB().WithContext(ctx).Where("app_id = ? AND enabled = ?", appID, true).First(&client).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("app client not found or disabled")
		}
		return nil, fmt.Errorf("database error: %w", err)
	}

	return &client, nil
}

// ValidateAppCredentials validates app_id and app_secret, returns AppClient if valid
func (p *AppJWTProvider) ValidateAppCredentials(ctx context.Context, appID, appSecret string) (*appModels.AppClient, error) {
	var client appModels.AppClient
	if err := config.MustDB().WithContext(ctx).Where("app_id = ? AND enabled = ?", appID, true).First(&client).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("app client not found or disabled")
		}
		return nil, fmt.Errorf("database error: %w", err)
	}

	if client.AppSecret != appSecret {
		return nil, fmt.Errorf("invalid app_secret")
	}

	return &client, nil
}

// TokenExpiry returns the configured token expiry duration
func (p *AppJWTProvider) TokenExpiry() time.Duration {
	return p.tokenExpiry
}
