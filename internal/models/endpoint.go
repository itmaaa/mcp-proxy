package models

import (
	"time"

	appTypes "mcp-proxy/internal/types"
)

// Endpoint is the GORM model for endpoints table
type Endpoint struct {
	Name       string                 `gorm:"primaryKey;size:128" json:"name"`
	Enabled    bool                   `gorm:"not null;default:true" json:"enabled"`
	Version    string                 `gorm:"size:64;not null;default:''" json:"version"`
	Mode       string                 `gorm:"size:16;not null;default:'http'" json:"mode"`
	Port       int                    `gorm:"not null;default:0" json:"port"`
	Host       string                 `gorm:"size:128;not null;default:''" json:"host"`
	Timeout    string                 `gorm:"size:32;not null;default:''" json:"timeout"`
	BaseURL    string                 `gorm:"size:512;not null;default:''" json:"base_url"`
	GatewayURL string                 `gorm:"size:512;not null;default:''" json:"gateway_url"`
	DocPath    string                 `gorm:"size:512;not null;default:''" json:"doc_path"`
	AuthType   string                 `gorm:"size:32;not null;default:''" json:"auth_type"`
	AuthConfig appTypes.JSONStringMap `gorm:"type:json" json:"auth_config"`
	Headers    appTypes.JSONStringMap `gorm:"type:json" json:"headers"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
}
