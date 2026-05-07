package parser

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	cfg "mcp-proxy/internal/config"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/swagger"

	"mcp-proxy/internal/logger"
	"mcp-proxy/internal/requester"
	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Package parser implements OpenAPI specification parsing functionality
// for converting OpenAPI/Swagger definitions into MCP tools.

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

// generateTool creates an MCP tool from a route configuration
func (p *SwaggerParser) generateTool(route *requester.RouteConfig) mcp.Tool {
	// Create a tool name from the path and method
	path := strings.TrimPrefix(route.Path, "/") // Remove leading slash
	path = strings.ReplaceAll(path, "/", "_")
	path = strings.ReplaceAll(path, "{", "")
	path = strings.ReplaceAll(path, "}", "")
	toolName := strings.ToLower(fmt.Sprintf("%s_%s", route.Method, path))

	// Create tool options
	opts := []mcp.ToolOption{
		mcp.WithDescription(fmt.Sprintf("%s %s \n %s", route.Method, route.Path, route.Description)),
	}

	// Add path parameters
	pathParams := extractPathParams(route.Path)
	for _, param := range pathParams {
		opts = append(opts, mcp.WithString(param,
			mcp.Required(),
			mcp.Description(fmt.Sprintf("Path parameter: %s", param)),
		))
	}

	// Add query parameters
	if route.MethodConfig.QueryParams != nil {
		for _, param := range route.MethodConfig.QueryParams {
			desc := fmt.Sprintf("Query parameter: %s", param.Name)
			if strings.TrimSpace(param.Description) != "" {
				desc = param.Description
			}
			opts = append(opts, mcp.WithString(param.Name,
				mcp.Description(desc),
			))
		}
	}

	// Add form fields
	if route.MethodConfig.FormFields != nil {
		for _, field := range route.MethodConfig.FormFields {
			opts = append(opts, mcp.WithString(field,
				mcp.Description(fmt.Sprintf("Form field: %s", field)),
			))
		}
	}

	// Add file upload configuration
	if route.MethodConfig.FileUpload != nil {
		opts = append(opts, mcp.WithString("file",
			mcp.Required(),
			mcp.Description("File to upload"),
		))
	}

	// Add body parameter if it's a POST/PUT/PATCH request
	if methodHasBody(route.Method) {
		p.addBodyParameter(route, &opts)
	}

	// Create and return the tool
	return mcp.NewTool(toolName, opts...)
}

// addBodyParameter adds body parameters to the tool options
func (p *SwaggerParser) addBodyParameter(route *requester.RouteConfig, opts *[]mcp.ToolOption) {
	// Find the operation for this route
	pathItem := p.doc.Paths.Find(route.Path)
	if pathItem == nil {
		logger.Debug("No path item found", zap.String("path", route.Path))
		return
	}

	var operation *openapi3.Operation
	switch route.Method {
	case "POST":
		operation = pathItem.Post
	case "PUT":
		operation = pathItem.Put
	case "PATCH":
		operation = pathItem.Patch
	}
	if operation == nil {
		logger.Debug("No operation found",
			zap.String("path", route.Path),
			zap.String("method", route.Method))
		return
	}

	// Find the request body
	schema, required := getFirstBodySchema(operation)
	if schema != nil {
		bodyOpt := schemaToMCPOptions(schema, "body", required, p.doc)
		*opts = append(*opts, bodyOpt)
	}
}

