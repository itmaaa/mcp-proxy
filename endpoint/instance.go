package endpoint

import (
	"context"

	"gorm.io/gorm"
	"mcp-proxy/config"
	"mcp-proxy/models"
)

// loadDBEndpoints loads endpoints from database. Pass an empty `name` to load
// every row, or a specific name to load just that one.
func loadDBEndpoints(name string) ([]models.Endpoint, error) {
	db := config.MustDB()
	var endpoints []models.Endpoint
	q := db.WithContext(context.Background()).Table("endpoints")
	if name != "" {
		q = q.Where("name = ?", name)
	}
	if err := q.Find(&endpoints).Error; err != nil {
		return nil, err
	}
	return endpoints, nil
}

// ToInstanceConfigs converts Config to []*InstanceConfig by loading endpoints
// from the database. Disabled rows are filtered out so that the caller only
// sees endpoints meant to actually run on startup.
func ToInstanceConfigs() []*config.InstanceConfig {
	var configs []*config.InstanceConfig

	endpoints, err := loadDBEndpoints("")
	if err != nil || len(endpoints) == 0 {
		return configs
	}

	for _, ep := range endpoints {
		if !ep.Enabled {
			continue
		}
		configs = append(configs, toInstanceConfig(ep))
	}
	return configs
}

// LoadInstanceConfigByName loads a single instance config by name from the
// database. The boolean return reports the row's Enabled flag separately, so
// the caller can decide whether to actually start it (e.g. the runtime
// controller skips disabled endpoints when reloading by name).
func LoadInstanceConfigByName(name string) (*config.InstanceConfig, bool, error) {
	rows, err := loadDBEndpoints(name)
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, gorm.ErrRecordNotFound
	}
	row := rows[0]
	return toInstanceConfig(row), row.Enabled, nil
}

// toInstanceConfig fans out a models.Endpoint row into a fully-formed
// *InstanceConfig by combining the per-endpoint fields with the process-wide
// Server / Logging / AppAuth defaults from config.Cfg.
func toInstanceConfig(ep models.Endpoint) *config.InstanceConfig {
	cfg := config.Cfg
	return &config.InstanceConfig{
		Server: config.ServerConfig{
			Port:    ep.Port,
			Host:    ep.Host,
			Timeout: ep.Timeout,
			Mode:    config.ServerMode(ep.Mode),
			Name:    cfg.Server.Name,
			Version: cfg.Server.Version,
		},
		Logging: cfg.Logging,
		Endpoint: config.EndpointConfig{
			Name:       ep.Name,
			Version:    ep.Version,
			DocPath:    ep.DocPath,
			BaseURL:    ep.BaseURL,
			GatewayURL: ep.GatewayURL,
			AuthType:   config.AuthType(ep.AuthType),
			AuthConfig: map[string]string(ep.AuthConfig),
			Headers:    map[string]string(ep.Headers),
		},
		AppAuth: cfg.AppAuth,
	}
}
