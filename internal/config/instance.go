package config

import "gorm.io/gorm"

// ToInstanceConfigs converts Config to []*InstanceConfig by loading endpoints
// from the database. Disabled rows are filtered out so that the caller only
// sees endpoints meant to actually run on startup.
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

// LoadInstanceConfigByName loads a single instance config by name from the
// database. The boolean return reports the row's Enabled flag separately, so
// the caller can decide whether to actually start it (e.g. the runtime
// controller skips disabled endpoints when reloading by name).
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

// toInstanceConfig fans out a dbEndpoint row into a fully-formed
// *InstanceConfig by combining the per-endpoint fields with the process-wide
// Server / Logging / AppAuth defaults from c.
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