func getFirstBodySchema(operation *openapi3.Operation) (*openapi3.SchemaRef, bool) {
	if operation.RequestBody != nil && operation.RequestBody.Value != nil {
		content := operation.RequestBody.Value.Content

		// If there's no content, return nil
		if len(content) == 0 {
			return nil, false
		}

		// If there's only one content type, return its schema
		if len(content) == 1 {
			for _, mediaType := range content {
				return mediaType.Schema, operation.RequestBody.Value.Required
			}
		}

		// If there are multiple content types, merge their schemas
		mergedSchema := &openapi3.SchemaRef{
			Value: &openapi3.Schema{
				Type:       &openapi3.Types{"object"},
				Properties: make(openapi3.Schemas),
			},
		}

		// Merge all schemas
		for _, mediaType := range content {
			if mediaType.Schema != nil && mediaType.Schema.Value != nil {
				for propName, propSchema := range mediaType.Schema.Value.Properties {
					mergedSchema.Value.Properties[propName] = propSchema
				}
			}
		}

		return mergedSchema, operation.RequestBody.Value.Required
	}
	return nil, false
}

// extractPathParams extracts path parameters from a URL path
func extractPathParams(path string) []string {
	var params []string
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			param := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
			params = append(params, param)
		}
	}
	return params
}

// detectAndParseOpenAPI attempts to parse data as either OpenAPI 2.0 or 3.0
func (p *SwaggerParser) detectAndParseOpenAPI(data []byte) error {
	// First try to unmarshal as a generic JSON to catch invalid JSON early
	var jsonObj map[string]interface{}
	if err := json.Unmarshal(data, &jsonObj); err != nil {
		return fmt.Errorf("invalid JSON in OpenAPI spec: %w", err)
	}

	// Check for version fields
	swaggerVersion, hasSwagger := jsonObj["swagger"]
	openapiVersion, hasOpenAPI := jsonObj["openapi"]

	if !hasSwagger && !hasOpenAPI {
		return fmt.Errorf("document is missing 'swagger' or 'openapi' version field")
	}

	// Try to unmarshal as OpenAPI 2.0
	if hasSwagger {
		convertedDoc, err := p.convertOpenAPI2to3(data, swaggerVersion)
		if err != nil {
			return err
		}
		p.doc = convertedDoc
		return nil
	}

	// Try to parse as OpenAPI 3.0
	if hasOpenAPI {
		if ver, ok := openapiVersion.(string); !ok || !strings.HasPrefix(ver, "3.") {
			return fmt.Errorf("unsupported OpenAPI version: %v", openapiVersion)
		}
	}

	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromData(data)
	if err != nil {
		logger.Error("Failed to parse OpenAPI 3.0 spec", zap.Error(err))
		return fmt.Errorf("failed to parse OpenAPI spec: %w", err)
	}

	if doc == nil {
		return fmt.Errorf("failed to parse OpenAPI spec: document is empty")
	}

	logger.Info("Successfully parsed OpenAPI 3.0 spec")
	p.doc = doc
	return nil
}

