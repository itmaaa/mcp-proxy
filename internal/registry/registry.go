package registry

import (
	"sync"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/server"
	"go.uber.org/fx"
)

type Entry struct {
	Server *server.Server
	Config *config.InstanceConfig
	App    *fx.App
}

type ServerRegistry struct {
	mu      sync.RWMutex
	entries []*Entry
}

func New() *ServerRegistry {
	return &ServerRegistry{}
}

func (r *ServerRegistry) AddOrReplace(srv *server.Server, cfg *config.InstanceConfig, app *fx.App) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.entries {
		if e != nil && e.Config != nil && cfg != nil && e.Config.EndpointConfig.Name == cfg.EndpointConfig.Name {
			r.entries[i] = &Entry{Server: srv, Config: cfg, App: app}
			return
		}
	}
	r.entries = append(r.entries, &Entry{Server: srv, Config: cfg, App: app})
}

func (r *ServerRegistry) List() []*Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	res := make([]*Entry, len(r.entries))
	copy(res, r.entries)
	return res
}

// FindByService returns the server entry by endpoint service name.
func (r *ServerRegistry) FindByService(name string) *Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		if e != nil && e.Config != nil && e.Config.EndpointConfig.Name == name {
			return e
		}
	}
	return nil
}

func (r *ServerRegistry) RemoveByService(name string) *Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.entries {
		if e != nil && e.Config != nil && e.Config.EndpointConfig.Name == name {
			removed := e
			r.entries = append(r.entries[:i], r.entries[i+1:]...)
			return removed
		}
	}
	return nil
}
