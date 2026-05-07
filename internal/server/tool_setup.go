package server

import (
	"fmt"
	"strings"

	"mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/internal/parser"
	"mcp-proxy/internal/utils"
	"go.uber.org/zap"
)

// Info 返回当前服务器信息快照（不含工具列表）
func (s *Server) Info() ServerInfo {
	return ServerInfo{
		ServerName:    s.config.Server.Name,
		ServerVersion: s.config.Server.Version,
		Host:          s.config.Server.Host,
		Port:          s.config.Server.Port,
		Mode:          string(s.config.Server.Mode),
		EndpointName:  s.config.EndpointConfig.Name,
		EndpointVer:   s.config.EndpointConfig.Version,
		BaseURL:       s.config.EndpointConfig.BaseURL,
		GatewayURL:    s.config.EndpointConfig.GatewayURL,
		DocPath:       s.config.EndpointConfig.DocPath,
	}
}

// ListTools 返回工具列表快照
func (s *Server) ListTools() []ToolInfo {
	routes := s.parser.GetRouteTools()
	// 读取路径启用状态（按服务名+path），若 DB 不可用则全部为 false
	enabledMap := s.loadPathEnabledMap()
	tools := make([]ToolInfo, 0, len(routes))
	for _, rt := range routes {
		tools = append(tools, s.routeToToolInfo(rt, enabledMap))
	}
	return tools
}

// routeToToolInfo projects a parser RouteTool into the ToolInfo wire-shape
// used by the admin UI. enabledMap is consulted for the per-path Enabled
// flag; an empty map means the DB has no record for this service so the flag
// stays false (the caller can choose how to interpret that).
func (s *Server) routeToToolInfo(rt *parser.RouteTool, enabledMap map[string]bool) ToolInfo {
	fullURL := utils.JoinURLPath(s.config.EndpointConfig.BaseURL, rt.RouteConfig.Path)
	gatewayURL := ""
	if strings.TrimSpace(s.config.EndpointConfig.GatewayURL) != "" {
		gatewayURL = utils.JoinURLPath(s.config.EndpointConfig.GatewayURL, rt.RouteConfig.Path)
	}
	hasBody := rt.RouteConfig.Method == "POST" || rt.RouteConfig.Method == "PUT" || rt.RouteConfig.Method == "PATCH"
	var fu *FileUploadInfo
	if rt.RouteConfig.MethodConfig.FileUpload != nil {
		fu = &FileUploadInfo{
			FieldName:    rt.RouteConfig.MethodConfig.FileUpload.FieldName,
			AllowedTypes: rt.RouteConfig.MethodConfig.FileUpload.AllowedTypes,
			MaxSize:      rt.RouteConfig.MethodConfig.FileUpload.MaxSize,
		}
	}
	return ToolInfo{
		Name:             rt.Tool.Name,
		Description:      rt.Tool.Description,
		Method:           rt.RouteConfig.Method,
		Path:             rt.RouteConfig.Path,
		FullURL:          fullURL,
		GatewayURL:       gatewayURL,
		RouteDescription: rt.RouteConfig.Description,
		Headers:          rt.RouteConfig.Headers,
		Parameters:       rt.RouteConfig.Parameters,
		QueryParams:      rt.RouteConfig.MethodConfig.QueryParams,
		BodyFields:       rt.RouteConfig.MethodConfig.BodyFields,
		FormFields:       rt.RouteConfig.MethodConfig.FormFields,
		FileUpload:       fu,
		HasRequestBody:   hasBody,
		Enabled:          enabledMap[rt.RouteConfig.Path],
	}
}

// loadPathEnabledMap returns the SwaggerPath rows for this server's service
// indexed by path. The boolean value is the row's Enabled flag. Returns an
// empty map (not nil) when the DB is unavailable so callers can use
// `len(map) == 0` to detect "no DB constraint" vs "DB says everything off".
func (s *Server) loadPathEnabledMap() map[string]bool {
	out := map[string]bool{}
	db := config.DB()
	if db == nil {
		return out
	}
	var rows []appModels.SwaggerPath
	_ = db.Where("service_name = ?", s.config.EndpointConfig.Name).Find(&rows).Error
	for _, r := range rows {
		out[r.Path] = r.Enabled
	}
	return out
}

func (s *Server) setupTools() error {
	if err := s.parser.Init(s.config); err != nil {
		return fmt.Errorf("failed to initialize parser: %w", err)
	}

	routes := s.parser.GetRouteTools()
	// 仅为启用状态的路径注册工具
	enabledMap := s.loadPathEnabledMap()
	for _, route := range routes {
		// When the DB has any rows for this service we honor them: a path is
		// only registered if its row is explicitly enabled. When the DB is
		// unavailable (empty map) we fall back to registering everything.
		if len(enabledMap) > 0 && !enabledMap[route.RouteConfig.Path] {
			continue
		}
		tool := route.Tool
		executor, err := s.requester.BuildRouteExecutor(route.RouteConfig)
		if err != nil {
			logger.Error("Failed to build route executor", zap.String("tool", tool.Name), zap.Error(err))
			continue
		}

		s.mcp.AddTool(tool, s.tool.CreateHandler(&tool, executor))
	}
	return nil
}
