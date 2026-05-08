package config

import (
	"fmt"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// globalDB provides global reusable *gorm.DB
var globalDB *gorm.DB

// MustDB returns the global DB, lazily initializing it from Cfg if needed.
// It panics if Cfg is nil or the connection fails — DB is a hard dependency.
func MustDB() *gorm.DB {
	if globalDB != nil {
		return globalDB
	}
	if Cfg == nil {
		panic("config is nil, cannot initialize database")
	}
	db, err := gorm.Open(mysql.Open(Cfg.ConnectInfo()), &gorm.Config{})
	if err != nil {
		panic(fmt.Sprintf("failed to connect to database: %v", err))
	}
	globalDB = db
	return globalDB
}

// ConnectInfo constructs MySQL connection string based on config
func (c *Config) ConnectInfo() string {
	host := c.DB.Host
	port := c.DB.Port
	user := c.DB.User
	password := c.DB.Password
	database := c.DB.Database
	if database == "" {
		database = "mcp_proxy"
	}
	params := c.DB.Params
	if params == "" {
		params = "parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci"
	}
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?%s", user, password, host, port, database, params)
}