// convertOpenAPI2to3 converts an OpenAPI 2.0 specification to OpenAPI 3.0
func (p *SwaggerParser) convertOpenAPI2to3(data []byte, swaggerVersion interface{}) (*openapi3.T, error) {
	var swagger2Doc openapi2.T
	if err := json.Unmarshal(data, &swagger2Doc); err != nil {
		logger.Info("Failed to Detected OpenAPI 2.0 spec, converting to OpenAPI 3.0")
		return nil, fmt.Errorf("failed to parse OpenAPI 2.0 spec: %w", err)
	}

	if swagger2Doc.Swagger != "2.0" {
		return nil, fmt.Errorf("unsupported Swagger version: %s", swaggerVersion)
	}

	//logger.Info("Detected OpenAPI 2.0 spec, converting to OpenAPI 3.0")
	convertedDoc, err := openapi2conv.ToV3(&swagger2Doc)
	if err != nil {
		logger.Error("Failed to convert OpenAPI 2.0 to 3.0", zap.Error(err))
		return nil, fmt.Errorf("failed to convert OpenAPI 2.0 to 3.0: %w", err)
	}

	//logger.Info("Successfully converted OpenAPI 2.0 to 3.0")
	return convertedDoc, nil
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

// loadSwaggerData returns the swagger document bytes plus a flag telling the
// caller whether the bytes were just fetched from the remote (true) or served
// from the DB cache (false).
func (p *SwaggerParser) loadSwaggerData(conf *cfg.InstanceConfig) ([]byte, bool, error) {
	// 1) 优先从数据库读取
	if data := loadSwaggerFromDB(conf.EndpointConfig.Name); len(data) > 0 {
		return data, false, nil
	}
	// 2) 数据库没有则远程拉取并入库
	data, err := fetchAndPersistSwagger(conf)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// loadSwaggerFromDB returns the cached swagger document for `name`, or nil
// when the DB is unavailable or the row is missing/empty.
func loadSwaggerFromDB(name string) []byte {
	db := cfg.DB()
	if db == nil {
		return nil
	}
	var doc appModels.SwaggerDoc
	if err := db.First(&doc, "name = ?", name).Error; err != nil || doc.Content == "" {
		return nil
	}
	logger.Info("Load swagger from DB success", zap.String("name", name))
	return []byte(doc.Content)
}

// fetchAndPersistSwagger pulls the spec from the configured remote endpoint
// and best-effort upserts it into the cache table.
func fetchAndPersistSwagger(conf *cfg.InstanceConfig) ([]byte, error) {
	data, err := swagger.FetchSwaggerBytes(&conf.EndpointConfig)
	if err != nil {
		logger.Error("Load swagger failed (db/remote)", zap.Error(err))
		return nil, err
	}
	persistSwaggerToDB(conf.EndpointConfig.Name, data)
	return data, nil
}

// persistSwaggerToDB upserts a swagger document into the cache table. DB
// failures are logged-and-ignored — the caller already has the data in memory.
func persistSwaggerToDB(name string, data []byte) {
	db := cfg.DB()
	if db == nil {
		return
	}
	// 确保表存在
	_ = db.AutoMigrate(&appModels.SwaggerDoc{}, &appModels.SwaggerPath{})
	doc := appModels.SwaggerDoc{Name: name, Content: string(data)}
	// 基于 name 唯一索引进行 upsert
	_ = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"content", "updated_at"}),
	}).Create(&doc).Error
}

// syncSwaggerPaths reconciles the swagger_paths table for `service` with the
// paths currently parsed in p.doc: rows for new paths are inserted (disabled
// by default), rows whose paths no longer appear remotely are deleted.
func (p *SwaggerParser) syncSwaggerPaths(service string) {
	db := cfg.DB()
	if db == nil || p.doc == nil || p.doc.Paths == nil {
		return
	}
	_ = db.AutoMigrate(&appModels.SwaggerPath{})

	// 1) 远程路径集合
	remoteSet := collectRemotePaths(p.doc)
	// 2) 当前数据库记录
	existing := loadExistingPaths(db, service)

	// 3) 计算新增与删除
	addEntries, addPaths := diffNewPaths(service, remoteSet, existing)
	delPaths := diffDeletedPaths(remoteSet, existing)

	// 4) 执行新增
	if len(addEntries) > 0 {
		_ = db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "service_name"}, {Name: "path"}},
			DoNothing: true,
		}).Create(&addEntries).Error
	}
	// 5) 执行删除
	if len(delPaths) > 0 {
		_ = db.Where("service_name = ? AND path IN ?", service, delPaths).
			Delete(&appModels.SwaggerPath{}).Error
	}

	// 6) 日志变动详情
	logger.Info("Synced swagger paths with remote",
		zap.String("service", service),
		zap.Int("added_count", len(addPaths)),
		zap.Int("deleted_count", len(delPaths)),
		zap.Strings("added_paths", addPaths),
		zap.Strings("deleted_paths", delPaths),
	)
}

// collectRemotePaths returns the set of remote paths after filtering ones that
// should be skipped (e.g. /actuator).
func collectRemotePaths(doc *openapi3.T) map[string]struct{} {
	out := make(map[string]struct{}, len(doc.Paths.Map()))
	for path := range doc.Paths.Map() {
		if shouldSkipPath(path) {
			continue
		}
		out[path] = struct{}{}
	}
	return out
}

