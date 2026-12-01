"""阶段 1 验收用的小工具：导出库的「结构快照」（表、列、索引、设置键）。

用来回答一个问题：Go 版跑完初始化之后，Python 版看到的表结构有没有变。
"""
import json
import sqlite3
import sys


def snapshot(path):
    con = sqlite3.connect(path)
    tables = [r[0] for r in con.execute(
        "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")]
    cols = {}
    for table in tables:
        cols[table] = [r[1] for r in con.execute(f"PRAGMA table_info({table})")]
    indexes = [r[0] for r in con.execute(
        "SELECT name FROM sqlite_master WHERE type='index' AND name NOT LIKE 'sqlite_%' ORDER BY name")]
    settings = {k: v for k, v in con.execute("SELECT key, value FROM settings")}
    counts = {
        "bookmarks": con.execute("SELECT COUNT(*) FROM bookmarks").fetchone()[0],
        "folders": con.execute("SELECT COUNT(*) FROM folders").fetchone()[0],
        "libraries": con.execute("SELECT COUNT(*) FROM libraries").fetchone()[0],
        "excluded": con.execute("SELECT COUNT(*) FROM excluded_domains").fetchone()[0],
    }
    con.close()
    return {
        "tables": tables,
        "cols": cols,
        "indexes": indexes,
        "setting_keys": sorted(settings),
        "counts": counts,
    }


if __name__ == "__main__":
    print(json.dumps(snapshot(sys.argv[1]), ensure_ascii=False, indent=2, sort_keys=True))
