package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestEndpointsRoutingPatterns documents and locks down the Go 1.22 ServeMux
// pattern selection for the endpoints API. The handlers are not invoked here
// (no DB is needed); we only assert that the right pattern wins for each URL.
func TestEndpointsRoutingPatterns(t *testing.T) {
	api := &EndpointsAPI{} // DB intentionally nil; we never enter the handlers.
	mux := http.NewServeMux()
	api.Register(mux)

	cases := []struct {
		method      string
		url         string
		wantPattern string
	}{
		{http.MethodGet, "/mcp/api/endpoints", "/mcp/api/endpoints"},
		{http.MethodPost, "/mcp/api/endpoints", "/mcp/api/endpoints"},
		{http.MethodGet, "/mcp/api/endpoints/foo", "/mcp/api/endpoints/{name}"},
		{http.MethodPut, "/mcp/api/endpoints/foo", "/mcp/api/endpoints/{name}"},
		{http.MethodDelete, "/mcp/api/endpoints/foo", "/mcp/api/endpoints/{name}"},
		{http.MethodPut, "/mcp/api/endpoints/foo/enabled", "/mcp/api/endpoints/{name}/enabled"},
		{http.MethodPost, "/mcp/api/endpoints/foo/reload", "/mcp/api/endpoints/{name}/reload"},
		// Names containing typical URL-safe punctuation should still resolve to {name}.
		{http.MethodGet, "/mcp/api/endpoints/my-svc.v2_test", "/mcp/api/endpoints/{name}"},
	}

	for _, tc := range cases {
		t.Run(tc.method+" "+tc.url, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.url, nil)
			_, gotPattern := mux.Handler(req)
			if gotPattern != tc.wantPattern {
				t.Fatalf("pattern mismatch for %s %s: got %q, want %q",
					tc.method, tc.url, gotPattern, tc.wantPattern)
			}
		})
	}
}

// TestEndpointsRoutingPathValue verifies the {name} segment is correctly
// extracted via r.PathValue when the framework dispatches to the handler.
func TestEndpointsRoutingPathValue(t *testing.T) {
	api := &EndpointsAPI{}
	mux := http.NewServeMux()
	api.Register(mux)

	cases := []struct {
		url      string
		wantName string
	}{
		{"/mcp/api/endpoints/foo", "foo"},
		{"/mcp/api/endpoints/foo/enabled", "foo"},
		{"/mcp/api/endpoints/foo/reload", "foo"},
		{"/mcp/api/endpoints/my-svc.v2_test", "my-svc.v2_test"},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		// We must let the mux populate PathValue on the request.
		_, pattern := mux.Handler(req)
		if pattern == "" {
			t.Fatalf("no route matched %s", tc.url)
		}
		// Re-route through ServeHTTP so PathValue is populated; capture via a
		// thin handler swap is cleaner than reaching into mux internals.
		got := ""
		probe := http.NewServeMux()
		probe.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			got = r.PathValue("name")
		})
		probe.ServeHTTP(httptest.NewRecorder(), req)
		if got != tc.wantName {
			t.Fatalf("PathValue(name) for %s: got %q, want %q", tc.url, got, tc.wantName)
		}
	}
}
