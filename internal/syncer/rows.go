package syncer

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Row 只保留指纹需要的三列，等价于 Python 的 (entity, key, hash)。
type Row struct {
	Entity string
	Key    string
	Hash   string
}

// Report 是给人看的结果摘要，字段顺序与 Python 侧工具的输出保持一致。
type Report struct {
	DB          string         `json:"db"`
	Fingerprint string         `json:"fingerprint"`
	Rows        int            `json:"rows"`
	Counts      map[string]int `json:"counts"`
}

func textOrEmpty(value sql.NullString) string {
	if value.Valid {
		return value.String
	}
	return ""
}

// loadPrimaryLibrary 复刻 Python 的 _load_primary_library：优先 is_primary=1，
// 否则退到 id 最小的那条。返回的 map 就是参与哈希的 library 行。
func loadPrimaryLibrary(db *sql.DB) (int64, map[string]any, error) {
	var (
		id                   int64
		name, browser, tags  string
		filename             sql.NullString
		isPrimary, createdAt int64
	)
	query := `SELECT id, name, browser, filename, is_primary, created_at, tags
	            FROM libraries WHERE is_primary = 1 ORDER BY id LIMIT 1`
	err := db.QueryRow(query).Scan(&id, &name, &browser, &filename, &isPrimary, &createdAt, &tags)
	if err == sql.ErrNoRows {
		query = `SELECT id, name, browser, filename, is_primary, created_at, tags
		           FROM libraries ORDER BY id LIMIT 1`
		err = db.QueryRow(query).Scan(&id, &name, &browser, &filename, &isPrimary, &createdAt, &tags)
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{
		"name":       name,
		"browser":    browser,
		"filename":   textOrEmpty(filename),
		"is_primary": isPrimary,
		"created_at": createdAt,
		"tags":       tags,
	}
	return id, data, nil
}

// Collect 采集参与同步的全部行。
//
// 注意「先读完游标再算哈希」：连接池不是无限大的，边遍历游标边发新查询会在池
// 耗尽时自锁（实测过一次，请求挂到超时但进程一声不吭）。
func Collect(db *sql.DB) ([]Row, map[string]int, error) {
	libraryID, libraryData, err := loadPrimaryLibrary(db)
	if err != nil {
		return nil, nil, err
	}

	rows := []Row{}
	counts := map[string]int{}
	add := func(entity, key string, data any) error {
		hash, err := Hash(data)
		if err != nil {
			return err
		}
		rows = append(rows, Row{Entity: entity, Key: key, Hash: hash})
		counts[entity]++
		return nil
	}

	if err := add("library", "primary", libraryData); err != nil {
		return nil, nil, err
	}

	folderRows, err := db.Query(
		`SELECT path, name, parent, ord FROM folders WHERE library_id = ? ORDER BY path`,
		libraryID,
	)
	if err != nil {
		return nil, nil, err
	}
	type folderItem struct {
		path, name, parent string
		ord                int64
	}
	folders := []folderItem{}
	for folderRows.Next() {
		var item folderItem
		if err := folderRows.Scan(&item.path, &item.name, &item.parent, &item.ord); err != nil {
			folderRows.Close()
			return nil, nil, err
		}
		folders = append(folders, item)
	}
	folderRows.Close()
	if err := folderRows.Err(); err != nil {
		return nil, nil, err
	}
	for _, item := range folders {
		data := map[string]any{
			"path": item.path, "name": item.name, "parent": item.parent, "ord": item.ord,
		}
		if err := add("folder", item.path, data); err != nil {
			return nil, nil, err
		}
	}

	bookmarkRows, err := db.Query(
		`SELECT title, url, folder, icon, add_date, created_at, updated_at,
		        tags, host, net_status, net_error, domain_status, domain_error,
		        net_checked, note
		   FROM bookmarks WHERE library_id = ? ORDER BY id`,
		libraryID,
	)
	if err != nil {
		return nil, nil, err
	}
	type bookmarkItem struct {
		title, url, folder, tags, host, netError, domainError, note string
		icon                                                        string
		addDate, createdAt, updatedAt, netChecked                   int64
		netStatus, domainStatus                                     int64
	}
	bookmarks := []bookmarkItem{}
	for bookmarkRows.Next() {
		var (
			item                          bookmarkItem
			icon                          sql.NullString
			netStatus, domainStatus       sql.NullInt64
			addDate, createdAt, updatedAt sql.NullInt64
			netChecked                    sql.NullInt64
		)
		if err := bookmarkRows.Scan(
			&item.title, &item.url, &item.folder, &icon, &addDate, &createdAt, &updatedAt,
			&item.tags, &item.host, &netStatus, &item.netError, &domainStatus, &item.domainError,
			&netChecked, &item.note,
		); err != nil {
			bookmarkRows.Close()
			return nil, nil, err
		}
		// icon 属于 BOOKMARK_TEXT_FIELDS，NULL 在同步侧被归一成空字符串，
		// 但接口输出是 null——两处语义不同，这里跟同步侧走。
		item.icon = textOrEmpty(icon)
		item.netStatus = netStatus.Int64
		item.domainStatus = domainStatus.Int64
		item.addDate = addDate.Int64
		item.createdAt = createdAt.Int64
		item.updatedAt = updatedAt.Int64
		item.netChecked = netChecked.Int64
		bookmarks = append(bookmarks, item)
	}
	bookmarkRows.Close()
	if err := bookmarkRows.Err(); err != nil {
		return nil, nil, err
	}
	for _, item := range bookmarks {
		data := map[string]any{
			"title":         item.title,
			"url":           item.url,
			"folder":        item.folder,
			"icon":          item.icon,
			"add_date":      item.addDate,
			"created_at":    item.createdAt,
			"updated_at":    item.updatedAt,
			"tags":          item.tags,
			"host":          item.host,
			"net_status":    item.netStatus,
			"net_error":     item.netError,
			"domain_status": item.domainStatus,
			"domain_error":  item.domainError,
			"net_checked":   item.netChecked,
			"note":          item.note,
		}
		key, err := Canonical([]string{item.url, item.folder})
		if err != nil {
			return nil, nil, err
		}
		if err := add("bookmark", key, data); err != nil {
			return nil, nil, err
		}
	}

	excludedRows, err := db.Query(
		`SELECT domain, created_at FROM excluded_domains WHERE library_id = ? ORDER BY domain`,
		libraryID,
	)
	if err != nil {
		return nil, nil, err
	}
	type excludedItem struct {
		domain    string
		createdAt int64
	}
	excluded := []excludedItem{}
	for excludedRows.Next() {
		var item excludedItem
		var createdAt sql.NullInt64
		if err := excludedRows.Scan(&item.domain, &createdAt); err != nil {
			excludedRows.Close()
			return nil, nil, err
		}
		item.createdAt = createdAt.Int64
		excluded = append(excluded, item)
	}
	excludedRows.Close()
	if err := excludedRows.Err(); err != nil {
		return nil, nil, err
	}
	for _, item := range excluded {
		data := map[string]any{"domain": item.domain, "created_at": item.createdAt}
		if err := add("excluded", item.domain, data); err != nil {
			return nil, nil, err
		}
	}

	return rows, counts, nil
}

// Lines 输出 "entity|key|hash" 的排序清单，用于两侧逐行对拍。
func Lines(db *sql.DB) ([]string, error) {
	rows, _, err := Collect(db)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.Entity+"|"+row.Key+"|"+row.Hash)
	}
	sort.Strings(lines)
	return lines, nil
}

// Fingerprint 定义与 Python 侧完全一致：排序后的行用换行连接，取 SHA-256 前 16 位。
func Fingerprint(db *sql.DB, dbPath string) (Report, error) {
	rows, counts, err := Collect(db)
	if err != nil {
		return Report{}, err
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.Entity+"|"+row.Key+"|"+row.Hash)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return Report{
		DB:          dbPath,
		Fingerprint: hex.EncodeToString(sum[:])[:16],
		Rows:        len(lines),
		Counts:      counts,
	}, nil
}

// FormatReport 手写小 JSON，避免指纹输出本身又踩到 encoding/json 的转义差异。
func FormatReport(report Report) string {
	keys := make([]string, 0, len(report.Counts))
	for key := range report.Counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%q:%d", key, report.Counts[key]))
	}
	return fmt.Sprintf(
		`{"counts":{%s},"db":%q,"fingerprint":%q,"rows":%d}`,
		strings.Join(parts, ","), report.DB, report.Fingerprint, report.Rows,
	)
}
