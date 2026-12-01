// Package store 负责 LikeBox 的 SQLite 存储层：连接、建表、增量改表、设置读写。
//
// 迁移纪律：这里只做 Python 版的等价实现，不顺手优化、不加索引、不改 journal
// mode。判据是「两个版本对同一份库跑完初始化，指纹与列结构都不变」。
package store

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动，交叉编译到 Termux 不需要 C 工具链
)

// DB 包一层是为了把路径带上，日志和诊断时不用再猜。
type DB struct {
	*sql.DB
	Path string
}

// Conn 是 *sql.DB / *sql.Tx / *DB 的公共子集，让同一段 SQL 既能在连接上跑，
// 也能在事务里跑，不用到处写两份。
type Conn interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func nowSeconds() int64 { return time.Now().Unix() }

// Open 打开数据库。
//
// timeout=15 对应 Python 的 busy_timeout；这个必须有，否则备份线程或同步 worker
// 正在写的时候，读写会直接拿到 SQLITE_BUSY。journal mode 保持原样，不动。
func Open(path string, readonly bool) (*DB, error) {
	db, err := sql.Open("sqlite", dsn(path, readonly))
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	db.SetMaxOpenConns(4)
	// 读到游标时不能复用连接池的语义，这里显式提醒：遍历期间不要再发查询。
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}
	return &DB{DB: db, Path: path}, nil
}

func dsn(path string, readonly bool) string {
	// modernc 的 DSN 以第一个 ? 分割查询参数，Windows 反斜杠路径可以直接用。
	dsn := path + "?_pragma=busy_timeout(15000)"
	if readonly {
		dsn += "&_pragma=query_only(1)"
	}
	return dsn
}

// Tx 包一个显式事务。
//
// Python 的 sqlite3 是隐式事务 + with 块自动提交/回滚；database/sql 是自动提交，
// 所以每个写路径都必须显式 Begin/Commit，出错 Rollback。这个帮助函数就是为了
// 让「忘了包事务」这件事不那么容易发生。
func (d *DB) Tx(fn func(tx *sql.Tx) error) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
