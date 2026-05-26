// Package config holds the configuration types and the loading entry point
// shared across the binary.
//
// File layout:
//   - config.go   — version info, config type definitions, viper-based Load
//   - db.go       — global *gorm.DB lifecycle and the dbEndpoint storage shape
//   - instance.go — turning the static *Config plus DB rows into the
//     per-endpoint *InstanceConfig used by the runtime
package config

import (
	"fmt"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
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

// DashboardConfig holds dashboard-specific settings.
//
// AdminKey gates non-GET requests on /mcp/api/* — clients must send the
// matching value in the X-Admin-Key header. Empty string disables the
// guard entirely (everything stays writable, matches pre-guard behavior).
type DashboardConfig struct {
	AdminKey string `mapstructure:"admin_key"`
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
	Server   ServerConfig   `mapstructure:"server"`
	Logging  LoggingConfig  `mapstructure:"logging"`
	Endpoint EndpointConfig `mapstructure:"endpoint"`
	AppAuth  *AppAuthConfig `mapstructure:"app_auth"`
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
	Server    ServerConfig    `mapstructure:"server"`
	Logging   LoggingConfig   `mapstructure:"logging"`
	DB        DBConfig        `mapstructure:"db"`
	AppAuth   *AppAuthConfig  `mapstructure:"app_auth"`
	Dashboard DashboardConfig `mapstructure:"dashboard"`
}

// Cfg is the global configuration singleton, set by Load.
var Cfg *Config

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

	Cfg = &cfg
	return Cfg, nil
}
