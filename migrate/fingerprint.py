"""一次性迁移工具：在 Python 侧计算同步指纹。

指纹定义（两端必须一致）：
    lines = sorted("entity|key|hash")
    fingerprint = sha256("\n".join(lines))[:16]

直接用 sync_engine._collect_rows，保证算出来的是"同步真正看到的那批行"，
不是另写一份逻辑。
"""

from __future__ import annotations

import argparse
import hashlib
import json
import sqlite3
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

import sync_engine  # noqa: E402


def collect(db_path: Path) -> tuple[list[str], dict[str, int]]:
    con = sqlite3.connect(str(db_path), timeout=15)
    con.row_factory = sqlite3.Row
    try:
        rows = sync_engine._collect_rows(con)
    finally:
        con.close()

    lines = sorted(f'{row["entity"]}|{row["key"]}|{row["hash"]}' for row in rows)
    counts: dict[str, int] = {}
    for row in rows:
        counts[row["entity"]] = counts.get(row["entity"], 0) + 1
    return lines, counts


def main() -> int:
    parser = argparse.ArgumentParser(description="计算 LikeBox 同步指纹")
    parser.add_argument("--db", default=str(ROOT / "data" / "bookmarks.db"))
    parser.add_argument("--out", default="", help="结果 JSON 输出路径")
    args = parser.parse_args()

    db_path = Path(args.db)
    lines, counts = collect(db_path)
    fingerprint = hashlib.sha256("\n".join(lines).encode("utf-8")).hexdigest()[:16]
    payload = {
        "db": str(db_path),
        "rows": len(lines),
        "counts": counts,
        "fingerprint": fingerprint,
    }
    print(json.dumps(payload, ensure_ascii=False, sort_keys=True))

    if args.out:
        out = Path(args.out)
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(
            json.dumps(payload, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
            encoding="utf-8",
        )
        out.with_name(out.stem + "-lines.txt").write_text(
            "\n".join(lines) + "\n", encoding="utf-8"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
