// 一次性迁移探针：只做三件事
//  1. 用同一份 SQLite 副本复刻 /api/libraries
//  2. 复刻 sync_engine 的 canonical JSON 哈希与同步指纹
//  3. 提供 serve 模式，便于和 Python 参考端做 HTTP 级 diff
//
// 这个目录是脚手架，不是正式移植代码；阶段 1 会把它拆进内部包。
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func main() {
	dbPath := flag.String("db", "", "SQLite 数据库路径")
	addr := flag.String("addr", "127.0.0.1:8183", "serve 模式监听地址")
	mode := flag.String("mode", "serve", "serve | libraries | fingerprint | lines")
	readonly := flag.Bool("readonly", true, "以 query_only 方式打开数据库")
	flag.Parse()

	if *dbPath == "" {
		die("必须指定 -db")
	}
	abs, err := filepath.Abs(*dbPath)
	if err != nil {
		die("解析路径失败: %v", err)
	}
	if _, err := os.Stat(abs); err != nil {
		die("数据库不存在: %s", abs)
	}

	db, err := sql.Open("sqlite", dsn(abs, *readonly))
	if err != nil {
		die("打开数据库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		die("连接数据库失败: %v", err)
	}

	switch *mode {
	case "serve":
		serve(db, *addr)
	case "libraries":
		out, err := librariesJSON(db)
		if err != nil {
			die("%v", err)
		}
		fmt.Println(out)
	case "fingerprint":
		fp, err := fingerprint(db, abs)
		if err != nil {
			die("%v", err)
		}
		fmt.Println(fp)
	case "lines":
		rows, _, err := collectLines(db)
		if err != nil {
			die("%v", err)
		}
		for _, row := range rows {
			fmt.Println(row.entity + "|" + row.key + "|" + row.hash)
		}
	default:
		die("未知模式: %s", *mode)
	}
}

func dsn(path string, readonly bool) string {
	dsn := path + "?_pragma=busy_timeout(15000)"
	if readonly {
		dsn += "&_pragma=query_only(1)"
	}
	return dsn
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
