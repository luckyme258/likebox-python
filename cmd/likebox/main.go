// Command likebox 是 LikeBox 的 Go 版入口。
//
// 阶段 1 只做到存储层：初始化、自检、指纹、设置读写。HTTP 服务在阶段 2 接进来，
// 桌面壳在阶段 5，同步 worker 在阶段 4。这里刻意保持「一个二进制、几种模式」，
// 方便和 Python 版对拍。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"likebox/internal/store"
	"likebox/internal/syncer"
)

func main() {
	var (
		dbPath = flag.String("db", "", "数据库路径（默认 <exe 目录>/data/bookmarks.db）")
		mode   = flag.String("mode", "check", "模式：init | check | fingerprint | lines | columns | get | set")
		key    = flag.String("key", "", "get/set 用的设置键")
		value  = flag.String("value", "", "set 用的设置值")
	)
	flag.Parse()

	path := *dbPath
	if path == "" {
		path = defaultDBPath()
	}
	if err := run(*mode, path, *key, *value); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(mode, path, key, value string) error {
	switch mode {
	case "init":
		// init 必须允许「库还不存在」：首装时没有文件，Python 版是 connect 时自动建。
		return withDatabase(path, true, func(db *store.DB) error {
			if err := store.Init(db); err != nil {
				return err
			}
			summary, err := store.CountsOf(db)
			if err != nil {
				return err
			}
			fmt.Printf("init 完成 %s\n", summary)
			// 空库里没有 library 行，指纹无从算起，跳过而不是报错。
			if summary.Libraries == 0 {
				return nil
			}
			report, err := syncer.Fingerprint(db.DB, db.Path)
			if err != nil {
				return err
			}
			fmt.Println(syncer.FormatReport(report))
			return nil
		})
	case "set":
		return withWritable(path, func(db *store.DB) error {
			if key == "" {
				return fmt.Errorf("-key 不能为空")
			}
			return store.SetSetting(db, key, value)
		})
	case "get":
		return withReadOnly(path, func(db *store.DB) error {
			if key == "" {
				return fmt.Errorf("-key 不能为空")
			}
			result, err := store.GetSetting(db, key, "")
			if err != nil {
				return err
			}
			fmt.Println(result)
			return nil
		})
	case "check":
		return withReadOnly(path, func(db *store.DB) error {
			report, err := syncer.Fingerprint(db.DB, db.Path)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetEscapeHTML(false)
			return encoder.Encode(report)
		})
	case "fingerprint":
		return withReadOnly(path, func(db *store.DB) error {
			report, err := syncer.Fingerprint(db.DB, db.Path)
			if err != nil {
				return err
			}
			fmt.Println(syncer.FormatReport(report))
			return nil
		})
	case "lines":
		return withReadOnly(path, func(db *store.DB) error {
			lines, err := syncer.Lines(db.DB)
			if err != nil {
				return err
			}
			for _, line := range lines {
				fmt.Println(line)
			}
			return nil
		})
	case "columns":
		return withReadOnly(path, func(db *store.DB) error {
			return printColumns(db)
		})
	default:
		return fmt.Errorf("未知模式 %q", mode)
	}
}

func withWritable(path string, fn func(*store.DB) error) error {
	return withDatabase(path, false, fn)
}

func withReadOnly(path string, fn func(*store.DB) error) error {
	db, err := openDatabase(path, true, false)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

// withDatabase 统一三件事：是否只读、是否允许文件不存在、父目录要不要先建。
// 之前把 allowCreate 直接映射成 readonly 的反面，导致 set 模式带着 query_only
// 打开，写入报 "attempt to write a readonly database" —— 这类开关写成布尔取反
// 最容易翻，所以这里显式列参数。
func withDatabase(path string, allowCreate bool, fn func(*store.DB) error) error {
	if allowCreate {
		if dir := filepath.Dir(path); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
	}
	db, err := openDatabase(path, false, allowCreate)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

func openDatabase(path string, readonly bool, allowCreate bool) (*store.DB, error) {
	if !allowCreate {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("数据库不存在: %s: %w", path, err)
		}
	}
	return store.Open(path, readonly)
}

func printColumns(db *store.DB) error {
	tables := []string{"libraries", "folders", "bookmarks", "bookmark_opens", "excluded_domains", "settings", "sync_state", "sync_tombstones"}
	for _, table := range tables {
		rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
		if err != nil {
			return err
		}
		names := []string{}
		for rows.Next() {
			var (
				cid, notNull, pk int64
				name, typ        string
				dflt             any
			)
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				return err
			}
			names = append(names, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		sort.Strings(names)
		fmt.Printf("%s: %v\n", table, names)
	}
	return nil
}

// defaultDBPath 用可执行文件所在目录定位 data/，而不是当前工作目录。
// Python 版是按 exe 目录找的，双击启动时 cwd 往往是别的地方，这点必须对齐。
func defaultDBPath() string {
	exe, err := os.Executable()
	if err != nil {
		return filepath.Join("data", "bookmarks.db")
	}
	return filepath.Join(filepath.Dir(exe), "data", "bookmarks.db")
}
