package swagger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"mcp-proxy/internal/config"
)

// FetchSwaggerBytes 获取远程 swagger 文档的 UTF-8 字节（若为 JSON 则进行缩进格式化）
func FetchSwaggerBytes(cfg *config.EndpointConfig) ([]byte, error) {
	url := cfg.BaseURL + cfg.DocPath
	timeout := 10 * time.Second

	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("请求失败: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	// 若为 JSON，尝试美化缩进
	var tmp interface{}
	if json.Unmarshal(body, &tmp) == nil {
		var buf bytes.Buffer
		if err := json.Indent(&buf, body, "", "  "); err == nil {
			return buf.Bytes(), nil
		}
	}
	return body, nil
}
