// Package storage 负责 SQLite 打开、迁移与关闭。
// 使用纯 Go 驱动（glebarez/sqlite，基于 modernc.org/sqlite），
// 可 CGO_ENABLED=0 静态编译单二进制。
package storage

import (
	"fmt"
	"log"
	"os"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"tooldatasetstudio/internal/config"
	"tooldatasetstudio/internal/model"
)

// Open 打开（或创建）SQLite 数据库并执行自动迁移。
func Open(cfg *config.Config) (*gorm.DB, error) {
	for _, dir := range []string{cfg.DataDirAbs(), cfg.ExportsDirAbs()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建目录 %s 失败: %w", dir, err)
		}
	}

	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
		cfg.DBPath())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}

	// 确认外键约束确实开启（级联删除依赖它）。
	var fk int
	if err := db.Raw("PRAGMA foreign_keys").Scan(&fk).Error; err != nil || fk != 1 {
		log.Printf("警告: SQLite foreign_keys 未开启 (value=%d, err=%v)，级联删除将由应用层事务保证", fk, err)
	}

	if err := db.AutoMigrate(&model.Project{}, &model.Tool{}, &model.GenerationTask{}, &model.Sample{}, &model.Export{}, &model.Setting{}); err != nil {
		return nil, fmt.Errorf("数据库迁移失败: %w", err)
	}
	return db, nil
}

// Close 关闭底层数据库连接。
func Close(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
