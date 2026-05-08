package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed mcp/*
var EmbeddedWeb embed.FS

// RegisterWebAssets registers the embedded frontend static file routes.
func RegisterWebAssets(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/mcp/", http.StatusMovedPermanently)
	})
	if sub, err := fs.Sub(EmbeddedWeb, "mcp"); err == nil {
		mux.Handle("/mcp/", http.StripPrefix("/mcp/", http.FileServer(http.FS(sub))))
	}
}
