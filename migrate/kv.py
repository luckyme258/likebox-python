"""设置项读写探针，用来验证 Go 版与 Python 版写同一份库时的互通。

用法：python migrate/kv.py <db> get|set|del <key> [value]
"""
import sqlite3
import sys


def main():
    if len(sys.argv) < 4:
        print("用法: kv.py <db> get|set|del <key> [value]")
        return 1
    path, op, key = sys.argv[1], sys.argv[2], sys.argv[3]
    value = sys.argv[4] if len(sys.argv) > 4 else ""
    con = sqlite3.connect(path)
    if op == "get":
        row = con.execute("SELECT value FROM settings WHERE key = ?", (key,)).fetchone()
        print("<missing>" if row is None else row[0])
    elif op == "set":
        con.execute("INSERT OR REPLACE INTO settings(key, value) VALUES(?, ?)", (key, value))
        con.commit()
        print("ok")
    elif op == "del":
        con.execute("DELETE FROM settings WHERE key = ?", (key,))
        con.commit()
        print("ok")
    else:
        print("未知操作", op)
        return 1
    con.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
