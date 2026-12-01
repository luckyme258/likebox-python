"""一次性迁移工具：用隔离副本启动 Python 参考服务。

隔离原因：app.py 在导入时就会 init_db、启动备份线程，直接对真实库运行会
产生额外写入。这里把 app.py 及其依赖复制到 data/migrate-baseline/app-copy，
数据同样用副本，所以参考服务的任何副作用都落在副本里。
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
COPY_DIR = ROOT / "data" / "migrate-baseline" / "app-copy"


def main() -> int:
    parser = argparse.ArgumentParser(description="启动 Python 参考服务（隔离副本）")
    parser.add_argument("--port", type=int, default=8182)
    parser.add_argument("--host", default="127.0.0.1")
    args = parser.parse_args()

    if not COPY_DIR.exists():
        print(f"缺少隔离副本：{COPY_DIR}", file=sys.stderr)
        return 1

    sys.path.insert(0, str(COPY_DIR))
    import app  # noqa: E402

    from waitress import serve

    print(f"[reference] db={app.DB_PATH}", flush=True)
    serve(app.app, host=args.host, port=args.port, threads=4, ident="LikeBox")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
