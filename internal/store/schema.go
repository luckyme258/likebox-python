package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

// Schema 与 app.py 的 SCHEMA 逐字一致。
//
// 改这张表的门槛很高：一旦 Go 版多建一列或改了默认值，Python 版再打开这份库
// 就会看到自己不认识的东西（或者反过来），双跑阶段直接失效。真的需要改，先在
// docs 里写清原因和回滚方式。
const Schema = `
CREATE TABLE IF NOT EXISTS libraries (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL,
    browser    TEXT NOT NULL DEFAULT '商业浏览器',
    filename   TEXT,
    is_primary INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    tags       TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS folders (
    library_id INTEGER NOT NULL,
    path       TEXT NOT NULL,
    name       TEXT NOT NULL,
    parent     TEXT NOT NULL DEFAULT '',
    ord        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (library_id, path)
);
CREATE TABLE IF NOT EXISTS bookmarks (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id INTEGER NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    url        TEXT NOT NULL,
    folder     TEXT NOT NULL DEFAULT '',
    icon       TEXT,
    add_date   INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    tags       TEXT NOT NULL DEFAULT '',
    host       TEXT NOT NULL DEFAULT '',
    net_status INTEGER NOT NULL DEFAULT 0,
    net_error  TEXT NOT NULL DEFAULT '',
    domain_status INTEGER NOT NULL DEFAULT 0,
    domain_error  TEXT NOT NULL DEFAULT '',
    net_checked INTEGER NOT NULL DEFAULT 0,
    note       TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_bookmarks_lib_url_folder
    ON bookmarks(library_id, url, folder);
CREATE INDEX IF NOT EXISTS ix_bookmarks_library ON bookmarks(library_id);
CREATE INDEX IF NOT EXISTS ix_bookmarks_folder ON bookmarks(library_id, folder);
CREATE TABLE IF NOT EXISTS bookmark_opens (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    bookmark_id INTEGER NOT NULL,
    opened_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_opens_bookmark ON bookmark_opens(bookmark_id, opened_at);
CREATE TABLE IF NOT EXISTS excluded_domains (
    library_id INTEGER NOT NULL,
    domain     TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (library_id, domain)
);
CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
`

// SyncSchema 与 sync_engine.SYNC_SCHEMA 逐字一致。
const SyncSchema = `
CREATE TABLE IF NOT EXISTS sync_state (
    entity     TEXT NOT NULL,
    key        TEXT NOT NULL,
    hash       TEXT NOT NULL DEFAULT '',
    version    INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (entity, key)
);
CREATE TABLE IF NOT EXISTS sync_tombstones (
    entity     TEXT NOT NULL,
    key        TEXT NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0,
    origin     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (entity, key)
);
CREATE INDEX IF NOT EXISTS ix_sync_tombstones_deleted
    ON sync_tombstones(deleted_at);
`

// DefaultExcludedDomains 是首装时写进每个收藏夹的排除域名。
var DefaultExcludedDomains = []string{"github.com", "github.io", "raw.githubusercontent.com"}

// Init 复刻 app.py 的 init_db()，但把副作用全部收在这一次显式调用里。
//
// Python 版是在「模块导入时」就跑这些的；Go 版必须由 main 决定何时初始化，
// 否则任何一次库导入（比如跑测试）都会动数据库。
func Init(db *DB) error {
	tables, err := tableNames(db)
	if err != nil {
		return err
	}

	legacy := false
	if _, ok := tables["bookmarks"]; ok {
		columns, err := columnNames(db, "bookmarks")
		if err != nil {
			return err
		}
		_, hasLibraryID := columns["library_id"]
		legacy = !hasLibraryID
	}

	if legacy {
		if err := migrateLegacy(db); err != nil {
			return fmt.Errorf("迁移旧库失败: %w", err)
		}
	} else {
		if err := execScript(db, Schema); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}

	if err := upgradeSchema(db); err != nil {
		return fmt.Errorf("升级结构失败: %w", err)
	}

	// 空库 + 存在默认导入源时，Python 版会解析 HTML 建库。这一步属于导入功能，
	// 排在阶段 3；阶段 1 只保证不误建空收藏夹，所以明确不做，见 docs 阶段 1 备注。
	if err := ensureOnePrimary(db); err != nil {
		return fmt.Errorf("修正主收藏夹失败: %w", err)
	}

	if err := ensureExclusionsSeeded(db); err != nil {
		return fmt.Errorf("写入默认排除域名失败: %w", err)
	}

	if err := EnsureSyncSchema(db); err != nil {
		return fmt.Errorf("建同步表失败: %w", err)
	}
	if _, err := EnsureDeviceID(db); err != nil {
		return fmt.Errorf("生成设备 ID 失败: %w", err)
	}
	return nil
}

func tableNames(db *DB) (map[string]struct{}, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]struct{}{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[name] = struct{}{}
	}
	return names, rows.Err()
}

