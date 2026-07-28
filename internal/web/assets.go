package web

import "embed"

//go:embed mcp/*
var EmbeddedWeb embed.FS
