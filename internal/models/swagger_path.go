package models

import "time"

// SwaggerPath stores per-endpoint path enable status.
type SwaggerPath struct {
	ID          uint   `gorm:"primaryKey;autoIncrement"`
	ServiceName string `gorm:"size:128;index:idx_service_path,unique"`
	Path        string `gorm:"size:512;index:idx_service_path,unique"`
	Enabled     bool   `gorm:"not null;default:false"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