// columnNames 等价于 PRAGMA table_info 的第二列。table 参数只来自本包常量，
// 不接受外部输入（SQLite 不支持把表名做成参数）。
func columnNames(db Conn, table string) (map[string]struct{}, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]struct{}{}
	for rows.Next() {
		var (
			cid     int64
			name    string
			typ     string
			notNull int64
			dflt    sql.NullString
			pk      int64
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		names[name] = struct{}{}
	}
	return names, rows.Err()
}

// execScript 逐句执行建表脚本。
//
// modernc 对多语句 Exec 的支持不保证，逐句执行最稳；这个脚本里没有字符串字面量
// 含分号，简单切分是安全的。
func execScript(db Conn, script string) error {
	for _, statement := range splitStatements(script) {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("%w: %s", err, firstLine(statement))
		}
	}
	return nil
}

func splitStatements(script string) []string {
	parts := strings.Split(script, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		return text[:index]
	}
	return text
}

// upgradeSchema 复刻 app.py 的 upgrade_schema：补齐增量列、回填 host、补索引。
func upgradeSchema(db *DB) error {
	if err := ensureColumns(db, "libraries", [][2]string{
		{"tags", "tags TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}
	if err := ensureColumns(db, "bookmarks", [][2]string{
		{"tags", "tags TEXT NOT NULL DEFAULT ''"},
		{"host", "host TEXT NOT NULL DEFAULT ''"},
		{"net_status", "net_status INTEGER NOT NULL DEFAULT 0"},
		{"net_error", "net_error TEXT NOT NULL DEFAULT ''"},
		{"domain_status", "domain_status INTEGER NOT NULL DEFAULT 0"},
		{"domain_error", "domain_error TEXT NOT NULL DEFAULT ''"},
		{"net_checked", "net_checked INTEGER NOT NULL DEFAULT 0"},
		{"note", "note TEXT NOT NULL DEFAULT ''"},
	}); err != nil {
		return err
	}

	// 回填 host：先读完游标再写库，别一边遍历一边 UPDATE。
	type row struct {
		id   int64
		url  string
		host string
	}
	rows, err := db.Query(`SELECT id, url, host FROM bookmarks`)
	if err != nil {
		return err
	}
	items := []row{}
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.url, &item.host); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	return db.Tx(func(tx *sql.Tx) error {
		for _, item := range items {
			want := HostOf(item.url)
			if item.host != want {
				if _, err := tx.Exec(`UPDATE bookmarks SET host = ? WHERE id = ?`, want, item.id); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_bookmarks_host ON bookmarks(library_id, host)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_opens_bookmark ON bookmark_opens(bookmark_id, opened_at)`); err != nil {
			return err
		}
		return nil
	})
}

func ensureColumns(db Conn, table string, columns [][2]string) error {
	existing, err := columnNames(db, table)
	if err != nil {
		return err
	}
	for _, column := range columns {
		if _, ok := existing[column[0]]; ok {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, column[1])); err != nil {
			return err
		}
	}
	return nil
}

// migrateLegacy 处理单收藏夹时代的旧库：读出旧表数据、重建新结构、灌回一个收藏夹。
//
// 与 Python 版的差别：Python 会顺便把默认导入源 HTML 解析进新库。这里不解析，
// 理由是解析器属于阶段 3 的导入功能，两条路径共用更划算。旧库只剩老用户才有，
// 且数据本身一条不丢（只是少了「识别浏览器、导入收藏夹目录」这层加分项）。
func migrateLegacy(db *DB) error {
	type legacyRow struct {
		title, url, folder          string
		icon                        sql.NullString
		addDate, createdAt, updated int64
	}
	rows, err := db.Query(`SELECT title, url, folder, icon, add_date, created_at, updated_at FROM bookmarks`)
	if err != nil {
		return err
	}
	items := []legacyRow{}
	for rows.Next() {
		var item legacyRow
		if err := rows.Scan(&item.title, &item.url, &item.folder, &item.icon, &item.addDate, &item.createdAt, &item.updated); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	type legacyFolder struct {
		path, name, parent string
		ord                int64
	}
	folders := []legacyFolder{}
	folderRows, err := db.Query(`SELECT path, name, parent, ord FROM folders`)
	if err == nil {
		for folderRows.Next() {
			var item legacyFolder
			if err := folderRows.Scan(&item.path, &item.name, &item.parent, &item.ord); err != nil {
				folderRows.Close()
				return err
			}
			folders = append(folders, item)
		}
		folderRows.Close()
		if err := folderRows.Err(); err != nil {
			return err
		}
	}
	// 旧库可能连 folders 表都没有：这种错误等同于「没有旧文件夹」，不是致命问题。

	return db.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS bookmarks`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DROP TABLE IF EXISTS folders`); err != nil {
			return err
		}
		if err := execScript(tx, Schema); err != nil {
			return err
		}

		now := nowSeconds()
		name := "未知浏览器 · 旧数据"
		res, err := tx.Exec(
			`INSERT INTO libraries(name, browser, filename, is_primary, created_at) VALUES(?, ?, ?, ?, ?)`,
			name, "未知浏览器", "", 1, now,
		)
		if err != nil {
			return err
		}
		libraryID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := seedDefaultExclusions(tx, libraryID, now); err != nil {
			return err
		}
		for _, folder := range folders {
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO folders(library_id, path, name, parent, ord) VALUES(?, ?, ?, ?, ?)`,
				libraryID, folder.path, folder.name, folder.parent, folder.ord,
			); err != nil {
				return err
			}
		}
		for _, item := range items {
			icon := textOrEmpty(item.icon)
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO bookmarks
				   (library_id, title, url, folder, icon, add_date, created_at, updated_at, host)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				libraryID, item.title, item.url, item.folder, nullableText(icon),
				item.addDate, item.createdAt, item.updated, HostOf(item.url),
			); err != nil {
				return err
			}
		}
		return nil
	})
}

func textOrEmpty(value sql.NullString) string {
	if value.Valid {
		return value.String
	}
	return ""
}

// Counts 是初始化后看一眼行数用的摘要，别拿去当业务统计。
type Counts struct {
	Libraries, Folders, Bookmarks, Excluded, Settings int64
}

func (c Counts) String() string {
	return fmt.Sprintf(
		"libraries=%d folders=%d bookmarks=%d excluded=%d settings=%d",
		c.Libraries, c.Folders, c.Bookmarks, c.Excluded, c.Settings,
	)
}

// CountsOf 数一遍各表行数，用于初始化和自检。
func CountsOf(db Conn) (Counts, error) {
	var result Counts
	for _, item := range []struct {
		table string
		into  *int64
	}{
		{"libraries", &result.Libraries},
		{"folders", &result.Folders},
		{"bookmarks", &result.Bookmarks},
		{"excluded_domains", &result.Excluded},
		{"settings", &result.Settings},
	} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + item.table).Scan(item.into); err != nil {
			return Counts{}, err
		}
	}
	return result, nil
}

