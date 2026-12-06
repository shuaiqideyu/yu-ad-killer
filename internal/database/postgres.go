package database

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"telegram-ban-bot/internal/database/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	pgMaxOpen = 4
	pgMaxIdle = 2
)

// BotSchema 是某个机器人自己的表所在 schema。词库不在这里。
func BotSchema(botUserID int64) (string, error) {
	if botUserID <= 0 {
		return "", fmt.Errorf("bot id 无效")
	}
	return fmt.Sprintf("bot_%d", botUserID), nil
}

// OpenShared 连接公共 schema。关键词和克隆登记在这里，所有机器人共用。
func OpenShared(dsn string) (*gorm.DB, error) {
	db, err := openPostgres(dsn, "public")
	if err != nil {
		return nil, err
	}
	if err := db.AutoMigrate(&models.Keyword{}, &models.CloneBot{}); err != nil {
		return nil, fmt.Errorf("公共表迁移失败: %w", err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uk_keywords_type_word ON keywords (type, keyword)`).Error; err != nil {
		return nil, fmt.Errorf("关键词唯一索引失败: %w", err)
	}
	log.Printf("[PostgreSQL] 共享词库已连接")
	return db, nil
}

// OpenBot 连接某个机器人自己的 schema。用户、封禁、白名单、管理员和设置在这里。
func OpenBot(dsn string, botUserID int64) (*gorm.DB, error) {
	schema, err := BotSchema(botUserID)
	if err != nil {
		return nil, err
	}
	admin, err := openPostgres(dsn, "public")
	if err != nil {
		return nil, err
	}
	if err := admin.Exec("CREATE SCHEMA IF NOT EXISTS " + schema).Error; err != nil {
		return nil, fmt.Errorf("创建 schema %s 失败: %w", schema, err)
	}
	sqlDB, _ := admin.DB()
	if sqlDB != nil {
		_ = sqlDB.Close()
	}

	db, err := openPostgres(dsn, schema+",public")
	if err != nil {
		return nil, err
	}
	var current string
	if err := db.Raw(`SELECT current_schema()`).Scan(&current).Error; err != nil {
		return nil, err
	}
	if current != schema {
		return nil, fmt.Errorf("search_path 没有落到 %s，当前是 %s", schema, current)
	}
	if err := db.AutoMigrate(
		&models.User{},
		&models.BioHistory{},
		&models.BanRecord{},
		&models.Admin{},
		&models.BotSettings{},
		&models.Whitelist{},
	); err != nil {
		return nil, fmt.Errorf("机器人表迁移失败: %w", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE users ALTER COLUMN ban_reason TYPE text`,
		`ALTER TABLE ban_records ALTER COLUMN triggered_keyword TYPE text`,
		`ALTER TABLE ban_records ALTER COLUMN reason TYPE text`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return nil, fmt.Errorf("放宽文本列失败: %w", err)
		}
	}
	log.Printf("[PostgreSQL] 机器人库已连接 schema=%s", schema)
	return db, nil
}

func openPostgres(dsn, searchPath string) (*gorm.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("缺少 DATABASE_URL")
	}
	full, err := dsnWithSearchPath(dsn, searchPath)
	if err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(full)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL 无法解析: %w", err)
	}
	sqlDB := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SELECT set_config('search_path', $1, false)`, searchPath)
		return err
	}))
	sqlDB.SetMaxOpenConns(pgMaxOpen)
	sqlDB.SetMaxIdleConns(pgMaxIdle)
	sqlDB.SetConnMaxLifetime(time.Hour)
	sqlDB.SetConnMaxIdleTime(10 * time.Minute)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Silent),
		PrepareStmt:            true,
		SkipDefaultTransaction: true,
		NowFunc: func() time.Time {
			return time.Now().Local()
		},
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("连接 PostgreSQL 失败: %w", err)
	}
	return db, nil
}

func dsnWithSearchPath(dsn, searchPath string) (string, error) {
	if !strings.Contains(dsn, "://") {
		return strings.TrimSpace(dsn) + " search_path=" + searchPath, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("DATABASE_URL 无法解析: %w", err)
	}
	q := u.Query()
	q.Set("search_path", searchPath)
	if q.Get("application_name") == "" {
		q.Set("application_name", "chavipbot")
	}
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
