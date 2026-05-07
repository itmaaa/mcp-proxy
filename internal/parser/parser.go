// Package parser implements OpenAPI specification parsing functionality
// for converting OpenAPI/Swagger definitions into MCP tools.
//
// File layout:
//   - parser.go              — public API (Parser interface lives in
//     types.go), Init / ParseReader / GetRouteTools and the top-level
//     processOperations driver
//   - swagger_loader.go      — DB-cached fetch+persist of the raw spec bytes
//   - swagger_paths_sync.go  — reconciliation of the swagger_paths admin
//     table with the routes currently parsed in p.doc
//   - openapi_decoder.go     — OpenAPI 2.0/3.0 detection and 2→3 conversion
//   - route_config.go        — per-operation RouteConfig construction
//   - tool_generator.go      — turning a RouteConfig into an mcp.Tool
//   - schema.go / schema_options.go / body_fields.go — schema → MCP option
//     translation (separate concern, not part of this file split)
package parser

import (
	"fmt"
	"io"
	"strings"

	cfg "mcp-proxy/internal/config"
	"github.com/getkin/kin-openapi/openapi3"
)

// NewSwaggerParser creates a new SwaggerParser instance
func NewSwaggerParser() *SwaggerParser {
	return &SwaggerParser{
		routeTools: make([]*RouteTool, 0),
	}
}

// GetRouteTools returns the parsed route tools
func (p *SwaggerParser) GetRouteTools() []*RouteTool {
	return p.routeTools
}

// Init parses a Swagger/OpenAPI specification from a file
//
// Init parses a Swagger/OpenAPI specification, preferring a cached version in
// the DB and falling back to a remote fetch (which is also persisted). After
// parsing, on a fresh remote fetch we reconcile the swagger_paths table so the
// UI sees newly-added/removed routes.
func (p *SwaggerParser) Init(conf *cfg.InstanceConfig) error {
	data, remoteFetched, err := p.loadSwaggerData(conf)
	if err != nil {
		return err
	}
	if err := p.detectAndParseOpenAPI(data); err != nil {
		return err
	}
	// 初次远程获取后，将所有 paths 记录到 swagger_paths（默认不启用，已存在则不覆盖）
	if remoteFetched {
		p.syncSwaggerPaths(conf.EndpointConfig.Name)
	}
	return p.processOperations()
}

// ParseReader parses a Swagger/OpenAPI specification from a reader
func (p *SwaggerParser) ParseReader(reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return fmt.Errorf("failed to read swagger spec: %w", err)
	}

	if err := p.detectAndParseOpenAPI(data); err != nil {
		return err
	}

	return p.processOperations()
}

// processOperations iterates through every (path, method) pair in the parsed
// spec, builds a RouteConfig + MCP tool for each one, and appends the result
// to p.routeTools. Paths matched by shouldSkipPath are excluded.
func (p *SwaggerParser) processOperations() error {
	for path, pathItem := range p.doc.Paths.Map() {
		if shouldSkipPath(path) {
			continue
		}
		httpMethods := []struct {
			Method    string
			Operation *openapi3.Operation
		}{
			{"GET", pathItem.Get},
			{"POST", pathItem.Post},
			{"PUT", pathItem.Put},
			{"DELETE", pathItem.Delete},
			{"PATCH", pathItem.Patch},
		}

		for _, httpMethod := range httpMethods {
			if httpMethod.Operation != nil {
				routeConfig := p.createRouteConfig(path, httpMethod.Method, httpMethod.Operation)
				tool := p.generateTool(routeConfig)
				p.routeTools = append(p.routeTools, &RouteTool{
					RouteConfig: routeConfig,
					Tool:        tool,
				})
			}
		}
	}

	return nil
}

// shouldSkipPath returns true for paths that the parser should ignore (e.g.
// Spring Actuator endpoints that exist on most upstream services but should
// never be exposed as MCP tools).
func shouldSkipPath(path string) bool {
	return strings.HasPrefix(path, "/actuator")
}
