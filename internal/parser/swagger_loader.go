package parser

import (
	cfg "mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	appModels "mcp-proxy/internal/models"
	"mcp-proxy/swagger"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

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
