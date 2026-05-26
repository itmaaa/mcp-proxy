package config

import (
	"fmt"
	"io"
	"log"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// globalDB provides global reusable *gorm.DB
var globalDB *gorm.DB

// MustDB returns the global DB, lazily initializing it from Cfg if needed.
// It panics if Cfg is nil or the connection fails — DB is a hard dependency.
func MustDB() *gorm.DB {
	if globalDB != nil {
		return globalDB
	}
	if Cfg == nil {
		panic("config is nil, cannot initialize database")
	}
	db, err := gorm.Open(mysql.Open(Cfg.ConnectInfo()), &gorm.Config{
		Logger: newQuietGormLogger(),
	})
	if err != nil {
		panic(fmt.Sprintf("failed to connect to database: %v", err))
	}
	globalDB = db
	return globalDB
}

// newQuietGormLogger returns a GORM logger that only surfaces real problems:
//   - LogLevel=Warn   — drops the per-query Info traces (the "[0.504ms] [rows:0] SELECT ..." spam)
//   - IgnoreRecordNotFoundError=true — gorm.ErrRecordNotFound is used as a sentinel by callers
//     (e.g. checkPortUnique), so it's not actually an error worth logging
//   - SlowThreshold=500ms — slow queries still get a Warn so we don't lose perf signals
//   - Discard writer — even Warn/Error go nowhere by default; if we ever want them,
//     swap io.Discard for os.Stderr. The project's zap logger is the canonical sink;
//     bridging GORM into it would require breaking the config↔logger import cycle.
func newQuietGormLogger() gormlogger.Interface {
	return gormlogger.New(
		log.New(io.Discard, "", log.LstdFlags),
		gormlogger.Config{
			SlowThreshold:             500 * time.Millisecond,
			LogLevel:                  gormlogger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false,
		},
	)
}

// ConnectInfo constructs MySQL connection string based on config
func (c *Config) ConnectInfo() string {
	host := c.DB.Host
	port := c.DB.Port
	user := c.DB.User
	password := c.DB.Password
	database := c.DB.Database
	if database == "" {
		database = "mcp_proxy"
	}
	params := c.DB.Params
	if params == "" {
		params = "parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci"
	}
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?%s", user, password, host, port, database, params)
}
