// Package parser implements OpenAPI specification parsing functionality
// for converting OpenAPI/Swagger definitions into MCP tools.
package parser

import (
	"fmt"
	"io"
	"reflect"
	"strings"

	cfg "mcp-proxy/config"
	"mcp-proxy/requester"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/fx"
)

// Module provides the parser dependencies
var Module = fx.Module("parser",
	fx.Provide(
		fx.Annotate(
			NewSwaggerParser,
			fx.As(new(Parser)),
		),
	),
)

// Parser handles parsing of Swagger/OpenAPI specifications
type Parser interface {
	Init(config *cfg.InstanceConfig) error
	GetRouteTools() []*RouteTool
}

// SwaggerParser parses Swagger specifications and generates route configurations
type SwaggerParser struct {
	doc        *openapi3.T
	routeTools []*RouteTool
}

// RouteTool combines a route configuration with its corresponding MCP tool
type RouteTool struct {
	RouteConfig *requester.RouteConfig
	Tool        mcp.Tool
}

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
	doc, err := parseOpenAPISpec(data)
	if err != nil {
		return err
	}
	p.doc = doc
	// 初次远程获取后，将所有 paths 记录到 swagger_paths（默认不启用，已存在则不覆盖）
	if remoteFetched {
		p.syncSwaggerPaths(conf.Endpoint.Name)
	}
	return p.processOperations(doc)
}

// ParseReader parses a Swagger/OpenAPI specification from raw bytes. Useful for
// tests and programmatic usage where the spec is already in memory.
func (p *SwaggerParser) ParseReader(reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return fmt.Errorf("failed to read swagger spec: %w", err)
	}
	doc, err := parseOpenAPISpec(data)
	if err != nil {
		return err
	}
	p.doc = doc
	return p.processOperations(doc)
}

// supportedHTTPMethods lists the verbs we expand for each PathItem, in the
// order they should be exposed as tools.
var supportedHTTPMethods = []struct {
	Method string
	Get    func(*openapi3.PathItem) *openapi3.Operation
}{
	{"GET", func(p *openapi3.PathItem) *openapi3.Operation { return p.Get }},
	{"POST", func(p *openapi3.PathItem) *openapi3.Operation { return p.Post }},
	{"PUT", func(p *openapi3.PathItem) *openapi3.Operation { return p.Put }},
	{"DELETE", func(p *openapi3.PathItem) *openapi3.Operation { return p.Delete }},
	{"PATCH", func(p *openapi3.PathItem) *openapi3.Operation { return p.Patch }},
}

// processOperations iterates through every (path, method) pair in the parsed
// spec, builds a RouteConfig + MCP tool for each one, and appends the result
// to p.routeTools. Paths matched by shouldSkipPath are excluded.
//
// 注意：每次进入前先清空 p.routeTools，避免 Server.Restart 时 Init 被反复
// 调用导致路由累积（曾出现 /mcp/servers 中工具列表翻倍的 bug）。
func (p *SwaggerParser) processOperations(doc *openapi3.T) error {
	p.routeTools = p.routeTools[:0]
	toolPathItems := pathsForToolGeneration(doc.Paths.Map())
	for path, pathItem := range toolPathItems {
		if shouldSkipPath(path) {
			continue
		}
		for _, m := range supportedHTTPMethods {
			op := m.Get(pathItem)
			if op == nil {
				continue
			}
			routeConfig := createRouteConfig(path, m.Method, op)
			tool := generateTool(routeConfig)
			// 回填 ToolName,这样 requester 的请求/响应日志能直接打出 tool name,
			// 跟 endpoint name 一起做"一行日志看清是哪个 endpoint 的哪个工具"。
			routeConfig.ToolName = tool.Name
			p.routeTools = append(p.routeTools, &RouteTool{
				RouteConfig: routeConfig,
				Tool:        tool,
			})
		}
	}

	return nil
}

func pathsForToolGeneration(paths map[string]*openapi3.PathItem) map[string]*openapi3.PathItem {
	out := make(map[string]*openapi3.PathItem, len(paths))
	for path, pathItem := range paths {
		out[path] = dedupePathItemByPost(pathItem)
	}
	return out
}

func dedupePathItemByPost(pathItem *openapi3.PathItem) *openapi3.PathItem {
	if pathItem == nil || pathItem.Post == nil {
		return pathItem
	}

	out := *pathItem
	if sameOperationMeaning(out.Get, out.Post) {
		out.Get = nil
	}
	if sameOperationMeaning(out.Put, out.Post) {
		out.Put = nil
	}
	if sameOperationMeaning(out.Delete, out.Post) {
		out.Delete = nil
	}
	if sameOperationMeaning(out.Patch, out.Post) {
		out.Patch = nil
	}
	return &out
}

func sameOperationMeaning(a, b *openapi3.Operation) bool {
	if a == nil || b == nil {
		return a == b
	}
	// Tags / Responses / Deprecated / Security / Servers are intentionally
	// ignored: they do not affect the tool input contract, and generators often
	// emit small method-specific differences there for the same @RequestMapping.
	return a.Summary == b.Summary &&
		a.Description == b.Description &&
		reflect.DeepEqual(a.Parameters, b.Parameters) &&
		reflect.DeepEqual(a.RequestBody, b.RequestBody)
}

// shouldSkipPath returns true for paths that the parser should ignore (e.g.
// Spring Actuator endpoints that exist on most upstream services but should
// never be exposed as MCP tools).
func shouldSkipPath(path string) bool {
	return strings.HasPrefix(path, "/actuator")
}
