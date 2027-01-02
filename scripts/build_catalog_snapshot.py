#!/usr/bin/env python3
"""把 catalogdump 导出的剧集目录加密成 App 可直接消费的快照（0.8.19）。

输入：`native/cmd/catalogdump` 导出的 `<source>.json`
（结构 `{"source": ..., "generatedAt": ..., "items": [...]}`）。

输出（写到 `catalog` 分支的根目录）：

    index.json                 明文索引：版本 / 生成时间 / 每个站源的文件与 sha256
    sources/<source>.json.enc  `[12 字节 nonce][AES-256-GCM 密文]`

index version=2：小源保持上面的单文件格式不变（旧客户端兼容）；大源
（明文 > 24 MiB，或 senlin / taohua / shayu / zy155 / naixx / 91md / 2048ai 这类注定长大的源）改走分片：
按分类分组切成 `sources/<source>/p001.json.enc` 等多个 part，每片明文
`{source, part, label, items}` 先 gzip（mtime=0）再加密，索引条目
`file` 留空（旧客户端跳过该源不崩）、带 `encoding: "gzip"` 与 `parts`
清单（每片自带 file / shard / sha256 / count / size）。

**加密不是安全边界**：密钥由下面的 `SECRET` 派生，而 `SECRET` 随 APK 一起分发，
有心人扒包就能解。它的作用只是"别让人随手把整份目录拖走"，同时保证客户端
能识别文件是否被中间人替换（配合 index 里的 sha256）。

密钥派生与 Go 侧 `core/app_catalog_snapshot.go` 的 `catalogSnapshotKey()` 必须一致：
`sha256(SECRET)`，AES-256-GCM，nonce 12 字节前置。

两种运行模式（0.8.20）：

    全量（默认，每天一次）   整站重抓，本轮抓到什么就写什么。
    增量（`--merge`，每 6 小时）只翻前几页，用上一轮快照把后面的剧补齐。

增量是给站点风控让路：每 2 小时整站翻 60 页太像爬虫，容易被封 IP。翻页节奏
降下来之后，靠"新剧在最前面"这个事实做合并就够了 —— 老剧不会凭空消失。
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import json
import re
import shutil
import sys
import unicodedata
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit

SECRET = "zhenguojianTV/catalog-snapshot/v1"
ALGORITHM = "aes-256-gcm"
VERSION = 2
NONCE_SIZE = 12
# 单文件快照上限：明文超过它就改走分片（不再像旧版那样整源跳过）。
MAX_SOURCE_BYTES = 24 << 20
# 注定长大的源直接分片，哪怕本轮明文还没到上限 —— 免得哪天跨过阈值时
# 客户端那边才第一次见到分片格式。
PARTED_SOURCES = frozenset({"senlin", "taohua", "shayu", "zy155", "naixx", "91md", "2048ai"})
# 分片先按明文约 32 MiB 切块，压缩后目标 <= 8 MiB；压缩后仍超 10 MiB
# 的块对半递归切，保证单片（加密后）不超过 10 MiB（单条 item 本身
# 超限时除外，那种只能整条发）。
PART_PLAIN_TARGET_BYTES = 32 << 20
PART_MAX_BYTES = 10 << 20
# 增量片叠加（0.10.6）：增量轮次分片源基础 parts 冻结，只产一个小
# delta 片装新增/变更条目，App 只下 delta。delta 累计条数超过基础
# 条数 10% 或链长超过 30 时本轮 compaction 整源重切分、清空链。
DELTA_MAX_RATIO = 0.10
DELTA_MAX_CHAIN = 30

# jsDelivr 对 GitHub 分支有一个 50 MB 的整包上限：只要分支里所有文件加起来
# 超过它，连单个 180KB 的文件都会返回 "Package size exceeded"。catalog 分支
# 已经 87 MB，必须把站源文件拆到多个分支。索引单独放一个极小的分支，客户端
# 先读索引，再按每个条目的 shard 字段去对应分支取文件。
INDEX_BRANCH = "catalog-v2"
SHARD_BRANCH_PREFIX = "catalog-s"
# 留 10 MB 余量：站点目录还会涨，40 MB 的软上限能再撑一段时间。
SHARD_MAX_BYTES = 40 << 20


def derive_key(secret: str = SECRET) -> bytes:
    """按 Go 侧同样的方式派生 32 字节密钥。"""
    return hashlib.sha256(secret.encode("utf-8")).digest()


def encrypt(plain: bytes, key: bytes | None = None) -> bytes:
    """nonce 前置的 AES-256-GCM 密文。

    **nonce 由明文派生**（`sha256(明文)[:12]`），不是随机数 —— 这是刻意的：

    随机 nonce 会让同一份内容每轮产出不同密文，`sha256` 跟着变，index.json
    每 2 小时都是一版"新快照"，所有客户端于是每轮都要重下几 MB。改成
    确定性 nonce 后，内容不变 → 密文不变 → index 不变 → CI 跳过提交、
    客户端只花一个几 KB 的索引请求。

    安全性上这里没问题：nonce 是明文的函数，不同明文不会撞同一个 nonce；
    同一明文重复加密得到同一密文，本来就是幂等操作。何况这份密钥随 APK
    分发，加密本身只是混淆。
    """
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    key = key or derive_key()
    nonce = hashlib.sha256(plain).digest()[:NONCE_SIZE]
    return nonce + AESGCM(key).encrypt(nonce, plain, None)


def decrypt(blob: bytes, key: bytes | None = None) -> bytes:
    """解密（测试与排查用；App 侧等价实现见 Go）。"""
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    key = key or derive_key()
    if len(blob) <= NONCE_SIZE:
        raise ValueError("密文过短")
    return AESGCM(key).decrypt(blob[:NONCE_SIZE], blob[NONCE_SIZE:], None)


def _now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def read_previous_index(output_dir: Path) -> dict:
    """读出上一轮的 index.json（读不到就当空）。"""
    path = output_dir / "index.json"
    if not path.is_file():
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return {}
    return data if isinstance(data, dict) else {}


def previous_entries(output_dir: Path) -> dict:
    """读出上一次的索引，只保留文件还在的站源（0.8.19）。

    为什么需要：CI 跑在境外，某些站源某一轮可能整体抓不到。如果每次都从零
    重建索引，一次失败就会把那个站源从快照里抹掉，所有客户端立刻退回现场抓取。
    所以"这一轮没产出的站源"沿用上一轮的文件与 sha256。
    """
    data = read_previous_index(output_dir)
    sources = data.get("sources")
    if not isinstance(sources, dict):
        return {}
    kept = {}
    for source, entry in sources.items():
        if not isinstance(entry, dict):
            continue
        parts = entry.get("parts")
        if isinstance(parts, list) and parts:
            # 分片源：parts 清单原样沿用，但每一片的文件都必须还在，
            # 缺一片整源就不可用，宁可不沿用也不能发残缺清单。
            normalized = []
            for part in parts:
                if not isinstance(part, dict):
                    normalized = []
                    break
                file = str(part.get("file") or "")
                if not file or not (output_dir / file).is_file():
                    normalized = []
                    break
                normalized.append(
                    {
                        "id": str(part.get("id") or ""),
                        "label": str(part.get("label") or "全部"),
                        "file": file,
                        "shard": str(part.get("shard") or ""),
                        "sha256": str(part.get("sha256") or ""),
                        "count": int(part.get("count") or 0),
                        "size": int(part.get("size") or 0),
                        "encoding": str(part.get("encoding") or "gzip"),
                    }
                )
            deltas = []
            raw_deltas = entry.get("deltas")
            if isinstance(raw_deltas, list):
                for delta in raw_deltas:
                    if not isinstance(delta, dict):
                        deltas = None
                        break
                    file = str(delta.get("file") or "")
                    if not file or not (output_dir / file).is_file():
                        deltas = None
                        break
                    deltas.append(
                        {
                            "id": str(delta.get("id") or ""),
                            "file": file,
                            "shard": str(delta.get("shard") or ""),
                            "sha256": str(delta.get("sha256") or ""),
                            "count": int(delta.get("count") or 0),
                            "size": int(delta.get("size") or 0),
                            "encoding": str(delta.get("encoding") or "gzip"),
                            "baseGeneratedAt": str(delta.get("baseGeneratedAt") or ""),
                            "createdAt": str(delta.get("createdAt") or ""),
                        }
                    )
            if normalized and deltas is not None:
                kept_entry = {
                    "file": "",
                    "sha256": str(entry.get("sha256") or ""),
                    "count": int(entry.get("count") or 0),
                    "size": int(entry.get("size") or 0),
                    "encoding": str(entry.get("encoding") or "gzip"),
                    "parts": normalized,
                    "truncated": bool(entry.get("truncated")),
                    "baseGeneratedAt": str(entry.get("baseGeneratedAt") or ""),
                }
                if deltas:
                    kept_entry["deltas"] = deltas
                retained = []
                raw_retained = entry.get("retained")
                if isinstance(raw_retained, list):
                    for item in raw_retained:
                        if not isinstance(item, dict):
                            continue
                        file = str(item.get("file") or "")
                        if file and (output_dir / file).is_file():
                            retained.append(
                                {
                                    "file": file,
                                    "shard": str(item.get("shard") or ""),
                                    "sha256": str(item.get("sha256") or ""),
                                    "size": int(item.get("size") or 0),
                                }
                            )
                if retained:
                    kept_entry["retained"] = retained
                kept[str(source)] = kept_entry
            continue
        file = str(entry.get("file") or "")
        if file and (output_dir / file).is_file():
            kept[str(source)] = {
                "file": file,
                "sha256": str(entry.get("sha256") or ""),
                "count": int(entry.get("count") or 0),
                # 完整性标记也要继承：网果这类站源从来抓不全，标记必须一直
                # 挂着，否则下一轮它没产出时标记就凭空消失了。
                "truncated": bool(entry.get("truncated")),
            }
    return kept


def content_digest(entries: dict) -> str:
    """按站源内容算一个稳定摘要，用来判断"这一轮到底变没变"。

    只看 `file` / `sha256` / `count`（分片源再加上每一片的 sha256），
    不看时间戳 —— 时间戳每轮都变，拿它做判断等于每轮都算"变了"。
    """
    rows = []
    for source, entry in sorted(entries.items()):
        row = f"{source}\0{entry.get('file')}\0{entry.get('sha256')}\0{entry.get('count')}"
        for part in entry.get("parts") or []:
            row += (
                f"\0{part.get('id')}\0{part.get('file')}"
                f"\0{part.get('sha256')}\0{part.get('count')}"
            )
        for delta in entry.get("deltas") or []:
            row += (
                f"\0delta\0{delta.get('id')}\0{delta.get('file')}"
                f"\0{delta.get('sha256')}\0{delta.get('count')}"
            )
        rows.append(row)
    return hashlib.sha256("\n".join(rows).encode("utf-8")).hexdigest()


def assign_shards(entries: dict, output_dir: Path) -> dict[str, str]:
    """按文件大小把快照文件分配到多个分支，返回 `file -> branch`。

    分配单位是文件：小源的单文件是一个单位，分片源的每个 part 各是一个
    单位（同一源的 part 可以落到不同分支，part.shard 各自回填；分片源
    条目本身不带 shard）。每分支总量 <= SHARD_MAX_BYTES，单个文件超过
    软上限时独占一个分片，但仍受 50MB 硬上限约束。

    大文件优先排序是确定性的：同样一组输入永远得到同样的分配，避免每次
    定时增量都把文件挪到别的分支，让客户端反复下载。
    """
    # (size, source, file, 要回填 shard 的 dict)
    rows: list[tuple[int, str, str, dict]] = []
    for source, entry in entries.items():
        parts = entry.get("parts")
        if isinstance(parts, list) and parts:
            entry.pop("shard", None)
            targets = list(parts)
            targets.extend(entry.get("deltas") or [])
            targets.extend(entry.get("retained") or [])
        else:
            targets = [entry]
        for target in targets:
            file = str(target.get("file") or "")
            path = output_dir / file
            if not file or not path.is_file():
                continue
            rows.append((path.stat().st_size, str(source), file, target))
    rows.sort(key=lambda row: (-row[0], row[1], row[2]))

    result: dict[str, str] = {}
    index = 1
    branch = f"{SHARD_BRANCH_PREFIX}{index}"
    used = 0
    for size, _source, file, target in rows:
        if used > 0 and used + size > SHARD_MAX_BYTES:
            index += 1
            branch = f"{SHARD_BRANCH_PREFIX}{index}"
            used = 0
        used += size
        target["shard"] = branch
        result[file] = branch
    return result


def _payload_from_blob(blob: bytes, key: bytes, encoding: str = "") -> dict:
    plain = decrypt(blob, key)
    if encoding == "gzip" or plain[:2] == b"\x1f\x8b":
        plain = gzip.decompress(plain)
    payload = json.loads(plain)
    return payload if isinstance(payload, dict) else {}


def _items_from_blob(blob: bytes, key: bytes, encoding: str = "") -> list:
    """解密（分片还要 gunzip）一份快照文件，取出带 id 的 items。"""
    items = _payload_from_blob(blob, key, encoding).get("items")
    if not isinstance(items, list):
        return []
    return [item for item in items if isinstance(item, dict) and item.get("id")]


def load_previous_items(output_dir: Path, source: str, key: bytes) -> list:
    """解密上一轮该站源的快照，取出 items（读不到就当空）。

    增量模式下 catalogdump 只翻前几页，靠这份旧数据把后面的剧补回来。
    分片源按上一轮 index 的 parts 清单逐片读回、按清单顺序拼接。
    解不开 / 解析失败都不该让整轮失败 —— 最坏情况就是这一轮退化成"只有新抓到的"；
    分片源任一片读不到就整份放弃，避免拿残缺旧数据把快照合并缩水。
    """
    entry = (read_previous_index(output_dir).get("sources") or {}).get(source)
    entry = entry if isinstance(entry, dict) else {}
    parts = entry.get("parts")
    try:
        if isinstance(parts, list) and parts:
            base_items: list = []
            for part in parts:
                file = str(part.get("file") or "")
                path = output_dir / file
                if not file or not path.is_file():
                    raise FileNotFoundError(file or "<空 part file>")
                base_items.extend(
                    _items_from_blob(
                        path.read_bytes(), key, str(part.get("encoding") or "")
                    )
                )
            deltas = entry.get("deltas")
            if not isinstance(deltas, list) or not deltas:
                return base_items
            deleted: set[str] = set()
            delta_items: list = []
            for delta in reversed(deltas):
                file = str(delta.get("file") or "")
                path = output_dir / file
                if not file or not path.is_file():
                    raise FileNotFoundError(file or "<空 delta file>")
                payload = _payload_from_blob(
                    path.read_bytes(), key, str(delta.get("encoding") or "")
                )
                for ident in payload.get("deleted") or []:
                    deleted.add(str(ident))
                items = payload.get("items")
                if isinstance(items, list):
                    delta_items.extend(
                        item
                        for item in items
                        if isinstance(item, dict) and item.get("id")
                    )
            merged: list = []
            seen: set[str] = set()
            for item in delta_items + base_items:
                ident = str(item.get("id") or "")
                if not ident or ident in seen or ident in deleted:
                    continue
                seen.add(ident)
                merged.append(item)
            return merged
        file = str(entry.get("file") or "") or f"sources/{source}.json.enc"
        path = output_dir / file
        if not path.is_file():
            return []
        return _items_from_blob(path.read_bytes(), key, str(entry.get("encoding") or ""))
    except Exception as exc:  # noqa: BLE001 - 任何异常都只降级，不中断
        print(f"[warn] {source}: 读不到上一轮快照（{exc}），本轮只写新抓到的", file=sys.stderr)
        return []


def _normalize_title(value) -> str:
    """标题归一化：NFKC 全半角统一、去空白、转小写。"""
    text = unicodedata.normalize("NFKC", str(value or ""))
    return re.sub(r"\s+", "", text).lower()


def _strip_query(url: str) -> str:
    url = url.strip()
    if not url:
        return ""
    try:
        parts = urlsplit(url)
        return urlunsplit((parts.scheme.lower(), parts.netloc.lower(), parts.path, "", ""))
    except ValueError:
        return url.split("?", 1)[0].split("#", 1)[0].strip().lower()


def _normalize_play(value) -> str:
    """播放地址归一化：逐集取 URL，去掉 query/fragment，拼成稳定键。"""
    raw = str(value or "").strip()
    if not raw:
        return ""
    if "#" in raw or "$" in raw:
        episodes = []
        for segment in raw.split("#"):
            segment = segment.strip()
            if not segment:
                continue
            if "$" in segment:
                segment = segment.split("$", 1)[1]
            normalized = _strip_query(segment)
            if normalized:
                episodes.append(normalized)
        if episodes:
            return "|".join(episodes)
    return _strip_query(raw)


def _merge_category_into_tags(target: dict, category) -> None:
    """合并同片不同 id 时，把被合并条目的分类名并入目标 tags，保留多分类归属。"""
    name = str(category or "").strip()
    if not name or name == "全部":
        return
    existing = str(target.get("category") or "").strip()
    tags = target.get("tags")
    if isinstance(tags, str):
        tags = [part.strip() for part in re.split(r"[|,]", tags) if part.strip()]
    elif isinstance(tags, list):
        tags = [str(part).strip() for part in tags if str(part).strip()]
    else:
        tags = []
    if name != existing and name not in tags:
        tags.append(name)
        target["tags"] = tags


def dedupe_items(source: str, items: list) -> list:
    """发布前的最后一道保险：按 id 去重，并检查 id 前缀是否属于这个站源。

    App 侧合并是按 id 走的。文件里一旦出现重复 id，轻则列表里两张一样的卡，
    重则同一部剧的字段互相覆盖；前缀串了站源更糟 —— 桶是分站源的，条目会被
    拿去用错的 provider 解析播放地址，直接播不出来。

    导出工具（`catalogdump`）本身已经按 id 去过重，这里是兜底：它哪天回归了，
    也不该让残缺文件流到客户端。去重只保留先出现的那条，顺序不变，所以
    "内容不变则产物逐字节不变"照样成立。

    2026-12-30 增加业务键去重：站源里同一部片常存在多个不同 id（实测鲨鱼
    中文字幕一片 1.3 万条里有 10 组同标题不同 id、封面/播放地址完全相同），
    只按 id 去重挡不住，会按分类分到不同 part 在多个分类重复出现。这里按
    「归一化标题 + 归一化播放地址」判同片：同片合并到先到者并把被合并条目的
    分类名并入 tags（多分类归属）；同名但播放地址/封面不同的保留两条
    （不同版本或不同片，避免误杀）。
    """
    seen: set[str] = set()
    business: dict[tuple[str, str], dict] = {}
    kept: list = []
    duplicated = 0
    foreign = 0
    malformed = 0
    merged = 0
    for item in items:
        ident = str(item.get("id") or "").strip()
        if not ident:
            continue
        prefix, _, tail = ident.partition(":")
        # 只有前缀没有尾巴（`huangju:`）或根本没有前缀的裸 id：App 侧既解析
        # 不出 provider（点开黑屏），也没有稳定的去重键，发出去只会变成
        # 一张点不开的卡。
        if not tail.strip() or not prefix:
            malformed += 1
            continue
        if ident in seen:
            duplicated += 1
            continue
        seen.add(ident)
        if prefix != source:
            foreign += 1
        title_key = _normalize_title(item.get("title"))
        play_key = _normalize_play(item.get("playUrl")) or _normalize_play(item.get("cover"))
        key = (title_key, play_key) if title_key and play_key else None
        if key is not None and key in business:
            _merge_category_into_tags(business[key], item.get("category"))
            merged += 1
            continue
        if key is not None:
            business[key] = item
        kept.append(item)
    if duplicated:
        print(
            f"[warn] {source}: 文件里有 {duplicated} 条重复 id，已按 id 去重",
            file=sys.stderr,
        )
    if merged:
        print(
            f"[warn] {source}: 有 {merged} 条同片不同 id（标题+播放地址相同）已合并并保留多分类标签",
            file=sys.stderr,
        )
    if malformed:
        print(
            f"[warn] {source}: 有 {malformed} 条 id 不完整（缺前缀或缺 sourceID），已丢弃",
            file=sys.stderr,
        )
    if foreign:
        print(
            f"[warn] {source}: 有 {foreign} 条 id 的前缀不是本战源"
            "（可能是别名，也可能是串了站源）",
            file=sys.stderr,
        )
    return kept


def merge_items(fresh: list, previous: list) -> list:
    """本轮在前、上一轮独有的在后，按 id 去重。

    顺序必须确定：本轮顺序来自站点翻页（稳定），上一轮顺序来自上一版文件
    （也是确定的），所以同一组输入永远得到同一份明文 → 同一份密文 →
    index 的 digest 不变 → 客户端不用重下。任何"按时间排序""随机打散"
    都会让增量模式每轮都产出一版新快照，等于把 0.8.19 的幂等优化废掉。
    """
    merged: list = []
    seen: set[str] = set()
    for item in list(fresh) + list(previous):
        ident = str(item.get("id") or "")
        if not ident or ident in seen:
            continue
        seen.add(ident)
        merged.append(item)
    return merged


def _encode_part(
    source: str,
    part_id: str,
    label: str,
    items: list,
    key: bytes,
    deleted: list | None = None,
) -> bytes:
    """一片的落盘字节：明文 JSON -> gzip（mtime=0 确定性）-> AES 加密。"""
    payload = {"source": source, "part": part_id, "label": label, "items": items}
    if deleted:
        payload["deleted"] = deleted
    plain = json.dumps(
        payload,
        ensure_ascii=False,
        separators=(",", ":"),
    ).encode("utf-8")
    return encrypt(gzip.compress(plain, compresslevel=9, mtime=0), key)


def _canonical_item(item: dict) -> str:
    return json.dumps(item, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def _split_chunk(source: str, label: str, items: list, key: bytes) -> list[list]:
    """压缩后仍超上限的块对半递归切，直到每块 <= PART_MAX_BYTES。

    试切时用占位 part id "p000"（与正式 p001 等长），正式编号等全部
    块定下来再统一分配，免得切分让后续编号整体漂移。
    """
    if len(items) <= 1:
        return [items]
    if len(_encode_part(source, "p000", label, items, key)) <= PART_MAX_BYTES:
        return [items]
    middle = len(items) // 2
    return _split_chunk(source, label, items[:middle], key) + _split_chunk(
        source, label, items[middle:], key
    )


def split_parts(source: str, items: list, key: bytes) -> list[tuple[str, list]]:
    """把大源 items 切成 (label, items) 分片清单。

    按 item.category 分组（组序 = 分类首次出现的顺序，组内保持原顺序，
    无分类的归 "全部"），组内先按明文约 32 MiB 切块，再由 _split_chunk
    保证压缩后单片不超上限。item 字段原样保留（简介 / 分集不删）。
    """
    groups: dict[str, list] = {}
    for item in items:
        label = str(item.get("category") or "").strip() or "全部"
        groups.setdefault(label, []).append(item)
    parts: list[tuple[str, list]] = []
    for label, group in groups.items():
        chunk: list = []
        chunk_bytes = 0
        chunks: list[list] = []
        for item in group:
            size = (
                len(
                    json.dumps(item, ensure_ascii=False, separators=(",", ":")).encode(
                        "utf-8"
                    )
                )
                + 1
            )
            if chunk and chunk_bytes + size > PART_PLAIN_TARGET_BYTES:
                chunks.append(chunk)
                chunk, chunk_bytes = [], 0
            chunk.append(item)
            chunk_bytes += size
        if chunk:
            chunks.append(chunk)
        for block in chunks:
            parts.extend((label, piece) for piece in _split_chunk(source, label, block, key))
    return parts


def build(input_dir: Path, output_dir: Path, merge: bool = False) -> dict:
    """把 input_dir 下的 <source>.json 全部加密，写出 index.json 并返回它。

    `merge=True`（定时增量）：本轮只翻前几页，抓到的新剧放在前面，其余沿用
    上一轮快照里的顺序。`merge=False`（默认，全量）：本轮抓到什么就写什么。

    两种模式都必须满足"内容不变则产物逐字节不变"，CI 靠 `git diff --cached`
    判断要不要提交，客户端靠 `digest` 判断要不要重下。
    """
    sources_dir = output_dir / "sources"
    sources_dir.mkdir(parents=True, exist_ok=True)
    key = derive_key()
    # 先继承上一轮的站源，再覆盖本轮真正产出成功的。
    entries: dict[str, dict] = previous_entries(output_dir)
    previous = read_previous_index(output_dir)
    produced: set[str] = set()
    for path in sorted(input_dir.glob("*.json")):
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            print(f"[warn] 跳过 {path.name}: {exc}", file=sys.stderr)
            continue
        source = str(payload.get("source") or path.stem).strip()
        items = payload.get("items")
        if not source or not isinstance(items, list) or not items:
            print(f"[warn] 跳过 {path.name}: 没有有效剧集", file=sys.stderr)
            continue
        # 这一份 dump 是不是**自己就翻不动了**（撞到 -pages 上限）。0.8.24 起
        # catalogdump 会把这件事写进产物，以前只有 stderr 日志。
        dump_truncated = bool(payload.get("truncated"))
        # replace 通道：手动全量显式指定 sources 时 catalogdump 写此标记，
        # 运维意图就是主动替换（清下架残留），跳过下面两条保留旧快照兜底。
        # 增量模式忽略此标记，兜底照旧。
        replace = bool(payload.get("replace")) and not merge
        # 只留 App 需要的字段，顺手把 id 为空的脏数据剔掉；再按 id 去重一次
        # （导出工具本该去过重，这里是发布前兜底，见 dedupe_items）。
        cleaned = dedupe_items(source, [item for item in items if isinstance(item, dict)])
        if not cleaned:
            print(f"[warn] 跳过 {path.name}: 剧集缺少 id", file=sys.stderr)
            continue
        # 增量模式：本轮只翻前几页，用上一轮快照把后面的剧补齐。
        # 合并后体积再大也走分片，不再像旧版那样退回本轮子集或整站跳过。
        fresh_count = len(cleaned)
        fresh_items = cleaned
        older: list = []
        candidates = [cleaned]
        if merge:
            older = load_previous_items(output_dir, source, key)
            if older:
                candidates.insert(0, merge_items(cleaned, older))
        elif replace:
            print(f"[replace] {source}: 手动全量指定站源，直接覆盖上一轮", file=sys.stderr)
        elif previous_count := int(entries.get(source, {}).get("count") or 0):
            # 全量模式的兜底（0.8.20）：本轮抓到的东西**上一轮全都有**，
            # 一条新剧都没有 —— 这几乎不可能是"站点真的缩水了"，更像是接口
            # 又只吐了一个子集（红果的 App 分类接口就会这样，同一天四轮分别
            # 是 1331 / 2803 / 3217 / 3595 条，两两交集才一千多）。
            #
            # 所以这种情况保留上一轮：宁可多留几部下架剧，也不能把 2000 部
            # 的站源缩成几十部 —— 用户会以为这个站只剩这些，而他本机反而更多。
            # 真·缩水（新剧有增、老剧减少）照旧按本轮写。
            older = load_previous_items(output_dir, source, key)
            known = {str(item.get("id") or "") for item in older}
            if older and all(str(item.get("id") or "") in known for item in cleaned):
                merged = merge_items(cleaned, older)
                if len(merged) > fresh_count:
                    print(
                        f"[keep] {source}: 本轮 {fresh_count} 条全是旧数据（上一轮 {previous_count} 条），"
                        f"判定为接口截断，保留上一轮 {len(merged)} 条",
                        file=sys.stderr,
                    )
                    candidates.insert(0, merged)
            # 0.8.24：**截断的 dump 不许覆盖更全的旧快照**。
            #
            # 这是"手机端比远端全"的主因。网果 / 无果这类站源在境外 runner
            # 恒 403，只能靠国内机器手工 dump 一次；那次如果用 `-pages 1600`
            # 而站点实际有 2116 页，写进快照的就是一份 38349 条的残缺数据
            # （真实 50767 条）。之后每轮境外都抓不到 → `previous_entries`
            # 永久沿用这份残缺结果 → 永远缺 24%，而且**没有任何自愈路径**。
            #
            # 旧快照如果条数更多，说明它至少比这一份全，先留着；等哪天真的
            # 抓到更全的再换。条数相同时仍按本轮写（否则永远刷不动字段）。
            if dump_truncated and previous_count > fresh_count:
                print(
                    f"[keep] {source}: 本轮 dump 已在第 {payload.get('pages')} 页截断"
                    f"（{fresh_count} 条 < 上一轮 {previous_count} 条），保留上一轮",
                    file=sys.stderr,
                )
                candidates = [load_previous_items(output_dir, source, key) or cleaned]
        # 候选第一份就是最终结果（合并 / 保留上一轮的都在最前面）；
        # 体积超限改走分片，不再退回子集。
        cleaned = candidates[0]
        # **不写时间戳**：写进去就等于每轮内容都不同，确定性 nonce 也救不回来。
        body = json.dumps(
            {"source": source, "items": cleaned},
            ensure_ascii=False,
            separators=(",", ":"),
        ).encode("utf-8")
        if len(cleaned) > fresh_count:
            print(f"[merge] {source}: 本轮 {fresh_count} 条 + 上一轮补齐 {len(cleaned) - fresh_count} 条")
        inherited_truncated = bool(entries.get(source, {}).get("truncated"))
        previous_entry = entries.get(source) or {}
        previous_parts = previous_entry.get("parts")
        parted = source in PARTED_SOURCES or len(body) > MAX_SOURCE_BYTES
        retained_blobs: dict[str, bytes] = {}
        if (
            merge
            and parted
            and isinstance(previous_parts, list)
            and previous_parts
            and older
            and len(older) * 10 >= int(previous_entry.get("count") or 0) * 9
        ):
            previous_by_id = {
                str(item.get("id") or ""): _canonical_item(item) for item in older
            }
            changed = [
                item
                for item in fresh_items
                if previous_by_id.get(str(item.get("id") or ""))
                != _canonical_item(item)
            ]
            if not changed:
                produced.add(source)
                print(f"[delta] {source}: 本轮无新增/变更，基础片与增量链原样保留")
                continue
            previous_deltas = list(previous_entry.get("deltas") or [])
            base_count = sum(int(part.get("count") or 0) for part in previous_parts)
            cumulative = sum(int(d.get("count") or 0) for d in previous_deltas)
            if (
                len(previous_deltas) + 1 > DELTA_MAX_CHAIN
                or base_count <= 0
                or cumulative + len(changed) > base_count * DELTA_MAX_RATIO
            ):
                print(
                    f"[compaction] {source}: 增量链 {len(previous_deltas)} 片"
                    f"/累计 {cumulative + len(changed)} 条超过阈值"
                    f"（基础 {base_count} 条），本轮整源重切分",
                    file=sys.stderr,
                )
            else:
                base_hash = hashlib.sha256(
                    "".join(str(part.get("sha256") or "") for part in previous_parts).encode(
                        "utf-8"
                    )
                ).hexdigest()
                base_generated = (
                    str(previous_entry.get("baseGeneratedAt") or "")
                    or str(previous.get("generatedAt") or "")
                    or _now()
                )
                delta_id = f"d{base_hash[:8]}-{len(previous_deltas) + 1:03d}"
                blob = _encode_part(source, delta_id, "增量", changed, key)
                name = f"sources/{source}/{delta_id}.json.enc"
                (output_dir / name).parent.mkdir(parents=True, exist_ok=True)
                (output_dir / name).write_bytes(blob)
                delta_entry = {
                    "id": delta_id,
                    "file": name,
                    "shard": "",
                    "sha256": hashlib.sha256(blob).hexdigest(),
                    "count": len(changed),
                    "size": len(blob),
                    "encoding": "gzip",
                    "baseGeneratedAt": base_generated,
                    "createdAt": _now(),
                }
                deltas = previous_deltas + [delta_entry]
                entry = dict(previous_entry)
                entry.update(
                    {
                        "sha256": hashlib.sha256(
                            "".join(
                                str(part.get("sha256") or "")
                                for part in previous_parts
                            ).encode("utf-8")
                            + "".join(d["sha256"] for d in deltas).encode("utf-8")
                        ).hexdigest(),
                        "count": len(cleaned),
                        "size": int(previous_entry.get("size") or 0) + len(blob),
                        "deltas": deltas,
                        "baseGeneratedAt": base_generated,
                    }
                )
                if inherited_truncated:
                    entry["truncated"] = True
                entries[source] = entry
                produced.add(source)
                print(
                    f"[delta] {source}: 新增/变更 {len(changed)} 条 -> {name}"
                    f"（{len(blob)} 字节，增量链 {len(deltas)} 片，"
                    f"基础 {len(previous_parts)} 片未动）"
                )
                continue
        if parted and isinstance(previous_entry.get("deltas"), list):
            for delta in previous_entry["deltas"]:
                file = str(delta.get("file") or "")
                path = output_dir / file
                if file and path.is_file():
                    retained_blobs[file] = path.read_bytes()
        # 先清掉这个源上一轮的产物（单文件或旧 part 目录），避免源在
        # 单文件 <-> 分片之间切换、或 part 数变少时留下孤儿文件被误读。
        (sources_dir / f"{source}.json.enc").unlink(missing_ok=True)
        shutil.rmtree(sources_dir / source, ignore_errors=True)
        if source in PARTED_SOURCES or len(body) > MAX_SOURCE_BYTES:
            part_entries = []
            total_size = 0
            for number, (label, piece) in enumerate(split_parts(source, cleaned, key), 1):
                part_id = f"p{number:03d}"
                blob = _encode_part(source, part_id, label, piece, key)
                name = f"sources/{source}/{part_id}.json.enc"
                (output_dir / name).parent.mkdir(parents=True, exist_ok=True)
                (output_dir / name).write_bytes(blob)
                total_size += len(blob)
                part_entries.append(
                    {
                        "id": part_id,
                        "label": label,
                        "file": name,
                        "shard": "",
                        "sha256": hashlib.sha256(blob).hexdigest(),
                        "count": len(piece),
                        "size": len(blob),
                        "encoding": "gzip",
                    }
                )
            previous_part_shas = [
                str(part.get("sha256") or "")
                for part in (previous_parts or [])
                if isinstance(part, dict)
            ]
            base_generated = (
                str(previous_entry.get("baseGeneratedAt") or "")
                if previous_part_shas == [part["sha256"] for part in part_entries]
                and previous_entry.get("baseGeneratedAt")
                else _now()
            )
            entries[source] = {
                # file 留空：旧客户端看到空 file 跳过该源，不会去下不存在的文件。
                "file": "",
                # 条目 sha256 = 各 part sha256（十六进制串）拼接后再 sha256。
                "sha256": hashlib.sha256(
                    "".join(part["sha256"] for part in part_entries).encode("utf-8")
                ).hexdigest(),
                "count": len(cleaned),
                "size": total_size,
                "encoding": "gzip",
                "parts": part_entries,
                "baseGeneratedAt": base_generated,
            }
            if retained_blobs:
                retained = []
                for file, blob in sorted(retained_blobs.items()):
                    (output_dir / file).parent.mkdir(parents=True, exist_ok=True)
                    (output_dir / file).write_bytes(blob)
                    retained.append(
                        {
                            "file": file,
                            "shard": "",
                            "sha256": hashlib.sha256(blob).hexdigest(),
                            "size": len(blob),
                        }
                    )
                entries[source]["retained"] = retained
                print(
                    f"[compaction] {source}: 旧增量片 {len(retained)} 个保留一代防 CDN 滞后"
                )
            produced_name = f"sources/{source}/（{len(part_entries)} 片）"
            produced_size = total_size
        else:
            blob = encrypt(body, key)
            name = f"sources/{source}.json.enc"
            (output_dir / name).write_bytes(blob)
            entries[source] = {
                "file": name,
                "sha256": hashlib.sha256(blob).hexdigest(),
                "count": len(cleaned),
            }
            produced_name = name
            produced_size = len(blob)
        # 这一份最终**仍然不完整**吗？两种情形都算：
        #   a) 本轮 dump 自己撞了上限（dump_truncated，仅全量模式有意义）；
        #   b) 本轮没产出（走不到这里），标记由 previous_entries 继承。
        # 标记写进 index 有两个用处：运维一眼能看出哪个站源从来没抓全；
        # 下一轮沿用这份文件时标记不会丢。
        #
        # 2026-11-10：**增量模式不能照搬 dump 的 truncated**。`-pages 3` 下
        # 每个站源都必然撞上限，但后面有 `--merge` 把上一轮全量按 id 补齐，
        # 并不残缺。照搬的话 index 里十几个健康源会永远挂着 True，运维再也
        # 分不出真正残缺的 403 源（花果 / 网果 / 伍果 / 囧次元）。增量只
        # 继承上一版的标记，全量仍以本轮为准 —— 真抓全了就把标记摘掉。
        truncated = inherited_truncated if merge else dump_truncated
        if truncated:
            entries[source]["truncated"] = True
        produced.add(source)
        print(f"[ok] {source}: {len(cleaned)} 条 -> {produced_name} ({produced_size} 字节)")

    for source in sorted(set(entries) - produced):
        print(f"[keep] {source}: 本轮未产出，沿用上一轮快照")
    # previous_entries 继承来的 truncated=False 不写进索引，保持条目形状干净。
    for entry in entries.values():
        if not entry.get("truncated"):
            entry.pop("truncated", None)

    # jsDelivr 的 50MB 限制是按整个分支算的。索引写 shard 字段（小源写在
    # 条目上，分片源写在每个 part 上），让新客户端去对应分片分支取文件；
    # 旧客户端不认识这个字段，仍然从 catalog 分支取。
    shards = assign_shards(entries, output_dir)
    sizes: dict[str, int] = {}
    for file, branch in shards.items():
        sizes[branch] = sizes.get(branch, 0) + (output_dir / file).stat().st_size
    for branch in sorted(sizes):
        print(f"[shard] {branch}: {sum(1 for value in shards.values() if value == branch)} 个文件，{sizes[branch]} 字节")

    digest = content_digest(entries)
    # 内容没变就沿用上一版的 generatedAt：客户端靠它判断"这版我灌过没有"，
    # 每轮都换新时间戳等于每轮都让所有客户端重下一遍。
    generated = previous.get("generatedAt") if previous.get("digest") == digest else None
    index = {
        "version": VERSION,
        "generatedAt": str(generated or _now()),
        "algorithm": ALGORITHM,
        "digest": digest,
        "sources": entries,
    }
    (output_dir / "index.json").write_text(
        json.dumps(index, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
        encoding="utf-8",
    )
    return index


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成加密的剧集快照")
    parser.add_argument("--input", required=True, help="catalogdump 的输出目录")
    parser.add_argument("--output", required=True, help="快照输出目录")
    parser.add_argument(
        "--merge",
        action="store_true",
        help="增量模式：本轮抓到的放前面，上一轮独有的按原顺序补齐（定时任务用）",
    )
    args = parser.parse_args(argv)
    index = build(Path(args.input), Path(args.output), merge=args.merge)
    if not index["sources"]:
        print("没有任何站源被写入，快照为空", file=sys.stderr)
        return 1
    mode = "增量" if args.merge else "全量"
    print(f"index.json: {len(index['sources'])} 个站源（{mode}），生成时间 {index['generatedAt']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
