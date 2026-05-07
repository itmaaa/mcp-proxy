package config

import (
	"context"
	"fmt"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	appTypes "mcp-proxy/internal/types"
)

// dbEndpoint represents endpoint data from database
type dbEndpoint struct {
	Name       string
	Enabled    bool
	Version    string
	Mode       string
	Port       int
	Host       string
	Timeout    string
	BaseURL    string
	GatewayURL string
	DocPath    string
	AuthType   string
	AuthConfig appTypes.JSONStringMap `gorm:"type:json"`
	Headers    appTypes.JSONStringMap `gorm:"type:json"`
}

// globalDB provides global reusable *gorm.DB
var globalDB *gorm.DB

// DB returns the global *gorm.DB, may be nil (not initialized yet)
func DB() *gorm.DB {
	return globalDB
}

// InitGlobalDBFromConfig initializes global DB using config (if already exists, returns directly)
func InitGlobalDBFromConfig(cfg *Config) (*gorm.DB, error) {
	if globalDB != nil {
		return globalDB, nil
	}
	db, err := gorm.Open(mysql.Open(cfg.ConnectInfo()), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	globalDB = db
	return globalDB, nil
}

// loadDBEndpoints loads endpoints from database. Pass an empty `name` to load
// every row, or a specific name to load just that one.
func (c *Config) loadDBEndpoints(name string) ([]dbEndpoint, error) {
	ctx := context.Background()
	db := DB()
	if db == nil {
		if _, err := InitGlobalDBFromConfig(c); err != nil {
			return nil, err
		}
		db = DB()
	}
	if db == nil {
		return nil, fmt.Errorf("db not initialized")
	}

	var dbEndpoints []dbEndpoint
	q := db.WithContext(ctx).Table("endpoints")
	if name != "" {
		q = q.Where("name = ?", name)
	}
	if err := q.Find(&dbEndpoints).Error; err != nil {
		return nil, err
	}
	return dbEndpoints, nil
}

// ConnectInfo constructs MySQL connection string based on config
func (c *Config) ConnectInfo() string {
	host := c.DB.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.DB.Port
	if port == 0 {
		port = 3306
	}
	user := c.DB.User
	if user == "" {
		user = "root"
	}
	password := c.DB.Password
	database := c.DB.Database
	if database == "" {
		database = "auto_mcp"
	}
	params := c.DB.Params
	if params == "" {
		params = "parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci"
	}
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?%s", user, password, host, port, database, params)
}