// nullableText 保住 icon 原本的 NULL 语义：旧库里 icon 为 NULL 的行灌回去还得是 NULL，
// 否则指纹会在「icon 空字符串」和「icon null」之间反复横跳。
func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// ensureOnePrimary 保证有且只有一个主收藏夹，多个或无主时把 id 最小的那个扶正。
func ensureOnePrimary(db *DB) error {
	rows, err := db.Query(`SELECT id, is_primary FROM libraries ORDER BY id`)
	if err != nil {
		return err
	}
	type library struct {
		id        int64
		isPrimary int64
	}
	libraries := []library{}
	for rows.Next() {
		var item library
		if err := rows.Scan(&item.id, &item.isPrimary); err != nil {
			rows.Close()
			return err
		}
		libraries = append(libraries, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(libraries) == 0 {
		return nil
	}
	var primaries []int64
	for _, item := range libraries {
		if item.isPrimary != 0 {
			primaries = append(primaries, item.id)
		}
	}
	if len(primaries) == 1 {
		return nil
	}
	target := libraries[0].id
	if len(primaries) > 0 {
		target = primaries[0]
	}
	return db.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE libraries SET is_primary = 0`); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE libraries SET is_primary = 1 WHERE id = ?`, target)
		return err
	})
}

func seedDefaultExclusions(db Conn, libraryID int64, now int64) error {
	for _, domain := range DefaultExcludedDomains {
		if _, err := db.Exec(
			`INSERT OR IGNORE INTO excluded_domains(library_id, domain, created_at) VALUES(?, ?, ?)`,
			libraryID, domain, now,
		); err != nil {
			return err
		}
	}
	return nil
}

// ensureExclusionsSeeded 只做首装补齐：用户之后手动删掉的排除域名不会被加回来。
func ensureExclusionsSeeded(db *DB) error {
	value, err := GetSetting(db, "exclusions_seeded", "")
	if err != nil {
		return err
	}
	if value == "1" {
		return nil
	}
	rows, err := db.Query(`SELECT id FROM libraries`)
	if err != nil {
		return err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := nowSeconds()
	return db.Tx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := seedDefaultExclusions(tx, id, now); err != nil {
				return err
			}
		}
		return SetSetting(tx, "exclusions_seeded", "1")
	})
}

// EnsureSyncSchema 建同步用表。结构与 sync_engine.SYNC_SCHEMA 一致。
func EnsureSyncSchema(db Conn) error {
	return execScript(db, SyncSchema)
}

// EnsureDeviceID 复刻 secrets.token_hex(16)：32 位小写十六进制，只在缺失时生成。
func EnsureDeviceID(db *DB) (string, error) {
	deviceID, err := GetSetting(db, "sync_device_id", "")
	if err != nil {
		return "", err
	}
	if deviceID != "" {
		return deviceID, nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	deviceID = hex.EncodeToString(buf)
	if err := SetSetting(db, "sync_device_id", deviceID); err != nil {
		return "", err
	}
	return deviceID, nil
}
