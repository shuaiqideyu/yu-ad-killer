package database

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/glebarez/sqlite"
)

// ImportSQLiteOnce 在 PostgreSQL 还是空的时候，把现有 SQLite 词库和各机器人的数据搬进来。
// 词库取所有库的并集，写进公共 keywords。每个机器人的其余表进自己的 schema。
func ImportSQLiteOnce(dsn, mainPath, cloneDir string, mainBotID int64) error {
	shared, err := OpenShared(dsn)
	if err != nil {
		return err
	}
	sqlDB, err := shared.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	if mainPath == "" {
		mainPath = "data/chavipbot.db"
	}
	if _, err := os.Stat(mainPath); err != nil {
		log.Printf("[导入] 没有旧的 SQLite 文件，跳过")
		return nil
	}

	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM keywords`).Scan(&n); err != nil {
		return err
	}

	files := map[int64]string{mainBotID: mainPath}
	if cloneDir == "" {
		cloneDir = "data/clones"
	}
	entries, _ := os.ReadDir(cloneDir)
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, "clone-") || !strings.HasSuffix(name, ".db") {
			continue
		}
		idText := strings.TrimSuffix(strings.TrimPrefix(name, "clone-"), ".db")
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		files[id] = filepath.Join(cloneDir, name)
	}

	if n > 0 {
		log.Printf("[导入] 共享词库已有 %d 条，不再重复合并", n)
	} else {
		kw, err := importKeywords(sqlDB, files)
		if err != nil {
			return err
		}
		log.Printf("[导入] 共享词库写入 %d 条", kw)
	}

	for botID, path := range files {
		schema, err := BotSchema(botID)
		if err != nil {
			return err
		}
		botDB, err := OpenBot(dsn, botID)
		if err != nil {
			return err
		}
		botSQL, err := botDB.DB()
		if err != nil {
			return err
		}
		var users int
		if err := botSQL.QueryRow(`SELECT count(*) FROM users`).Scan(&users); err != nil {
			return err
		}
		if users > 0 {
			_ = botSQL.Close()
			log.Printf("[导入] %s 已有用户，跳过", schema)
			continue
		}
		if err := importBotTables(botSQL, path); err != nil {
			_ = botSQL.Close()
			return fmt.Errorf("导入 %s: %w", schema, err)
		}
		_ = botSQL.Close()
		log.Printf("[导入] %s 已从 SQLite 搬入", schema)
	}

	if err := importCloneBots(sqlDB, mainPath); err != nil {
		return err
	}
	return nil
}

func importKeywords(dst *sql.DB, files map[int64]string) (int, error) {
	tx, err := dst.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	inserted := 0
	seen := map[string]struct{}{}
	for _, path := range files {
		src, err := sql.Open("sqlite", path)
		if err != nil {
			return 0, err
		}
		rows, err := src.Query(`SELECT type, keyword, created_by, created_at FROM keywords`)
		if err != nil {
			src.Close()
			return 0, err
		}
		for rows.Next() {
			var typ, word, createdBy, createdAt any
			if err := rows.Scan(&typ, &word, &createdBy, &createdAt); err != nil {
				rows.Close()
				src.Close()
				return 0, err
			}
			wordText := asString(word)
			if wordText == "" {
				continue
			}
			key := asString(typ) + "\n" + wordText
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			var created any
			if createdBy != nil {
				created = asInt64(createdBy)
			}
			res, err := tx.Exec(
				`INSERT INTO keywords (type, keyword, created_by, created_at) VALUES ($1,$2,$3,COALESCE($4::timestamptz, now())) ON CONFLICT (type, keyword) DO NOTHING`,
				asString(typ), wordText, created, asTime(createdAt),
			)
			if err != nil {
				rows.Close()
				src.Close()
				return 0, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				inserted++
			}
		}
		err = rows.Err()
		rows.Close()
		src.Close()
		if err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

func importBotTables(dst *sql.DB, path string) error {
	src, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer src.Close()
	tx, err := dst.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := copyUsers(tx, src); err != nil {
		return err
	}
	if err := copySimple(tx, src, `SELECT id, user_id, bio, detected_at FROM bio_history`,
		`INSERT INTO bio_history (id, user_id, bio, detected_at) VALUES ($1,$2,$3,COALESCE($4::timestamptz, now())) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if err := copyBans(tx, src); err != nil {
		return err
	}
	if err := copySimple(tx, src, `SELECT id, user_id, role, created_by, created_at FROM admins`,
		`INSERT INTO admins (id, user_id, role, created_by, created_at) VALUES ($1,$2,$3,$4,COALESCE($5::timestamptz, now())) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if err := copySettings(tx, src); err != nil {
		return err
	}
	if err := copySimple(tx, src, `SELECT id, user_id, added_by, created_at FROM whitelists`,
		`INSERT INTO whitelists (id, user_id, added_by, created_at) VALUES ($1,$2,$3,COALESCE($4::timestamptz, now())) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return fixSequences(dst)
}

func copyUsers(tx *sql.Tx, src *sql.DB) error {
	rows, err := src.Query(`SELECT id, username, first_name, last_name, is_banned, ban_reason, banned_at, self_unban_used, created_at, updated_at FROM users`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, username, first, last, banned, reason, bannedAt, selfUnban, createdAt, updatedAt any
		if err := rows.Scan(&id, &username, &first, &last, &banned, &reason, &bannedAt, &selfUnban, &createdAt, &updatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO users (id, username, first_name, last_name, is_banned, ban_reason, banned_at, self_unban_used, created_at, updated_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7::timestamptz,$8,COALESCE($9::timestamptz, now()), COALESCE($10::timestamptz, now()))
			 ON CONFLICT (id) DO NOTHING`,
			asInt64(id), asString(username), asString(first), asString(last), asBool(banned), asString(reason), asTime(bannedAt), asBool(selfUnban), asTime(createdAt), asTime(updatedAt),
		); err != nil {
			return err
		}
	}
	return rows.Err()
}

func copyBans(tx *sql.Tx, src *sql.DB) error {
	rows, err := src.Query(`SELECT id, user_id, ban_type, triggered_keyword, message_text, banned_by, chat_id, banned_at, until_date, revoked_at, reason FROM ban_records`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, userID, banType, keyword, message, bannedBy, chatID, bannedAt, until, revoked, reason any
		if err := rows.Scan(&id, &userID, &banType, &keyword, &message, &bannedBy, &chatID, &bannedAt, &until, &revoked, &reason); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO ban_records (id, user_id, ban_type, triggered_keyword, message_text, banned_by, chat_id, banned_at, until_date, revoked_at, reason)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($8::timestamptz, now()),$9::timestamptz,$10::timestamptz,$11)
			 ON CONFLICT (id) DO NOTHING`,
			asInt64(id), asInt64(userID), asString(banType), asString(keyword), asString(message), asInt64(bannedBy), asInt64(chatID), asTime(bannedAt), asTime(until), asTime(revoked), asString(reason),
		); err != nil {
			return err
		}
	}
	return rows.Err()
}

func copySettings(tx *sql.Tx, src *sql.DB) error {
	rows, err := src.Query(`SELECT id, work_group_id, broadcast_chat_id, water_detect_disabled, spam_detect_disabled, forward_burst_disabled, non_admin_bot_action, updated_at FROM bot_settings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, work, broadcast, water, spam, forward, action, updated any
		if err := rows.Scan(&id, &work, &broadcast, &water, &spam, &forward, &action, &updated); err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO bot_settings (id, work_group_id, broadcast_chat_id, water_detect_disabled, spam_detect_disabled, forward_burst_disabled, non_admin_bot_action, updated_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($8::timestamptz, now()))
			 ON CONFLICT (id) DO NOTHING`,
			asInt64(id), asInt64(work), asInt64(broadcast), asBool(water), asBool(spam), asBool(forward), asString(action), asTime(updated),
		); err != nil {
			return err
		}
	}
	return rows.Err()
}

