package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"
)

// JSONMap is a map[string]string that implements sql.Scanner and driver.Valuer
// so GORM can transparently read/write JSON columns backed by TEXT/VARCHAR.
type JSONMap map[string]string

// Scan implements the sql.Scanner interface.
func (m *JSONMap) Scan(src any) error {
	if src == nil {
		*m = nil
		return nil
	}
	var source []byte
	switch v := src.(type) {
	case []byte:
		source = v
	case string:
		source = []byte(v)
	default:
		return fmt.Errorf("unsupported Scan type for JSONMap: %T", src)
	}
	// Empty string / "null" → nil map
	if len(source) == 0 || string(source) == "null" {
		*m = nil
		return nil
	}
	*m = make(JSONMap)
	return json.Unmarshal(source, m)
}

// Value implements the driver.Valuer interface.
func (m JSONMap) Value() (driver.Value, error) {
	if m == nil {
		return nil, nil
	}
	return json.Marshal(m)
}

// Endpoint is the GORM model for endpoints table
type Endpoint struct {
	Name string `gorm:"primaryKey;size:128" json:"name"`
	// 注意：不要给 Enabled 加 `default:true` tag。GORM 在 Create / Updates 时
	// 会把带 default 的 bool 零值（false）当成"未设置"忽略掉，导致 enabled=false
	// 落库后被列默认值改回 true。默认值在 web/endpoints_validation.go 的
	// applyAndPersist 中显式处理。
	Enabled    bool      `gorm:"not null" json:"enabled"`
	Version    string    `gorm:"size:64;not null;default:''" json:"version"`
	Mode       string    `gorm:"size:16;not null;default:'http'" json:"mode"`
	Port       int       `gorm:"not null;default:0" json:"port"`
	Host       string    `gorm:"size:128;not null;default:''" json:"host"`
	Timeout    string    `gorm:"size:32;not null;default:''" json:"timeout"`
	BaseURL    string    `gorm:"size:512;not null;default:''" json:"base_url"`
	GatewayURL string    `gorm:"size:512;not null;default:''" json:"gateway_url"`
	DocPath    string    `gorm:"size:512;not null;default:''" json:"doc_path"`
	AuthType   string    `gorm:"size:32;not null;default:''" json:"auth_type"`
	AuthConfig JSONMap   `gorm:"type:json" json:"auth_config"`
	Headers    JSONMap   `gorm:"type:json" json:"headers"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}
