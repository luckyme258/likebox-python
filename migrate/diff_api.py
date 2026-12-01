"""一次性迁移工具：严格比对两个 JSON 响应。

规则：
- 键顺序无关
- 类型必须一致（bool 不能等于 int，int 不能等于 float）
- 数组元素逐个对比，长度必须一致
- null 与空数组、空字符串视为不同
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

MAX_REPORTS = 30


def type_name(value) -> str:
    if value is None:
        return "null"
    if isinstance(value, bool):
        return "bool"
    if isinstance(value, int):
        return "int"
    if isinstance(value, float):
        return "float"
    if isinstance(value, str):
        return "str"
    if isinstance(value, list):
        return "list"
    if isinstance(value, dict):
        return "dict"
    return type(value).__name__


def compare(left, right, path: str, diffs: list[str]) -> None:
    if len(diffs) >= MAX_REPORTS:
        return
    lt, rt = type_name(left), type_name(right)
    if lt != rt:
        diffs.append(f"{path}: 类型不同 python={lt} go={rt} | {left!r} vs {right!r}")
        return
    if lt == "dict":
        extra_left = sorted(set(left) - set(right))
        extra_right = sorted(set(right) - set(left))
        if extra_left:
            diffs.append(f"{path}: python 独有键 {extra_left}")
        if extra_right:
            diffs.append(f"{path}: go 独有键 {extra_right}")
        for key in sorted(set(left) & set(right)):
            compare(left[key], right[key], f"{path}.{key}", diffs)
        return
    if lt == "list":
        if len(left) != len(right):
            diffs.append(f"{path}: 长度不同 python={len(left)} go={len(right)}")
            return
        for index, (a, b) in enumerate(zip(left, right)):
            compare(a, b, f"{path}[{index}]", diffs)
        return
    if left != right:
        diffs.append(f"{path}: 值不同 python={left!r} go={right!r}")


def load(path: Path):
    text = path.read_text(encoding="utf-8")
    return json.loads(text)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--python", required=True)
    parser.add_argument("--go", required=True)
    args = parser.parse_args()

    left = load(Path(args.python))
    right = load(Path(args.go))
    diffs: list[str] = []
    compare(left, right, "$", diffs)
    if diffs:
        print(f"DIFF {len(diffs)} (最多显示 {MAX_REPORTS})")
        for line in diffs:
            print("  " + line)
        return 1
    print("OK 两侧 JSON 完全一致")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
