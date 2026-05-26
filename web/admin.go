package web

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"mcp-proxy/config"
	"mcp-proxy/utils"
)

const adminKeyHeader = "X-Admin-Key"

// RegisterAdminAPI exposes GET /mcp/api/admin/check, used by the SPA to
// figure out whether the dashboard guard is on and whether the caller's
// current X-Admin-Key (if any) is valid.
//
// The endpoint always returns 200 — splitting "is the guard configured?"
// from "is your key correct?" into two boolean fields lets the SPA call
// it without a header on first load (just to learn admin_required) and
// then call it again with the stored key to validate. Returning 403 for
// the no-header case would confuse the first call with the second.
func RegisterAdminAPI(mux *http.ServeMux) {
	mux.HandleFunc("/mcp/api/admin/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			utils.WriteMethodNotAllowed(w)
			return
		}
		configured := adminKey()
		if configured == "" {
			utils.WriteJSON(w, map[string]any{"admin_required": false, "ok": true})
			return
		}
		utils.WriteJSON(w, map[string]any{
			"admin_required": true,
			"ok":             checkAdminKey(r),
		})
	})
}

// AdminGuard wraps the dashboard mux. It enforces the admin key on
// non-GET /mcp/api/* requests when one is configured. GETs and routes
// outside /mcp/api/* pass through unchanged.
func AdminGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !needsAdmin(r) {
			next.ServeHTTP(w, r)
			return
		}
		if !checkAdminKey(r) {
			utils.WriteError(w, "forbidden", "admin key required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func needsAdmin(r *http.Request) bool {
	if adminKey() == "" {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	return strings.HasPrefix(r.URL.Path, "/mcp/api/")
}

func checkAdminKey(r *http.Request) bool {
	got := r.Header.Get(adminKeyHeader)
	want := adminKey()
	if got == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func adminKey() string {
	if config.Cfg == nil {
		return ""
	}
	return config.Cfg.Dashboard.AdminKey
}
