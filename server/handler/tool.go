package handler

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mark3labs/mcp-go/mcp"
	"mcp-proxy/requester"
)

// CreateToolHandler creates a handler function for a specific MCP tool.
// Authentication is handled at the HTTP middleware layer, not here.
func CreateToolHandler(tool *mcp.Tool, executor requester.RouteExecutor) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		params := request.GetArguments()
		resp, err := executor(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("failed to execute request for tool %s: %w", tool.Name, err)
		}

		if resp.StatusCode >= http.StatusBadRequest {
			return mcp.NewToolResultError(fmt.Sprintf("HTTP Error %d: %s", resp.StatusCode, string(resp.Body))), nil
		}

		return mcp.NewToolResultText(string(resp.Body)), nil
	}
}
