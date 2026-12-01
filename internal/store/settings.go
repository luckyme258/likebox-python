package store

import (
	"database/sql"
	"errors"
)

// querier 让读设置的函数既能吃 *DB、也能吃 *sql.Tx。
type querier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// GetSetting 读一条设置，缺失时返回 fallback。
//
// 「查不到」必须用 ErrNoRows 判，不能拿空串当缺失——settings.value 是
// NOT NULL DEFAULT ”，空串是合法值（例如用户把同步 token 清空）。
func GetSetting(db querier, key, fallback string) (string, error) {
	var value string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return fallback, err
	}
	return value, nil
}

// SetSetting 写一条设置，等价于 Python 的 INSERT OR REPLACE。
func SetSetting(db Conn, key, value string) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO settings(key, value) VALUES(?, ?)`, key, value)
	return err
}
