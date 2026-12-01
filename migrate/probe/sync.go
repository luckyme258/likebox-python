package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// syncRow 只保留指纹需要三列，等价于 Python 的 (entity, key, hash)。
type syncRow struct {
	entity string
	key    string
	hash   string
}

func textOrEmpty(value sql.NullString) string {
	if value.Valid {
		return value.String
	}
	return ""
}

func loadPrimaryLibrary(db *sql.DB) (id int64, data map[string]any, err error) {
	var (
		name      string
		browser   string
		filename  sql.NullString
		isPrimary int64
		createdAt int64
		tags      string
	)
	err = db.QueryRow(
		`SELECT id, name, browser, filename, is_primary, created_at, tags
		   FROM libraries WHERE is_primary = 1 ORDER BY id LIMIT 1`,
	).Scan(&id, &name, &browser, &filename, &isPrimary, &createdAt, &tags)
	if err == sql.ErrNoRows {
		err = db.QueryRow(
			`SELECT id, name, browser, filename, is_primary, created_at, tags
			   FROM libraries ORDER BY id LIMIT 1`,
		).Scan(&id, &name, &browser, &filename, &isPrimary, &createdAt, &tags)
	}
	if err != nil {
		return 0, nil, err
	}
	data = map[string]any{
		"name":       name,
		"browser":    browser,
		"filename":   textOrEmpty(filename),
		"is_primary": isPrimary,
		"created_at": createdAt,
		"tags":       tags,
	}
	return id, data, nil
}

func collectLines(db *sql.DB) ([]syncRow, map[string]int, error) {
	libraryID, libraryData, err := loadPrimaryLibrary(db)
	if err != nil {
		return nil, nil, err
	}

	rows := []syncRow{}
	counts := map[string]int{}

	add := func(entity, key string, data any) error {
		hash, err := jsonHash(data)
		if err != nil {
			return err
		}
		rows = append(rows, syncRow{entity: entity, key: key, hash: hash})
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
	for folderRows.Next() {
		var path, name, parent string
		var ord int64
		if err := folderRows.Scan(&path, &name, &parent, &ord); err != nil {
			folderRows.Close()
			return nil, nil, err
		}
		data := map[string]any{
			"path": path, "name": name, "parent": parent, "ord": ord,
		}
		if err := add("folder", path, data); err != nil {
			folderRows.Close()
			return nil, nil, err
		}
	}
	folderRows.Close()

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
	for bookmarkRows.Next() {
		var (
			title, url, folder, tags, host, netError, domainError, note string
			icon                                                        sql.NullString
			netStatus, domainStatus                                     sql.NullInt64
			addDate, createdAt, updatedAt, netChecked                   sql.NullInt64
		)
		if err := bookmarkRows.Scan(
			&title, &url, &folder, &icon, &addDate, &createdAt, &updatedAt,
			&tags, &host, &netStatus, &netError, &domainStatus, &domainError,
			&netChecked, &note,
		); err != nil {
			bookmarkRows.Close()
			return nil, nil, err
		}
		data := map[string]any{
			"title":         title,
			"url":           url,
			"folder":        folder,
			"icon":          textOrEmpty(icon),
			"add_date":      addDate.Int64,
			"created_at":    createdAt.Int64,
			"updated_at":    updatedAt.Int64,
			"tags":          tags,
			"host":          host,
			"net_status":    netStatus.Int64,
			"net_error":     netError,
			"domain_status": domainStatus.Int64,
			"domain_error":  domainError,
			"net_checked":   netChecked.Int64,
			"note":          note,
		}
		key, err := canonical([]string{url, folder})
		if err != nil {
			bookmarkRows.Close()
			return nil, nil, err
		}
		if err := add("bookmark", key, data); err != nil {
			bookmarkRows.Close()
			return nil, nil, err
		}
	}
	bookmarkRows.Close()

	excludedRows, err := db.Query(
		`SELECT domain, created_at FROM excluded_domains WHERE library_id = ? ORDER BY domain`,
		libraryID,
	)
	if err != nil {
		return nil, nil, err
	}
	for excludedRows.Next() {
		var domain string
		var createdAt sql.NullInt64
		if err := excludedRows.Scan(&domain, &createdAt); err != nil {
			excludedRows.Close()
			return nil, nil, err
		}
		data := map[string]any{"domain": domain, "created_at": createdAt.Int64}
		if err := add("excluded", domain, data); err != nil {
			excludedRows.Close()
			return nil, nil, err
		}
	}
	excludedRows.Close()

	return rows, counts, nil
}

func fingerprint(db *sql.DB, dbPath string) (string, error) {
	rows, counts, err := collectLines(db)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.entity+"|"+row.key+"|"+row.hash)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	fp := hex.EncodeToString(sum[:])[:16]
	return fmt.Sprintf(
		`{"counts":%s,"db":%q,"fingerprint":%q,"rows":%d}`,
		countsJSON(counts), dbPath, fp, len(lines),
	), nil
}

func countsJSON(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%q:%d", key, counts[key]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}
