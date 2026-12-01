"""一次性迁移工具：采集参考端口的接口响应，存成基线样本。"""

from __future__ import annotations

import argparse
import json
import urllib.request
from pathlib import Path


def fetch(port: int, path: str, out_dir: Path, name: str) -> dict:
    url = f"http://127.0.0.1:{port}{path}"
    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            status = resp.status
            ctype = resp.headers.get("Content-Type", "")
            body = resp.read()
    except urllib.error.HTTPError as exc:  # 4xx/5xx 也要留档
        status = exc.code
        ctype = exc.headers.get("Content-Type", "") if exc.headers else ""
        body = exc.read()

    out_dir.mkdir(parents=True, exist_ok=True)
    (out_dir / f"{name}.json").write_text(
        body.decode("utf-8", errors="replace"), encoding="utf-8"
    )
    meta = {"path": path, "status": status, "content_type": ctype, "bytes": len(body)}
    print(json.dumps(meta, ensure_ascii=False))
    return meta


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, default=8182)
    parser.add_argument("--out", default="")
    parser.add_argument("--paths", nargs="*", default=["/api/libraries"])
    args = parser.parse_args()

    root = Path(__file__).resolve().parent.parent
    out_dir = Path(args.out) if args.out else root / "data" / "migrate-baseline" / "python"
    for path in args.paths:
        name = path.strip("/").replace("/", "-") or "root"
        fetch(args.port, path, out_dir, name)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
