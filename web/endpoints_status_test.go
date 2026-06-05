package web

import (
	"testing"
	"time"

	"mcp-proxy/config"
	appModels "mcp-proxy/models"
	"mcp-proxy/registry"
)

// computeEndpointStatus is the dashboard status source; these tests cover each
// branch of the status enum.

func TestComputeEndpointStatus_Disabled(t *testing.T) {
	ep := &appModels.Endpoint{Name: "x", Enabled: false}
	got := computeEndpointStatus(ep)
	if got.Status != "gray" {
		t.Errorf("disabled endpoint should be gray, got %q", got.Status)
	}
	if got.ProbeAt != nil {
		t.Errorf("disabled endpoint should not carry probe_at, got %v", got.ProbeAt)
	}
}

func TestComputeEndpointStatus_EnabledButNotInRegistry_IsRed(t *testing.T) {
	// No registry entry simulates an enabled endpoint that failed to start.
	registry.Global.RemoveByService("ghost") // Defensive cleanup.
	ep := &appModels.Endpoint{Name: "ghost", Enabled: true}
	got := computeEndpointStatus(ep)
	if got.Status != "red" {
		t.Errorf("enabled endpoint missing from registry should be red, got %q", got.Status)
	}
}

func TestComputeEndpointStatus_RegisteredButNoProbeYet_IsGray(t *testing.T) {
	cfg := &config.InstanceConfig{}
	cfg.Endpoint.Name = "warming-up"
	registry.Global.AddOrReplace(nil, cfg, nil)
	t.Cleanup(func() { registry.Global.RemoveByService("warming-up") })

	ep := &appModels.Endpoint{Name: "warming-up", Enabled: true}
	got := computeEndpointStatus(ep)
	if got.Status != "gray" {
		t.Errorf("registered but not yet probed should be gray, got %q", got.Status)
	}
	if got.ProbeAt != nil {
		t.Errorf("ProbeAt should be nil before first probe, got %v", got.ProbeAt)
	}
}

func TestComputeEndpointStatus_ProbeOK_IsGreen(t *testing.T) {
	cfg := &config.InstanceConfig{}
	cfg.Endpoint.Name = "healthy"
	registry.Global.AddOrReplace(nil, cfg, nil)
	t.Cleanup(func() { registry.Global.RemoveByService("healthy") })

	entry := registry.Global.FindByService("healthy")
	now := time.Now().UTC()
	entry.SetProbe(registry.ProbeStatus{OK: true, At: now, Duration: 12 * time.Millisecond})

	ep := &appModels.Endpoint{Name: "healthy", Enabled: true}
	got := computeEndpointStatus(ep)

	if got.Status != "green" {
		t.Errorf("OK probe should be green, got %q", got.Status)
	}
	if got.ProbeAt == nil || !got.ProbeAt.Equal(now) {
		t.Errorf("ProbeAt should match SetProbe time, got %v", got.ProbeAt)
	}
	if got.ProbeMillis != 12 {
		t.Errorf("ProbeMillis should be 12, got %d", got.ProbeMillis)
	}
	if got.ProbeError != "" {
		t.Errorf("green should not carry probe_error, got %q", got.ProbeError)
	}
}

func TestComputeEndpointStatus_ProbeFailed_IsYellow(t *testing.T) {
	cfg := &config.InstanceConfig{}
	cfg.Endpoint.Name = "unreachable"
	registry.Global.AddOrReplace(nil, cfg, nil)
	t.Cleanup(func() { registry.Global.RemoveByService("unreachable") })

	entry := registry.Global.FindByService("unreachable")
	entry.SetProbe(registry.ProbeStatus{
		OK:       false,
		At:       time.Now().UTC(),
		Err:      "connection refused",
		Duration: 5 * time.Millisecond,
	})

	ep := &appModels.Endpoint{Name: "unreachable", Enabled: true}
	got := computeEndpointStatus(ep)

	if got.Status != "yellow" {
		t.Errorf("failed probe should be yellow, got %q", got.Status)
	}
	if got.ProbeError != "connection refused" {
		t.Errorf("ProbeError should propagate, got %q", got.ProbeError)
	}
}
