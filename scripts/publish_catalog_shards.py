#!/usr/bin/env python3
"""把 build_catalog_snapshot.py 的产物发布到多个分支。

为什么不再只推一个 `catalog` 分支：jsDelivr 对 GitHub 分支有 50 MB 的整包
上限，当前快照 87 MB，连 180KB 的单个文件都会 403。现在改成：

    catalog-v2     只放 index.json（几 KB），jsDelivr 一定能取到
    catalog-s1     一部分 sources/*.json.enc，整分支 < 40 MB
    catalog-s2     另一部分 sources/*.json.enc，整分支 < 40 MB
    ...
    catalog        旧的全量分支，给还没更新的客户端和下一轮增量合并兜底

index 里每个站源条目带 `shard` 字段，新客户端据此去对应分片分支取文件；
旧客户端不认识这个字段，继续走 `catalog` + gh-proxy 兜底。大源走分片
（index version=2）：条目 `file` 为空、带 `parts` 清单，每个 part 自带
file / shard，按 part 逐个搬运到对应分片分支，旧全量分支同样收齐全部
part（下一轮增量合并要从那里读回）。

推送顺序刻意是「分片 → 旧全量 → 索引」：索引最后更新，避免客户端先拿到
新索引、却读到还没更新的分片而校验失败。
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

INDEX_BRANCH = "catalog-v2"
LEGACY_BRANCH = "catalog"


def run(args: list[str], cwd: Path, check: bool = True) -> subprocess.CompletedProcess:
    env = os.environ.copy()
    env["GIT_TERMINAL_PROMPT"] = "0"
    result = subprocess.run(args, cwd=cwd, env=env, capture_output=True, text=True)
    if check and result.returncode != 0:
        message = (result.stderr or result.stdout or "").strip()
        raise RuntimeError(f"{' '.join(args[:3])} 失败：{message[:500]}")
    return result


def publish_branch(
    branch: str,
    files: dict[str, Path],
    remote: str,
    message: str,
    dry_run: bool,
) -> None:
    work = Path(tempfile.mkdtemp(prefix=f"catalog-{branch}-"))
    try:
        run(["git", "init", "-q"], work)
        run(["git", "config", "user.name", "github-actions[bot]"], work)
        run(["git", "config", "user.email", "github-actions[bot]@users.noreply.github.com"], work)
        run(["git", "remote", "add", "origin", remote], work)

        fetched = run(
            ["git", "fetch", "-q", "--depth=1", "origin", f"+refs/heads/{branch}:refs/remotes/origin/{branch}"],
            work,
            check=False,
        )
        if fetched.returncode == 0:
            run(["git", "checkout", "-q", "-B", branch, "FETCH_HEAD"], work)
            # 分支内容以本轮产物为准：先清空工作区，再精确写入应发布的文件。
            for child in work.iterdir():
                if child.name == ".git":
                    continue
                if child.is_dir():
                    shutil.rmtree(child)
                else:
                    child.unlink()
        else:
            run(["git", "checkout", "-q", "-b", branch], work)

        for relative, source in sorted(files.items()):
            target = work / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, target)

        run(["git", "add", "-A"], work)
        if run(["git", "diff", "--cached", "--quiet"], work, check=False).returncode == 0:
            print(f"[skip] {branch}: 内容未变（{len(files)} 个文件）")
            return

        run(["git", "commit", "-q", "-m", message], work)
        if dry_run:
            print(f"[dry-run] {branch}: 会推送 {len(files)} 个文件")
            return
        run(["git", "push", "-q", "--force", "origin", f"HEAD:refs/heads/{branch}"], work)
        print(f"[push] {branch}: {len(files)} 个文件")
    finally:
        shutil.rmtree(work, ignore_errors=True)


def collect_files(
    sources: dict, output: Path
) -> tuple[dict[str, dict[str, Path]], dict[str, Path], list[str]]:
    """按 index 把要发布的文件分到各分片分支与旧全量分支。

    返回 (shard_files, legacy_files, missing)。小源按条目 file / shard
    搬一个文件；分片源条目 file 为空，逐个 part 按 part.file / part.shard
    搬。legacy 收齐全部文件（旧客户端 + 下一轮增量合并都依赖它）。
    任一被引用的文件不存在都记进 missing，调用方拒绝发布。
    """
    missing: list[str] = []
    shard_files: dict[str, dict[str, Path]] = {}
    legacy_files: dict[str, Path] = {}
    for source, entry in sorted(sources.items()):
        if not isinstance(entry, dict):
            continue
        parts = entry.get("parts")
        if isinstance(parts, list) and parts:
            targets = list(parts)
            for key in ("deltas", "retained"):
                extra = entry.get(key)
                if isinstance(extra, list):
                    targets.extend(extra)
        else:
            targets = [entry]
        for target in targets:
            if not isinstance(target, dict):
                missing.append(f"{source}:<坏 part>")
                continue
            relative = str(target.get("file") or "").strip().lstrip("/")
            file_path = output / relative
            if not relative or not file_path.is_file():
                missing.append(f"{source}:{relative or '<空>'}")
                continue
            legacy_files[relative] = file_path
            # 老索引可能还没有 shard 字段；那种文件只留在旧全量分支里。
            shard = str(target.get("shard") or "").strip()
            if shard and shard != LEGACY_BRANCH and shard != INDEX_BRANCH:
                shard_files.setdefault(shard, {})[relative] = file_path
    return shard_files, legacy_files, missing


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="发布分片后的剧集快照")
    parser.add_argument("--output", required=True, help="build_catalog_snapshot.py 的输出目录")
    parser.add_argument("--dry-run", action="store_true", help="只检查差异，不真正推送")
    args = parser.parse_args(argv)

    output = Path(args.output)
    index_path = output / "index.json"
    if not index_path.is_file():
        print(f"找不到 {index_path}", file=sys.stderr)
        return 1
    index = json.loads(index_path.read_text(encoding="utf-8"))
    sources = index.get("sources") or {}
    if not isinstance(sources, dict) or not sources:
        print("index.json 里没有站源，拒绝发布", file=sys.stderr)
        return 1

    shard_files, legacy_files, missing = collect_files(sources, output)
    legacy_files["index.json"] = index_path
    if missing:
        print("以下站源缺少快照文件，拒绝发布：" + ", ".join(missing), file=sys.stderr)
        return 1

    token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    repo = os.environ.get("GITHUB_REPOSITORY")
    if not args.dry_run and (not token or not repo):
        print("发布需要 GITHUB_TOKEN 与 GITHUB_REPOSITORY", file=sys.stderr)
        return 1
    remote = (
        f"https://x-access-token:{token}@github.com/{repo}.git"
        if token and repo
        else f"https://github.com/{repo or 'ai0by/zhenguojianTV'}.git"
    )
    message = f"chore(catalog): publish snapshots {index.get('generatedAt') or ''}".strip()

    # 1. 分片分支先上，保证索引发布时所有目标文件都已就位。
    for branch in sorted(shard_files):
        publish_branch(branch, shard_files[branch], remote, message, args.dry_run)
    # 2. 旧全量分支继续维护：旧客户端和下一轮 --merge 都依赖它。
    publish_branch(LEGACY_BRANCH, legacy_files, remote, message, args.dry_run)
    # 3. 索引分支最后上。
    publish_branch(INDEX_BRANCH, {"index.json": index_path}, remote, message, args.dry_run)

    total = sum(len(files) for files in shard_files.values())
    print(
        f"目录快照已发布：{len(sources)} 个站源，"
        f"{len(shard_files)} 个分片（共 {total} 个文件），索引分支 {INDEX_BRANCH}"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
