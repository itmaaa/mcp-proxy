package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"mcp-proxy/logger"
	"mcp-proxy/registry"

	"go.uber.org/zap"
)

// HealthProbe checks registered endpoint upstream reachability and stores the
// latest result in the registry for dashboard reads.
type HealthProbe struct {
	interval time.Duration
	timeout  time.Duration
	client   *http.Client

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewHealthProbe creates a probe runner. Zero values use the defaults.
func NewHealthProbe(interval, timeout time.Duration) *HealthProbe {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HealthProbe{
		interval: interval,
		timeout:  timeout,
		client: &http.Client{
			Timeout: timeout,
		},
	}
}

// Start runs the probe loop in the background and performs one immediate pass.
func (h *HealthProbe) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	h.cancel = cancel

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		// Populate dashboard status immediately instead of waiting for the first tick.
		h.probeAll(ctx)
		ticker := time.NewTicker(h.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.probeAll(ctx)
			}
		}
	}()
}

// Stop terminates the loop and waits for any in-flight pass to finish.
func (h *HealthProbe) Stop() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.wg.Wait()
}

// probeAll probes all current registry entries concurrently.
func (h *HealthProbe) probeAll(ctx context.Context) {
	entries := registry.Global.List()
	if len(entries) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, e := range entries {
		if e == nil || e.Config == nil {
			continue
		}
		wg.Add(1)
		go func(entry *registry.Entry) {
			defer wg.Done()
			h.probeOne(ctx, entry)
		}(e)
	}
	wg.Wait()
}

// probeOne writes a status snapshot for one endpoint.
func (h *HealthProbe) probeOne(ctx context.Context, e *registry.Entry) {
	cfg := e.Config
	url, ok := buildProbeURL(cfg.Endpoint.BaseURL, cfg.Endpoint.DocPath)
	if !ok {
		e.SetProbe(registry.ProbeStatus{
			OK:  false,
			At:  time.Now().UTC(),
			Err: "missing base_url or doc_path",
		})
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      err.Error(),
			Duration: time.Since(start),
		})
		return
	}
	req.Header.Set("Accept", "application/json")

	resp, err := h.client.Do(req)
	dur := time.Since(start)
	if err != nil {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      summarizeProbeErr(err),
			Duration: dur,
		})
		logger.Debug("health probe failed",
			zap.String("name", cfg.Endpoint.Name),
			zap.String("url", url),
			zap.Duration("duration", dur),
			zap.Error(err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e.SetProbe(registry.ProbeStatus{
			OK:       false,
			At:       time.Now().UTC(),
			Err:      fmt.Sprintf("HTTP %d", resp.StatusCode),
			Duration: dur,
		})
		return
	}

	e.SetProbe(registry.ProbeStatus{
		OK:       true,
		At:       time.Now().UTC(),
		Duration: dur,
	})
}

// buildProbeURL joins base_url and doc_path; either missing value disables probing.
func buildProbeURL(baseURL, docPath string) (string, bool) {
	b := strings.TrimSpace(baseURL)
	p := strings.TrimSpace(docPath)
	if b == "" || p == "" {
		return "", false
	}
	return strings.TrimRight(b, "/") + "/" + strings.TrimLeft(p, "/"), true
}

// summarizeProbeErr converts noisy transport errors into short dashboard text.
func summarizeProbeErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	// Cover common Linux and Windows connection-refused messages.
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "actively refused"),
		strings.Contains(msg, "WSAECONNREFUSED"):
		return "connection refused"
	case strings.Contains(msg, "no such host"):
		return "dns lookup failed"
	case strings.Contains(msg, "i/o timeout"):
		return "timeout"
	}
	return msg
}
