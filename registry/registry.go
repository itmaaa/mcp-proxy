package registry

import (
	"sync"
	"time"

	"mcp-proxy/config"
	"mcp-proxy/server"

	"go.uber.org/fx"
)

// Global is the process-wide singleton registry for running MCP server instances.
var Global = New()

func New() *ServerRegistry {
	return &ServerRegistry{}
}

type ServerRegistry struct {
	mu      sync.RWMutex
	entries []*Entry
}

// ProbeStatus stores the latest upstream reachability probe result.
type ProbeStatus struct {
	OK       bool      // Whether the latest probe succeeded.
	At       time.Time // Probe completion time in UTC; zero means never probed.
	Err      string    // Short user-facing error when OK is false.
	Duration time.Duration
}

type Entry struct {
	Server *server.Server
	Config *config.InstanceConfig
	App    *fx.App

	// Keep probe writes independent from registry list operations.
	probeMu sync.RWMutex
	probe   ProbeStatus
}

// SetProbe stores a health probe snapshot.
func (e *Entry) SetProbe(s ProbeStatus) {
	if e == nil {
		return
	}
	e.probeMu.Lock()
	e.probe = s
	e.probeMu.Unlock()
}

// Probe returns the latest health probe snapshot.
func (e *Entry) Probe() ProbeStatus {
	if e == nil {
		return ProbeStatus{}
	}
	e.probeMu.RLock()
	defer e.probeMu.RUnlock()
	return e.probe
}

func (r *ServerRegistry) AddOrReplace(srv *server.Server, cfg *config.InstanceConfig, app *fx.App) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.entries {
		if e != nil && e.Config != nil && cfg != nil && e.Config.Endpoint.Name == cfg.Endpoint.Name {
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
		if e != nil && e.Config != nil && e.Config.Endpoint.Name == name {
			return e
		}
	}
	return nil
}

func (r *ServerRegistry) RemoveByService(name string) *Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, e := range r.entries {
		if e != nil && e.Config != nil && e.Config.Endpoint.Name == name {
			removed := e
			r.entries = append(r.entries[:i], r.entries[i+1:]...)
			return removed
		}
	}
	return nil
}
