package parser

import (
	cfg "mcp-proxy/internal/config"
	"mcp-proxy/internal/logger"
	appModels "mcp-proxy/internal/models"
	"github.com/getkin/kin-openapi/openapi3"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
