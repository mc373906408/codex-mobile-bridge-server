"""Generate the static personal journal, with only operator-supplied filing numbers."""

from __future__ import annotations

import argparse
import html
import json
from pathlib import Path
import re
import shutil


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "site" / "personal-log"
REGIONS = "京津冀晋蒙辽吉黑沪苏浙皖闽赣鲁豫鄂湘粤桂琼渝川贵云藏陕甘青宁新"
ICP_PATTERN = re.compile(rf"[{REGIONS}]ICP备[0-9]{{8,12}}号(?:-[1-9][0-9]*)?")
SECURITY_PATTERN = re.compile(rf"[{REGIONS}]公网安备([0-9]{{14}})号")
START, END = "<!-- filing-links:start -->", "<!-- filing-links:end -->"


def build_site(
    output: Path,
    *,
    icp_number: str = "",
    public_security_number: str = "",
    public_security_badge: Path | None = None,
    production: bool = False,
) -> Path:
    icp_number = "".join(icp_number.split())
    public_security_number = "".join(public_security_number.split())
    if production and not icp_number:
        raise ValueError("生产副本必须填写已经取得的真实 ICP 备案编号")
    if icp_number and not ICP_PATTERN.fullmatch(icp_number):
        raise ValueError("ICP 编号格式应为省份简称、ICP备、数字、号及可选网站序号")
    security_match = SECURITY_PATTERN.fullmatch(public_security_number)
    if public_security_number and not security_match:
        raise ValueError("公安联网备案编号应为省份简称、公安备案文字及十四位数字")
    if bool(public_security_number) != (public_security_badge is not None):
        raise ValueError("公安联网备案编号和备案系统提供的图标须一起提供")
    badge = None
    if public_security_badge is not None:
        badge = public_security_badge.resolve(strict=True)
        if not badge.is_file() or badge.suffix.lower() not in {".png", ".jpg", ".svg"}:
            raise ValueError("公安备案图标须为备案系统提供的 PNG、JPG 或 SVG 文件")

    output = output.resolve()
    if output == SOURCE or output.is_relative_to(SOURCE):
        raise ValueError("输出目录不能覆盖页面源码")
    document = (SOURCE / "index.html").read_text(encoding="utf-8")
    if document.count(START) != 1 or document.count(END) != 1:
        raise ValueError("页面中必须有且仅有一组备案页脚标记")
    links = []
    if icp_number:
        links.append(
            '<a href="https://beian.miit.gov.cn/" target="_blank" '
            f'rel="noopener noreferrer">{html.escape(icp_number)}</a>'
        )
    if security_match and badge:
        badge_name = "public-security-badge" + badge.suffix.lower()
        links.append(
            '<a class="public-security-link" '
            'href="https://beian.mps.gov.cn/#/query/webSearch?code='
            + security_match.group(1)
            + '" target="_blank" rel="noopener noreferrer">'
            + f'<img src="/{badge_name}" alt="公安备案图标">'
            + html.escape(public_security_number)
            + "</a>"
        )
    before, remainder = document.split(START, 1)
    _, after = remainder.split(END, 1)
    document = before + START + "\n        " + "\n        ".join(links) + "\n        " + END + after

    output.mkdir(parents=True, exist_ok=False)
    (output / "index.html").write_text(document, encoding="utf-8")
    for name in ("style.css", "favicon.svg"):
        shutil.copyfile(SOURCE / name, output / name)
    if badge:
        shutil.copyfile(badge, output / badge_name)
    return output


def main() -> None:
    parser = argparse.ArgumentParser(description="生成个人开发日志的独立静态副本")
    parser.add_argument("--output", type=Path, required=True, help="新的输出目录；拒绝覆盖已有目录")
    parser.add_argument("--icp-number", default="", help="实际取得的 ICP 备案编号，不填则生成本地预览")
    parser.add_argument("--public-security-number", default="", help="实际取得的公安联网备案编号")
    parser.add_argument("--public-security-badge", type=Path, help="公安备案系统提供的本地图标文件")
    parser.add_argument("--production", action="store_true", help="要求提供 ICP 编号；不会验证编号是否已获批准")
    args = parser.parse_args()
    try:
        output = build_site(
            args.output,
            icp_number=args.icp_number,
            public_security_number=args.public_security_number,
            public_security_badge=args.public_security_badge,
            production=args.production,
        )
    except (ValueError, OSError) as exc:
        parser.exit(1, f"生成失败：{exc}\n")
    print(json.dumps({"output": str(output), "icp_number": args.icp_number, "production": args.production}, ensure_ascii=False))


if __name__ == "__main__":
    main()
