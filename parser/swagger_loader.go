package parser

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"time"

	"encoding/json"
	"mcp-proxy/config"
	"mcp-proxy/logger"
	appModels "mcp-proxy/models"

	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

// loadSwaggerData returns the swagger document bytes plus a flag telling the
// caller whether the bytes were just fetched from the remote (true) or served
// from the DB cache (false).
func (p *SwaggerParser) loadSwaggerData(conf *config.InstanceConfig) ([]byte, bool, error) {
	// 1) Prefer the DB cache.
	if data := loadSwaggerFromDB(conf.Endpoint.Name); len(data) > 0 {
		return data, false, nil
	}
	// 2) Fetch remotely and persist when cache is missing.
	data, err := fetchAndPersistSwagger(conf)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// loadSwaggerFromDB returns the cached swagger document for `name`, or nil
// when the DB is unavailable or the row is missing/empty.
func loadSwaggerFromDB(name string) []byte {
	db := config.MustDB()
	var doc appModels.SwaggerDoc
	if err := db.First(&doc, "name = ?", name).Error; err != nil || doc.Content == "" {
		return nil
	}
	logger.Info("Load swagger from DB success", zap.String("name", name))
	return []byte(doc.Content)
}

// fetchAndPersistSwagger pulls the spec from the configured remote endpoint
// and best-effort upserts it into the cache table.
func fetchAndPersistSwagger(conf *config.InstanceConfig) ([]byte, error) {
	timeout := 10 * time.Second
	if conf.Server.Timeout != "" {
		if d, err := time.ParseDuration(conf.Server.Timeout); err == nil {
			timeout = d
		}
	}
	data, err := fetchSwaggerBytes(&conf.Endpoint, timeout)
	if err != nil {
		logger.Error("Load swagger failed (db/remote)", zap.Error(err))
		return nil, err
	}
	persistSwaggerToDB(conf.Endpoint.Name, data)
	return data, nil
}

// persistSwaggerToDB upserts a swagger document into the cache table. DB
// failures are logged-and-ignored — the caller already has the data in memory.
func persistSwaggerToDB(name string, data []byte) {
	db := config.MustDB()
	// Ensure cache tables exist before the upsert.
	_ = db.AutoMigrate(&appModels.SwaggerDoc{}, &appModels.SwaggerPath{})
	doc := appModels.SwaggerDoc{Name: name, Content: string(data)}
	// Upsert by the unique name index.
	_ = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"content", "updated_at"}),
	}).Create(&doc).Error
}

// fetchSwaggerBytes downloads the remote swagger document and pretty-prints
// JSON responses for stable storage.
func fetchSwaggerBytes(ec *config.EndpointConfig, timeout time.Duration) ([]byte, error) {
	url := ec.BaseURL + ec.DocPath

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
	// Pretty-print JSON when possible.
	var tmp interface{}
	if json.Unmarshal(body, &tmp) == nil {
		var buf bytes.Buffer
		if err := json.Indent(&buf, body, "", "  "); err == nil {
			return buf.Bytes(), nil
		}
	}
	return body, nil
}
