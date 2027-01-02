#!/usr/bin/env python3
"""远程域名改写表（`config/domain_rewrites.json`）的加解密与维护工具。

与 `source_mirrors_crypto.py` 同口径，AES-256-GCM 加密信封：

    {"version": 2, "algorithm": "aes-256-gcm", "data": "<base64(nonce + ciphertext)>"}

解密后的明文 JSON 为域名覆盖数组模型（无 from）：

    {"version": 2, "revision": 202701020955, "ttlSeconds": 3600,
     "sources": {"taohua": {"play": ["tjm3u8.cc"], "cover": ["thjpg27.cyou"]}}}

密钥派生与 Go 侧 `native/core/provider_domain_rewrites.go` 的
`domainRewriteSecret` 一致：`sha256("zhenguojianTV/domain-rewrites/v2")`，
AES-256-GCM，nonce 12 字节前置（确定性 nonce = sha256(明文)[:12]）。

**加密不是安全边界**：密钥随安装包分发，作用是让只认 `version: 1` 明文
的旧版客户端无法再解析远程改写表（自动退回内置规则），必须升级才能拿到
最新域名切换。

用法：

    python3 scripts/domain_rewrites_crypto.py decrypt
    python3 scripts/domain_rewrites_crypto.py encrypt plain.json
    python3 scripts/domain_rewrites_crypto.py encrypt plain.json --revision 202612291500
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import sys
import time
from pathlib import Path

import source_mirrors_crypto as mirrors

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_PATH = ROOT / "config" / "domain_rewrites.json"

SECRET = "zhenguojianTV/domain-rewrites/v2"
ALGORITHM = mirrors.ALGORITHM
VERSION = mirrors.VERSION
NONCE_SIZE = mirrors.NONCE_SIZE

KEY = mirrors.derive_key(SECRET)


def encrypt_document(document: dict) -> dict:
    """把明文改写文档封装成加密信封。"""
    plain = json.dumps(document, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    blob = mirrors.encrypt(plain, KEY)
    return {
        "version": VERSION,
        "algorithm": ALGORITHM,
        "data": base64.b64encode(blob).decode("ascii"),
    }


def decrypt_document(envelope: dict) -> dict:
    """校验信封并解出明文文档；旧版 version=1 明文直接拒绝。"""
    if not isinstance(envelope, dict):
        raise ValueError("远程改写配置不是 JSON 对象")
    if envelope.get("version") != VERSION or envelope.get("algorithm") != ALGORITHM:
        raise ValueError("远程改写配置版本不受支持（需要 version=2 的加密文档）")
    data = envelope.get("data")
    if not isinstance(data, str) or not data:
        raise ValueError("远程改写配置缺少密文")
    try:
        blob = base64.b64decode(data, validate=True)
    except Exception as error:  # noqa: BLE001
        raise ValueError("远程改写配置密文不是合法 base64") from error
    plain = mirrors.decrypt(blob, KEY)
    document = json.loads(plain.decode("utf-8"))
    if not isinstance(document, dict) or not (
        isinstance(document.get("sources"), dict)
        or isinstance(document.get("rules"), list)
    ):
        raise ValueError("远程改写配置明文结构无效")
    return document


def load_document(path: Path | str = DEFAULT_PATH) -> dict:
    """读取并解密配置文件，返回明文文档。"""
    envelope = json.loads(Path(path).read_text(encoding="utf-8"))
    return decrypt_document(envelope)


def load_sources(path: Path | str = DEFAULT_PATH) -> dict:
    """读取并解密配置文件，只返回 sources 覆盖数组。"""
    return load_document(path).get("sources", {})


def _read_existing_revision(path: Path) -> int:
    if not path.is_file():
        return 0
    try:
        return int(load_document(path).get("revision") or 0)
    except Exception:  # noqa: BLE001 - 旧明文/损坏文件按无历史处理
        return 0


def _cmd_decrypt(args: argparse.Namespace) -> int:
    document = load_document(args.file)
    text = json.dumps(document, ensure_ascii=False, indent=2) + "\n"
    if args.output:
        Path(args.output).write_text(text, encoding="utf-8")
        print(f"已写出明文：{args.output}")
    else:
        sys.stdout.write(text)
    return 0


def _cmd_encrypt(args: argparse.Namespace) -> int:
    plain_doc = json.loads(Path(args.input).read_text(encoding="utf-8"))
    sources = plain_doc.get("sources")
    if not isinstance(sources, dict) or not sources:
        raise SystemExit("明文配置缺少非空的 sources 覆盖数组")
    for source, hosts in sources.items():
        if not isinstance(hosts, dict) or not any(
            isinstance(hosts.get(kind), list) and hosts[kind]
            for kind in ("play", "cover")
        ):
            raise SystemExit(f"sources.{source} 缺少非空 play/cover 数组")
    target = Path(args.file)
    old_revision = _read_existing_revision(target)
    if args.revision is not None:
        revision = args.revision
    else:
        revision = max(
            int(time.strftime("%Y%m%d%H%M")),
            old_revision + 1,
            int(plain_doc.get("revision") or 0),
        )
    ttl = args.ttl if args.ttl is not None else int(plain_doc.get("ttlSeconds") or 3600)
    document = {
        "version": 2,
        "revision": revision,
        "ttlSeconds": ttl,
        "sources": sources,
    }
    envelope = encrypt_document(document)
    output = Path(args.output) if args.output else target
    output.write_text(json.dumps(envelope, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"已加密写入 {output}（revision={revision}，{len(sources)} 源覆盖数组）")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="远程域名改写配置加解密工具")
    subparsers = parser.add_subparsers(dest="command", required=True)

    decrypt_parser = subparsers.add_parser("decrypt", help="解密并打印明文 JSON")
    decrypt_parser.add_argument("--file", default=str(DEFAULT_PATH), help="加密配置文件路径")
    decrypt_parser.add_argument("--output", default="", help="明文输出文件（默认打印到标准输出）")
    decrypt_parser.set_defaults(handler=_cmd_decrypt)

    encrypt_parser = subparsers.add_parser("encrypt", help="把明文 JSON 加密写回配置")
    encrypt_parser.add_argument("input", help="明文 JSON 文件路径")
    encrypt_parser.add_argument("--file", default=str(DEFAULT_PATH), help="目标加密配置文件路径")
    encrypt_parser.add_argument("--output", default="", help="输出路径（默认覆盖 --file）")
    encrypt_parser.add_argument("--revision", type=int, default=None, help="指定 revision（默认自动递增）")
    encrypt_parser.add_argument("--ttl", type=int, default=None, help="指定 ttlSeconds（默认沿用明文或 3600）")
    encrypt_parser.set_defaults(handler=_cmd_encrypt)

    args = parser.parse_args(argv)
    return args.handler(args)


if __name__ == "__main__":
    sys.exit(main())
