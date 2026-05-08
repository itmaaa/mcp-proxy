package models

import "time"

// AppClient represents an application client that can authenticate with the MCP server.
type AppClient struct {
	ID          uint   `gorm:"primaryKey;autoIncrement"`
	AppID       string `gorm:"size:64;uniqueIndex;not null"`
	AppSecret   string `gorm:"size:128;not null"`
	Name        string `gorm:"size:256;not null"`
	Description string `gorm:"size:512"`
	Enabled     bool   `gorm:"not null;default:true"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
