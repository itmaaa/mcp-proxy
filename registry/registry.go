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

// ProbeStatus 描述上游可达性探测的最新结果。zero value 表示"尚未探测",
// 此时 dashboard 应展示成"等待首次探测"灰色而非误判为黄。
type ProbeStatus struct {
	OK       bool      // 最近一次探测是否成功
	At       time.Time // 探测完成时间(UTC),零值=未探测过
	Err      string    // OK=false 时的简短错误描述,展示给用户
	Duration time.Duration
}

type Entry struct {
	Server *server.Server
	Config *config.InstanceConfig
	App    *fx.App

	// probeMu 单独保护 probe,因为探测写发生在后台 goroutine,跟 entries
	// 切片的读写完全独立——共用 ServerRegistry.mu 会让 List() 在 probe
	// 高频写时被阻塞。
	probeMu sync.RWMutex
	probe   ProbeStatus
}

// SetProbe 由 health probe goroutine 在每次探测完成后调用,纯写入,不触发任何
// 副作用。
func (e *Entry) SetProbe(s ProbeStatus) {
	if e == nil {
		return
	}
	e.probeMu.Lock()
	e.probe = s
	e.probeMu.Unlock()
}

// Probe 返回最近一次探测结果的快照。dashboard / web API 用它读状态。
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
