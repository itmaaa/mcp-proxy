package web

import (
	"net/http"
	"strings"

	"mcp-proxy/parser"
	"mcp-proxy/registry"
	"mcp-proxy/requester"
	"mcp-proxy/server"
	"mcp-proxy/utils"
)

// ToolInfo 提供用于外部展示的工具信息快照
type ToolInfo struct {
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	Method           string            `json:"method"`
	Path             string            `json:"path"`
	FullURL          string            `json:"full_url,omitempty"`
	GatewayURL       string            `json:"gateway_url,omitempty"`
	RouteDescription string            `json:"route_description,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	Parameters       map[string]string `json:"parameters,omitempty"`
	// PathParams 是 URL 模板里的 {id}/{userId} 这类位置参数。Swagger 标记
	// 为 in: path 的参数会落在这里，dashboard 用它跟 query_params/body_fields
	// 一起渲染 field details 表，告诉调用方"这个 tool 必须带 path 参数"。
	PathParams  []requester.PathParamInfo  `json:"path_params,omitempty"`
	QueryParams []requester.QueryParamInfo `json:"query_params,omitempty"`
	// HeaderParams 是 swagger spec 里 `in: header` 声明的参数，调用方必须传，
	// 跟上面 Headers（proxy 自动加的 Accept/Content-Type）是两回事。
	HeaderParams     []requester.HeaderParamInfo `json:"header_params,omitempty"`
	BodyFields       []requester.BodyFieldInfo   `json:"body_fields,omitempty"`
	FormFieldDetails []requester.BodyFieldInfo   `json:"form_field_details,omitempty"`
	FileUpload       *FileUploadInfo             `json:"file_upload,omitempty"`
	HasRequestBody   bool                        `json:"has_request_body,omitempty"`
	// RequestExample 是"复制即可跑"的调用 args 模板，跟 BodyFields 互补——
	// BodyFields 是字段属性表，RequestExample 是嵌套调用契约。
	RequestExample interface{} `json:"request_example,omitempty"`
	// ResponseExamples 按 OpenAPI 状态码（"200"/"default"/"4XX"）分组的响应
	// example，spec 显式提供的优先用，否则按 schema 推导。
	ResponseExamples map[string]interface{} `json:"response_examples,omitempty"`
	Enabled          bool                   `json:"enabled,omitempty"`
}

// FileUploadInfo 文件上传配置
type FileUploadInfo struct {
	FieldName    string   `json:"field_name"`
	AllowedTypes []string `json:"allowed_types"`
	MaxSize      int64    `json:"max_size"`
	Required     bool     `json:"required,omitempty"`
}

// ServerInfo 提供用于外部展示的服务信息快照
type ServerInfo struct {
	ServerName    string     `json:"server_name"`
	ServerVersion string     `json:"server_version"`
	Host          string     `json:"host"`
	Port          int        `json:"port"`
	Mode          string     `json:"mode"`
	EndpointName  string     `json:"endpoint_name"`
	EndpointVer   string     `json:"endpoint_version"`
	BaseURL       string     `json:"base_url"`
	GatewayURL    string     `json:"gateway_url"`
	DocPath       string     `json:"doc_path"`
	Tools         []ToolInfo `json:"tools,omitempty"`
}

func RegisterServersAPI(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.HandleFunc("/mcp/servers", handleServersList())
}

func handleServersList() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries := registry.Global.List()
		result := make([]ServerInfo, 0, len(entries))
		for _, e := range entries {
			info := serverInfo(e.Server)
			info.Tools = listTools(e.Server)
			result = append(result, info)
		}
		utils.WriteJSON(w, result)
	}
}

func serverInfo(s *server.Server) ServerInfo {
	cfg := s.Config()
	return ServerInfo{
		ServerName:    cfg.Server.Name,
		ServerVersion: cfg.Server.Version,
		Host:          cfg.Server.Host,
		Port:          cfg.Server.Port,
		Mode:          string(cfg.Server.Mode),
		EndpointName:  cfg.Endpoint.Name,
		EndpointVer:   cfg.Endpoint.Version,
		BaseURL:       cfg.Endpoint.BaseURL,
		GatewayURL:    cfg.Endpoint.GatewayURL,
		DocPath:       cfg.Endpoint.DocPath,
	}
}

func listTools(s *server.Server) []ToolInfo {
	routes := s.Parser().GetRouteTools()
	enabledMap := s.LoadEnabledPathMap()
	tools := make([]ToolInfo, 0, len(routes))
	for _, rt := range routes {
		tools = append(tools, routeToToolInfo(s, rt, enabledMap))
	}
	return tools
}

func routeToToolInfo(s *server.Server, rt *parser.RouteTool, enabledMap map[string]bool) ToolInfo {
	cfg := s.Config()
	fullURL := utils.JoinURLPath(cfg.Endpoint.BaseURL, rt.RouteConfig.Path)
	gatewayURL := ""
	if strings.TrimSpace(cfg.Endpoint.GatewayURL) != "" {
		gatewayURL = utils.JoinURLPath(cfg.Endpoint.GatewayURL, rt.RouteConfig.Path)
	}
	hasBody := rt.RouteConfig.Method == "POST" || rt.RouteConfig.Method == "PUT" || rt.RouteConfig.Method == "PATCH"
	var fu *FileUploadInfo
	if rt.RouteConfig.Parameters.FileUpload != nil {
		fu = &FileUploadInfo{
			FieldName:    rt.RouteConfig.Parameters.FileUpload.FieldName,
			AllowedTypes: rt.RouteConfig.Parameters.FileUpload.AllowedTypes,
			MaxSize:      rt.RouteConfig.Parameters.FileUpload.MaxSize,
			Required:     rt.RouteConfig.Parameters.FileUpload.Required,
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
		PathParams:       rt.RouteConfig.Parameters.PathParams,
		QueryParams:      rt.RouteConfig.Parameters.QueryParams,
		HeaderParams:     rt.RouteConfig.Parameters.HeaderParams,
		BodyFields:       rt.RouteConfig.Parameters.BodyFields,
		FormFieldDetails: rt.RouteConfig.Parameters.FormFields,
		FileUpload:       fu,
		HasRequestBody:   hasBody,
		RequestExample:   rt.RouteConfig.RequestExample,
		ResponseExamples: rt.RouteConfig.ResponseExamples,
		Enabled:          enabledMap[rt.RouteConfig.Path],
	}
}
