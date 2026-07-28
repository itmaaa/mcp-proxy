package config

import (
	"context"
	"fmt"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	appTypes "mcp-proxy/internal/types"
)

// Version information - set by GoReleaser during build
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// GetVersionInfo returns a formatted version string
func GetVersionInfo() string {
	return fmt.Sprintf("mcp-proxy version %s, commit %s, built at %s", version, commit, date)
}

// AuthType represents the type of authentication to use
type AuthType string

const (
	AuthTypeNone   AuthType = "none"
	AuthTypeBasic  AuthType = "basic"
	AuthTypeBearer AuthType = "bearer"
	AuthTypeAPIKey AuthType = "api_key"
)

// ServerMode represents the server operation mode
type ServerMode string

const (
	ServerModeSSE   ServerMode = "sse"
	ServerModeSTDIO ServerMode = "stdio"
	ServerModeHTTP  ServerMode = "http"
)

// ServerConfig holds server configuration
type ServerConfig struct {
	Port    int        `mapstructure:"port"`
	Host    string     `mapstructure:"host"`
	Timeout string     `mapstructure:"timeout"`
	Mode    ServerMode `mapstructure:"mode"`
	Name    string     `mapstructure:"name"`
	Version string     `mapstructure:"version"`
}

// LoggingConfig holds logging configuration
type LoggingConfig struct {
	Level             string `mapstructure:"level"`
	Format            string `mapstructure:"format"`
	Color             bool   `mapstructure:"color"`
	DisableStacktrace bool   `mapstructure:"disable_stacktrace"`
	OutputPath        string `mapstructure:"output_path"`
	AppendToFile      bool   `mapstructure:"append_to_file"`
	DisableConsole    bool   `mapstructure:"disable_console"`
}

// AppAuthConfig holds app authentication configuration
type AppAuthConfig struct {
	Enabled     bool   `mapstructure:"enabled"`
	JWTSecret   string `mapstructure:"jwt_secret"`
	TokenExpiry string `mapstructure:"token_expiry"` // e.g., "24h", "7d"
}

// EndpointConfig holds endpoint configuration for runtime use
type EndpointConfig struct {
	Name       string            `json:"name" mapstructure:"name"`
	Version    string            `json:"version" mapstructure:"version"`
	DocPath    string            `json:"doc_path" mapstructure:"doc_path"`
	BaseURL    string            `json:"base_url" mapstructure:"base_url"`
	GatewayURL string            `json:"gateway_url" mapstructure:"gateway_url"`
	AuthType   AuthType          `json:"auth_type" mapstructure:"auth_type"`
	AuthConfig map[string]string `json:"auth_config" mapstructure:"auth_config"`
	Headers    map[string]string `json:"headers" mapstructure:"headers"`
}

// InstanceConfig holds the complete configuration for a single MCP server instance
type InstanceConfig struct {
	Server         ServerConfig   `mapstructure:"server"`
	Logging        LoggingConfig  `mapstructure:"logging"`
	EndpointConfig EndpointConfig `mapstructure:"endpoint"`
	AppAuth        *AppAuthConfig `mapstructure:"app_auth"`
}

// DBConfig holds database connection settings for GORM MySQL
type DBConfig struct {
	Driver   string `mapstructure:"driver"` // mysql
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
	Database string `mapstructure:"database"`
	Params   string `mapstructure:"params"` // e.g. parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci
}

// Config holds configuration from config.yaml file
type Config struct {
	Server  ServerConfig   `mapstructure:"server"`
	Logging LoggingConfig  `mapstructure:"logging"`
	DB      DBConfig       `mapstructure:"db"`
	AppAuth *AppAuthConfig `mapstructure:"app_auth"`
}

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

// Load loads configuration from config.yaml
func Load() (*Config, error) {
	pflag.String("config", "config.yaml", "Config file path")
	pflag.Parse()

	viper.BindPFlags(pflag.CommandLine)

	configFile := viper.GetString("config")
	viper.SetConfigFile(configFile)
	err := viper.ReadInConfig()
	if err != nil {
		return nil, err
	}

	var cfg Config
	if err := viper.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	if mode := viper.GetString("mode"); mode != "" {
		switch ServerMode(mode) {
		case ServerModeSSE, ServerModeSTDIO, ServerModeHTTP:
			cfg.Server.Mode = ServerMode(mode)
		}
	}

	return &cfg, nil
}

// ToInstanceConfigs converts Config to []*InstanceConfig by loading endpoints from database
func (c *Config) ToInstanceConfigs() []*InstanceConfig {
	var configs []*InstanceConfig

	dbEndpoints, err := c.loadDBEndpoints("")
	if err != nil || len(dbEndpoints) == 0 {
		return configs
	}

	for _, ep := range dbEndpoints {
		if !ep.Enabled {
			continue
		}
		configs = append(configs, c.toInstanceConfig(ep))
	}
	return configs
}

// LoadInstanceConfigByName loads a single instance config by name from database
func (c *Config) LoadInstanceConfigByName(name string) (*InstanceConfig, bool, error) {
	rows, err := c.loadDBEndpoints(name)
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, gorm.ErrRecordNotFound
	}
	row := rows[0]
	return c.toInstanceConfig(row), row.Enabled, nil
}

// toInstanceConfig converts dbEndpoint to InstanceConfig
func (c *Config) toInstanceConfig(ep dbEndpoint) *InstanceConfig {
	return &InstanceConfig{
		Server: ServerConfig{
			Port:    ep.Port,
			Host:    ep.Host,
			Timeout: ep.Timeout,
			Mode:    ServerMode(ep.Mode),
			Name:    c.Server.Name,
			Version: c.Server.Version,
		},
		Logging: c.Logging,
		EndpointConfig: EndpointConfig{
			Name:       ep.Name,
			Version:    ep.Version,
			DocPath:    ep.DocPath,
			BaseURL:    ep.BaseURL,
			GatewayURL: ep.GatewayURL,
			AuthType:   AuthType(ep.AuthType),
			AuthConfig: map[string]string(ep.AuthConfig),
			Headers:    map[string]string(ep.Headers),
		},
		AppAuth: c.AppAuth,
	}
}

// loadDBEndpoints loads endpoints from database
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
