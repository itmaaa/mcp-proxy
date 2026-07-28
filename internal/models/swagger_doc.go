package models

import "time"

// SwaggerDoc stores fetched swagger json text for a given endpoint name.
type SwaggerDoc struct {
	ID        uint   `gorm:"primaryKey;autoIncrement"`
	Name      string `gorm:"size:128;uniqueIndex"`
	Content   string `gorm:"type:longtext"`
	CreatedAt time.Time
	UpdatedAt time.Time
}
