package web

import (
	"strings"
	"testing"
)

func TestDecodeAppClientWithEnabledCheck(t *testing.T) {
	t.Run("enabled omitted", func(t *testing.T) {
		req, enabledSet, err := decodeAppClientWithEnabledCheck(strings.NewReader(`{"name":"client"}`))
		if err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if enabledSet {
			t.Fatal("enabledSet should be false when enabled is omitted")
		}
		if req.Name != "client" {
			t.Fatalf("name = %q, want client", req.Name)
		}
	})

	t.Run("enabled false present", func(t *testing.T) {
		req, enabledSet, err := decodeAppClientWithEnabledCheck(strings.NewReader(`{"name":"client","enabled":false}`))
		if err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if !enabledSet {
			t.Fatal("enabledSet should be true when enabled is present")
		}
		if req.Enabled {
			t.Fatal("enabled should decode to false")
		}
	})
}