// loadExistingPaths returns the set of swagger_paths rows currently stored
// for `service`, keyed by path. The boolean value is the row's Enabled flag.
func loadExistingPaths(db *gorm.DB, service string) map[string]bool {
	var rows []appModels.SwaggerPath
	_ = db.Where("service_name = ?", service).Find(&rows).Error
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.Path] = r.Enabled
	}
	return out
}

// diffNewPaths computes which remote paths are missing from the DB. Returns
// the new SwaggerPath rows to insert and the corresponding path strings (for
// logging).
func diffNewPaths(service string, remote map[string]struct{}, existing map[string]bool) ([]appModels.SwaggerPath, []string) {
	entries := make([]appModels.SwaggerPath, 0)
	paths := make([]string, 0)
	for path := range remote {
		if _, ok := existing[path]; ok {
			continue
		}
		entries = append(entries, appModels.SwaggerPath{
			ServiceName: service,
			Path:        path,
			Enabled:     false,
		})
		paths = append(paths, path)
	}
	return entries, paths
}

// diffDeletedPaths returns DB-resident paths that no longer exist remotely.
func diffDeletedPaths(remote map[string]struct{}, existing map[string]bool) []string {
	out := make([]string, 0)
	for path := range existing {
		if _, ok := remote[path]; !ok {
			out = append(out, path)
		}
	}
	return out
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

// processOperations iterates through paths and operations in the spec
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

func shouldSkipPath(path string) bool {
	return strings.HasPrefix(path, "/actuator")
}

// createRouteConfig creates a route configuration from a path and operation
func (p *SwaggerParser) createRouteConfig(path, method string, operation *openapi3.Operation) *requester.RouteConfig {
	routeConfig := &requester.RouteConfig{
		Path:        path,
		Method:      method,
		Description: operationDescription(operation),
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		// Add operation-specific configuration
		MethodConfig: requester.MethodConfig{
			// Add query parameters
			QueryParams: extractQueryParams(operation),
			BodyFields:  make([]requester.BodyFieldInfo, 0),
		},
	}

	// Add operation-specific headers
	if accept := firstResponseContentType(operation); accept != "" {
		routeConfig.Headers["Accept"] = accept
	}

	if methodHasBody(method) {
		if bodySchema, _ := getFirstBodySchema(operation); bodySchema != nil {
			routeConfig.MethodConfig.BodyFields = extractBodyFields(bodySchema, p.doc)
		}
	}

	return routeConfig
}

// operationDescription picks the most informative human description for an
// operation, preferring the longer Description and falling back to Summary.
func operationDescription(op *openapi3.Operation) string {
	// Add operation description if available
	if op.Description != "" {
		return op.Description
	}
	// Fallback to summary if description is not available
	return op.Summary
}

// firstResponseContentType returns the first content type advertised by any
// response of the operation, or "" if none is declared.
func firstResponseContentType(op *openapi3.Operation) string {
	if op.Responses == nil {
		return ""
	}
	// Get the first response's content type
	for _, response := range op.Responses.Map() {
		if response.Value == nil || response.Value.Content == nil {
			continue
		}
		for contentType := range response.Value.Content {
			return contentType
		}
	}
	return ""
}

// extractQueryParams converts the operation's `in: query` parameters to the
// project's QueryParamInfo representation.
func extractQueryParams(op *openapi3.Operation) []requester.QueryParamInfo {
	out := make([]requester.QueryParamInfo, 0)
	for _, param := range op.Parameters {
		if param.Value == nil || param.Value.In != "query" {
			continue
		}
		out = append(out, requester.QueryParamInfo{
			Name:        param.Value.Name,
			Description: strings.TrimSpace(param.Value.Description),
		})
	}
	return out
}

// methodHasBody reports whether the HTTP method conventionally carries a
// request body that the parser should describe to the LLM.
func methodHasBody(method string) bool {
	return method == "POST" || method == "PUT" || method == "PATCH"
}
