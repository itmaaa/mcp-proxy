package providers

import (
	"context"
	"fmt"
	"time"

	appModels "mcp-proxy/internal/models"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"gorm.io/gorm"
)

// UserInfo represents authenticated user information
type UserInfo struct {
	ID       string
	Email    string
	Name     string
	Picture  string
	Metadata map[string]interface{}
}

// AppJWTClaims contains custom JWT claims for app authentication
type AppJWTClaims struct {
	AppID string `json:"app_id"`
	jwt.Claims
}

// AppJWTProvider handles JWT token generation and validation for app clients
type AppJWTProvider struct {
	jwtSecret   []byte
	tokenExpiry time.Duration
	db          *gorm.DB
}

// NewAppJWTProvider creates a new JWT provider for app authentication
func NewAppJWTProvider(secret string, expiry time.Duration, db *gorm.DB) *AppJWTProvider {
	return &AppJWTProvider{
		jwtSecret:   []byte(secret),
		tokenExpiry: expiry,
		db:          db,
	}
}

// GenerateToken creates a new JWT token for a given app_id
func (p *AppJWTProvider) GenerateToken(appID string) (string, error) {
	now := time.Now()
	claims := AppJWTClaims{
		AppID: appID,
		Claims: jwt.Claims{
			IssuedAt: jwt.NewNumericDate(now),
			Expiry:   jwt.NewNumericDate(now.Add(p.tokenExpiry)),
		},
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

// ValidateAccessToken validates a JWT token and returns app info
func (p *AppJWTProvider) ValidateAccessToken(ctx context.Context, token string) (*UserInfo, error) {
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.HS256})
	if err != nil {
		return nil, fmt.Errorf("invalid token format: %w", err)
	}

	var claims AppJWTClaims
	if err := parsed.Claims(p.jwtSecret, &claims); err != nil {
		return nil, fmt.Errorf("token verification failed: %w", err)
	}

	// Validate expiry
	if claims.Expiry != nil && time.Now().After(claims.Expiry.Time()) {
		return nil, fmt.Errorf("token expired")
	}

	// Lookup app client in database
	var client appModels.AppClient
	if err := p.db.WithContext(ctx).Where("app_id = ? AND enabled = ?", claims.AppID, true).First(&client).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("app client not found or disabled")
		}
		return nil, fmt.Errorf("database error: %w", err)
	}

	return &UserInfo{
		ID:   claims.AppID,
		Name: client.Name,
		Metadata: map[string]interface{}{
			"app_id":   claims.AppID,
			"app_name": client.Name,
		},
	}, nil
}

// ValidateAppCredentials validates app_id and app_secret, returns AppClient if valid
func (p *AppJWTProvider) ValidateAppCredentials(ctx context.Context, appID, appSecret string) (*appModels.AppClient, error) {
	var client appModels.AppClient
	if err := p.db.WithContext(ctx).Where("app_id = ? AND enabled = ?", appID, true).First(&client).Error; err != nil {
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
