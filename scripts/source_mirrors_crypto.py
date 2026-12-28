#!/usr/bin/env python3
"""远程站源地址配置（`config/source_mirrors.json`）的加解密与维护工具。

0.9.4 之后该文件不再保存明文站源地址，而是 AES-256-GCM 加密信封：

    {"version": 2, "algorithm": "aes-256-gcm", "data": "<base64(nonce + ciphertext)>"}

解密后的明文 JSON 结构不变：

    {"revision": 202612271748, "ttlSeconds": 3600, "sources": {"站源": ["https://..."]}}

密钥派生与 Go 侧 `native/core/provider_mirrors.go` 的 `providerMirrorSecret` 一致：
`sha256("zhenguojianTV/source-mirrors/v2")`，AES-256-GCM，nonce 12 字节前置。

**加密不是安全边界**：密钥随安装包分发，有心人扒包就能解。它的作用是让只认
`version: 1` 明文的旧版客户端无法再解析远程站源地址（自动退回内置地址池），
必须升级到最新版本才能拿到最新线路。

用法：

    python3 scripts/source_mirrors_crypto.py decrypt
    python3 scripts/source_mirrors_crypto.py decrypt --output plain.json
    python3 scripts/source_mirrors_crypto.py encrypt plain.json
    python3 scripts/source_mirrors_crypto.py encrypt plain.json --revision 202612281200 --ttl 3600

`plain.json` 可以是完整明文（含 revision / ttlSeconds），也可以只有 `{"sources": {...}}`。
不指定 `--revision` 时会自动取 `max(旧 revision + 1, 当前时间戳)`，保证新文档在
CDN 旧边缘缓存面前胜出。
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_PATH = ROOT / "config" / "source_mirrors.json"

SECRET = "zhenguojianTV/source-mirrors/v2"
ALGORITHM = "aes-256-gcm"
VERSION = 2
NONCE_SIZE = 12


def derive_key(secret: str = SECRET) -> bytes:
    """按 Go 侧同样的方式派生 32 字节密钥。"""
    return hashlib.sha256(secret.encode("utf-8")).digest()


def encrypt(plain: bytes, key: bytes | None = None) -> bytes:
    """nonce 前置的 AES-256-GCM 密文。

    nonce 由明文派生（`sha256(明文)[:12]`），与剧集快照一致：同一份内容重复
    加密得到同一份密文，重新生成配置不会因为随机 nonce 产生无意义的差异。
    """
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    key = key or derive_key()
    nonce = hashlib.sha256(plain).digest()[:NONCE_SIZE]
    return nonce + AESGCM(key).encrypt(nonce, plain, None)


def decrypt(blob: bytes, key: bytes | None = None) -> bytes:
    """解密（App 侧等价实现见 Go `decryptProviderMirrorDocument`）。"""
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    key = key or derive_key()
    if len(blob) <= NONCE_SIZE:
        raise ValueError("密文过短")
    return AESGCM(key).decrypt(blob[:NONCE_SIZE], blob[NONCE_SIZE:], None)


def encrypt_document(document: dict) -> dict:
    """把明文文档（revision / ttlSeconds / sources）封装成加密信封。"""
    plain = json.dumps(document, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    blob = encrypt(plain)
    return {
        "version": VERSION,
        "algorithm": ALGORITHM,
        "data": base64.b64encode(blob).decode("ascii"),
    }


def decrypt_document(envelope: dict) -> dict:
    """校验信封并解出明文文档；旧版 version=1 明文直接拒绝。"""
    if not isinstance(envelope, dict):
        raise ValueError("远程站源配置不是 JSON 对象")
    if envelope.get("version") != VERSION or envelope.get("algorithm") != ALGORITHM:
        raise ValueError("远程站源配置版本不受支持（需要 version=2 的加密文档）")
    data = envelope.get("data")
    if not isinstance(data, str) or not data:
        raise ValueError("远程站源配置缺少密文")
    try:
        blob = base64.b64decode(data, validate=True)
    except Exception as error:  # noqa: BLE001
        raise ValueError("远程站源配置密文不是合法 base64") from error
    plain = decrypt(blob)
    document = json.loads(plain.decode("utf-8"))
    if not isinstance(document, dict) or not isinstance(document.get("sources"), dict):
        raise ValueError("远程站源配置明文结构无效")
    return document


def load_document(path: Path | str = DEFAULT_PATH) -> dict:
    """读取并解密配置文件，返回明文文档。"""
    envelope = json.loads(Path(path).read_text(encoding="utf-8"))
    return decrypt_document(envelope)


def load_sources(path: Path | str = DEFAULT_PATH) -> dict:
    """读取并解密配置文件，只返回 sources 映射。"""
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
    source_path = Path(args.input)
    plain_doc = json.loads(source_path.read_text(encoding="utf-8"))
    sources = plain_doc.get("sources")
    if not isinstance(sources, dict) or not sources:
        raise SystemExit("明文配置缺少非空的 sources")
    target = Path(args.file)
    old_revision = _read_existing_revision(target)
    if args.revision is not None:
        revision = args.revision
    else:
        revision = max(
            int(time.time()),
            old_revision + 1,
            int(plain_doc.get("revision") or 0),
        )
    ttl = args.ttl if args.ttl is not None else int(plain_doc.get("ttlSeconds") or 3600)
    document = {
        "revision": revision,
        "ttlSeconds": ttl,
        "sources": sources,
    }
    envelope = encrypt_document(document)
    output = Path(args.output) if args.output else target
    output.write_text(json.dumps(envelope, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    total = sum(len(values) for values in sources.values())
    print(f"已加密写入 {output}（revision={revision}，{len(sources)} 个站源 / {total} 条地址）")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="远程站源地址配置加解密工具")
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