func copySimple(tx *sql.Tx, src *sql.DB, query, insert string) error {
	rows, err := src.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if _, err := tx.Exec(insert, normalize(vals)...); err != nil {
			return err
		}
	}
	return rows.Err()
}

func importCloneBots(dst *sql.DB, mainPath string) error {
	var n int
	if err := dst.QueryRow(`SELECT count(*) FROM clone_bots`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	src, err := sql.Open("sqlite", mainPath)
	if err != nil {
		return err
	}
	defer src.Close()
	rows, err := src.Query(`SELECT bot_user_id, bot_username, token, local_admin_id, db_path, enabled, created_by, created_at, updated_at FROM clone_bots`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var botID, username, token, adminID, dbPath, enabled, createdBy, createdAt, updatedAt any
		if err := rows.Scan(&botID, &username, &token, &adminID, &dbPath, &enabled, &createdBy, &createdAt, &updatedAt); err != nil {
			return err
		}
		if _, err := dst.Exec(
			`INSERT INTO clone_bots (bot_user_id, bot_username, token, local_admin_id, db_path, enabled, created_by, created_at, updated_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($8::timestamptz, now()), COALESCE($9::timestamptz, now()))
			 ON CONFLICT (bot_user_id) DO NOTHING`,
			asInt64(botID), asString(username), asString(token), asInt64(adminID), asString(dbPath), asBool(enabled), asInt64(createdBy), asTime(createdAt), asTime(updatedAt),
		); err != nil {
			return err
		}
	}
	return rows.Err()
}

func fixSequences(db *sql.DB) error {
	for _, table := range []string{"bio_history", "ban_records", "admins", "whitelists"} {
		var maxID sql.NullInt64
		if err := db.QueryRow(`SELECT MAX(id) FROM ` + table).Scan(&maxID); err != nil {
			return err
		}
		if !maxID.Valid {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%s','id'), $1, true)`, table), maxID.Int64); err != nil {
			return err
		}
	}
	return nil
}

func asString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}

func asInt64(v any) int64 {
	switch t := v.(type) {
	case nil:
		return 0
	case int64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case float64:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	case []byte:
		return asInt64(string(t))
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int64:
		return t != 0
	case int:
		return t != 0
	case string:
		return t == "1" || t == "true"
	case []byte:
		return asBool(string(t))
	default:
		return false
	}
}

func asTime(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case time.Time:
		if t.IsZero() {
			return nil
		}
		return t
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return t
	case []byte:
		return asTime(string(t))
	default:
		return nil
	}
}

func normalize(vals []any) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		switch t := v.(type) {
		case []byte:
			out[i] = string(t)
		default:
			out[i] = v
		}
	}
	return out
}
