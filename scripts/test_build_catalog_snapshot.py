import contextlib
import gzip
import hashlib
import io
import json
import random
import tempfile
import unittest
from pathlib import Path
from unittest import mock

try:  # 加密依赖不是所有环境都有，缺了就让用例跳过而不是红一片。
    import cryptography  # noqa: F401

    HAVE_CRYPTO = True
except ImportError:  # pragma: no cover - 环境相关
    HAVE_CRYPTO = False

import build_catalog_snapshot as snapshot_module
from build_catalog_snapshot import (
    ALGORITHM,
    NONCE_SIZE,
    PART_MAX_BYTES,
    SECRET,
    assign_shards,
    build,
    decrypt,
    dedupe_items,
    derive_key,
    encrypt,
)


class CatalogSnapshotCryptoTests(unittest.TestCase):
    def test_key_derivation_is_stable_and_32_bytes(self):
        key = derive_key()
        self.assertEqual(len(key), 32)
        self.assertEqual(key, hashlib.sha256(SECRET.encode('utf-8')).digest())

    @unittest.skipUnless(HAVE_CRYPTO, '缺少 cryptography')
    def test_ciphertext_is_nonce_prefixed_and_round_trips(self):
        plain = b'{"source":"hongguo","items":[]}'
        blob = encrypt(plain)
        self.assertEqual(len(blob), NONCE_SIZE + len(plain) + 16)
        self.assertEqual(decrypt(blob), plain)

    @unittest.skipUnless(HAVE_CRYPTO, '缺少 cryptography')
    def test_encryption_is_deterministic(self):
        """同一份明文必须产出同一份密文。

        随机 nonce 会让每轮快照的 sha256 都不同，index.json 每 2 小时
        都是一版"新快照"，所有客户端于是每轮重下几 MB。这条断言就是
        把"内容没变就不该变"钉住。
        """
        plain = b'same input'
        first, second = encrypt(plain), encrypt(plain)
        self.assertEqual(first, second)
        self.assertEqual(decrypt(first), plain)
        # 不同明文的 nonce 不能撞（nonce 是明文的函数，但也不能退化成常量）。
        self.assertNotEqual(encrypt(b'other input')[:NONCE_SIZE], first[:NONCE_SIZE])


@unittest.skipUnless(HAVE_CRYPTO, '缺少 cryptography')
class CatalogSnapshotBuildTests(unittest.TestCase):
    def _dump(self, directory: Path, source: str, items: list[dict], truncated: bool = False, pages: int = 0, replace: bool = False) -> None:
        payload = {'source': source, 'generatedAt': '2026-11-02T02:00:00Z', 'items': items}
        if truncated:
            payload['truncated'] = True
            payload['pages'] = pages
        if replace:
            payload['replace'] = True
        (directory / f'{source}.json').write_text(
            json.dumps(payload, ensure_ascii=False),
            encoding='utf-8',
        )

    def test_build_writes_encrypted_files_and_matching_index(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(
                incoming,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '甲'}, {'id': '', 'title': '脏数据'}],
            )
            index = build(incoming, output)
            self.assertEqual(index['version'], 2)
            self.assertEqual(index['algorithm'], ALGORITHM)
            # generatedAt 由脚本自己生成（不再取 dump 里的时间戳 —— 那个每轮都变，
            # 会让"内容没变就不发新版"失效）。
            self.assertRegex(index['generatedAt'], r'^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$')
            self.assertEqual(len(index['digest']), 64)
            entry = index['sources']['hongguo']
            # 缺 id 的脏数据必须被剔掉，否则 App 侧会灌进一条空剧。
            self.assertEqual(entry['count'], 1)
            # 密文里不能残留时间戳（否则确定性 nonce 也救不回来）。
            blob = (output / entry['file']).read_bytes()
            self.assertEqual(hashlib.sha256(blob).hexdigest(), entry['sha256'])
            payload = json.loads(decrypt(blob))
            self.assertEqual(payload['source'], 'hongguo')
            self.assertNotIn('generatedAt', payload)
            self.assertEqual(len(payload['items']), 1)
            # 索引必须真的落盘（CI 直接提交这个文件）。
            on_disk = json.loads((output / 'index.json').read_text(encoding='utf-8'))
            self.assertEqual(on_disk['sources']['hongguo']['sha256'], entry['sha256'])

    def test_build_deduplicates_repeated_ids_in_a_dump(self):
        """同一份 dump 里出现重复 id 时，快照里只能留一条。

        导出工具本来就会按 id 去重，但它是这条链路上最容易回归的一环；
        快照一旦带重复 id，客户端按 id 合并只会互相覆盖字段，列表里还会
        出现两张一样的卡 —— 所以发布前必须再收一遍。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(
                incoming,
                'hongguo',
                [
                    {'id': 'hongguo:1', 'title': '甲'},
                    {'id': 'hongguo:2', 'title': '乙'},
                    {'id': 'hongguo:1', 'title': '甲的重复'},
                ],
            )
            index = build(incoming, output)
            self.assertEqual(index['sources']['hongguo']['count'], 2)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            ids = [item['id'] for item in payload['items']]
            self.assertEqual(ids, ['hongguo:1', 'hongguo:2'])
            # 先出现的那条胜出（顺序也保持稳定，才谈得上"内容不变就不发新版"）。
            self.assertEqual(payload['items'][0]['title'], '甲')

    def test_dedupe_items_drops_malformed_ids(self):
        """只有前缀没有尾巴、或根本没有前缀的 id 必须丢掉。

        这种条目在 App 里既解析不出站源（点开黑屏），也没有稳定的去重键 ——
        发出去就是一张点不开的卡。
        """
        items = [
            {'id': 'hongguo:1'},
            {'id': 'hongguo:'},
            {'id': 'hongguo:   '},
            {'id': 'no-prefix'},
        ]
        buffer = io.StringIO()
        with contextlib.redirect_stderr(buffer):
            kept = dedupe_items('hongguo', items)
        self.assertEqual([item['id'] for item in kept], ['hongguo:1'])
        self.assertIn('id 不完整', buffer.getvalue())

    def test_dedupe_items_flags_foreign_prefix(self):
        """id 前缀属于别的站源时只告警、不丢数据 —— 丢掉会让用户少剧。"""
        items = [
            {'id': 'hongguo:1'},
            {'id': 'yeguo:1'},
            {'id': ''},
            {'id': 'hongguo:1'},
        ]
        buffer = io.StringIO()
        with contextlib.redirect_stderr(buffer):
            kept = dedupe_items('hongguo', items)
        self.assertEqual([item['id'] for item in kept], ['hongguo:1', 'yeguo:1'])
        output = buffer.getvalue()
        self.assertIn('重复 id', output)
        self.assertIn('前缀不是本战源', output)

    def test_dedupe_items_merges_same_title_and_play_across_ids(self):
        """同一部片不同 id（标题+播放地址相同）合并为一条，并把分类名并入 tags。"""
        items = [
            {
                'id': 'shayu:101',
                'title': '我的老板是女帝',
                'category': '中文字幕',
                'playUrl': '第1集$https://cdn.example.com/101/1.m3u8?token=a',
                'cover': 'https://img.example.com/101.jpg',
            },
            {
                'id': 'shayu:202',
                'title': ' 我的老板是女帝 ',
                'category': '都市爽文',
                'playUrl': '第1集$https://cdn.example.com/101/1.m3u8?token=b',
            },
            {
                'id': 'shayu:303',
                'title': '另一部',
                'category': '中文字幕',
                'playUrl': '第1集$https://cdn.example.com/303/1.m3u8',
            },
        ]
        buffer = io.StringIO()
        with contextlib.redirect_stderr(buffer):
            kept = dedupe_items('shayu', items)
        self.assertEqual([item['id'] for item in kept], ['shayu:101', 'shayu:303'])
        self.assertEqual(kept[0]['category'], '中文字幕')
        self.assertEqual(kept[0]['tags'], ['都市爽文'])
        self.assertIn('同片不同 id', buffer.getvalue())

    def test_dedupe_items_keeps_same_title_with_different_play(self):
        """同名但播放地址不同（不同版本/不同片）必须都保留，不能误杀。"""
        items = [
            {
                'id': 'shayu:1',
                'title': '同名短剧',
                'category': '中文字幕',
                'playUrl': '第1集$https://cdn.example.com/a/1.m3u8',
            },
            {
                'id': 'shayu:2',
                'title': '同名短剧',
                'category': '中文字幕',
                'playUrl': '第1集$https://cdn.example.com/b/1.m3u8',
            },
        ]
        kept = dedupe_items('shayu', items)
        self.assertEqual([item['id'] for item in kept], ['shayu:1', 'shayu:2'])
        self.assertNotIn('tags', kept[0])

    def test_dedupe_items_business_key_is_idempotent(self):
        items = [
            {
                'id': 'shayu:1',
                'title': '剧名',
                'category': '分类A',
                'playUrl': '第1集$https://cdn.example.com/x/1.m3u8',
            },
            {
                'id': 'shayu:2',
                'title': '剧名',
                'category': '分类B',
                'playUrl': '第1集$https://cdn.example.com/x/1.m3u8',
            },
        ]
        once = dedupe_items('shayu', items)
        twice = dedupe_items('shayu', once)
        self.assertEqual(once, twice)

    def test_unchanged_content_keeps_generated_at(self):
        """内容没变时不许换 generatedAt —— 客户端靠它判断要不要重新下载。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(incoming, 'hongguo', [{'id': 'hongguo:1', 'title': '甲'}])
            first = build(incoming, output)
            # 同一份 dump 再跑一遍：索引必须逐字节一致（CI 的 `git diff --cached`
            # 靠这个判断"没有变化就跳过提交"）。
            before = (output / 'index.json').read_bytes()
            second = build(incoming, output)
            self.assertEqual(second['generatedAt'], first['generatedAt'])
            self.assertEqual(second['digest'], first['digest'])
            self.assertEqual((output / 'index.json').read_bytes(), before)

            # 把上一版的 generatedAt 改成一个明显不是"现在"的值（digest 不动）。
            # 内容再跑一遍时如果还是这个值，说明确实是"沿用"而不是"重新生成"。
            on_disk = json.loads((output / 'index.json').read_text(encoding='utf-8'))
            on_disk['generatedAt'] = '2020-01-01T00:00:00Z'
            (output / 'index.json').write_text(
                json.dumps(on_disk, ensure_ascii=False, indent=2, sort_keys=True) + '\n',
                encoding='utf-8',
            )
            third = build(incoming, output)
            self.assertEqual(third['generatedAt'], '2020-01-01T00:00:00Z')

            # 内容真变了就必须换新时间戳。
            self._dump(
                incoming,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '甲'}, {'id': 'hongguo:2', 'title': '乙'}],
            )
            fourth = build(incoming, output)
            self.assertNotEqual(fourth['digest'], first['digest'])
            self.assertNotEqual(fourth['generatedAt'], '2020-01-01T00:00:00Z')

    def test_build_skips_sources_without_items(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(incoming, 'empty', [])
            self._dump(incoming, 'broken', [{'title': '没有 id'}])
            index = build(incoming, output)
            self.assertEqual(index['sources'], {})
            self.assertFalse((output / 'sources').exists() and any((output / 'sources').iterdir()))

    def test_second_run_keeps_sources_it_could_not_fetch(self):
        """CI 跑在境外，某一轮抓不到某个站源时不能把它从快照里抹掉。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'hongguo', [{'id': 'hongguo:1', 'title': '甲'}])
            self._dump(first, 'yeguo', [{'id': 'yeguo:9', 'title': '乙'}])
            build(first, output)
            # 第二轮只有 hongguo 抓到。
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hongguo', [{'id': 'hongguo:2', 'title': '丙'}])
            index = build(second, output)
            self.assertEqual(set(index['sources']), {'hongguo', 'yeguo'})
            self.assertEqual(index['sources']['yeguo']['count'], 1)
            self.assertTrue((output / index['sources']['yeguo']['file']).is_file())

    def test_merge_appends_previous_items_after_fresh_ones(self):
        """增量模式：只翻前几页也不会把后面的剧丢掉。

        这是 0.8.20 的核心：站点风控受不了每 2 小时整站翻 60 页，于是定时
        任务只翻 3 页，剩下的靠上一轮快照补。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            full = root / 'full'
            full.mkdir()
            self._dump(
                full,
                'hongguo',
                [
                    {'id': 'hongguo:1', 'title': '甲'},
                    {'id': 'hongguo:2', 'title': '乙'},
                    {'id': 'hongguo:3', 'title': '丙'},
                ],
            )
            build(full, output)
            # 增量轮：只抓到一部新剧（真实场景里是新上架的排在最前面）。
            fresh = root / 'fresh'
            fresh.mkdir()
            self._dump(fresh, 'hongguo', [{'id': 'hongguo:4', 'title': '丁'}])
            index = build(fresh, output, merge=True)
            self.assertEqual(index['sources']['hongguo']['count'], 4)
            blob = (output / index['sources']['hongguo']['file']).read_bytes()
            payload = json.loads(decrypt(blob))
            # 新剧在前，老剧按原顺序跟在后面。
            self.assertEqual(
                [item['id'] for item in payload['items']],
                ['hongguo:4', 'hongguo:1', 'hongguo:2', 'hongguo:3'],
            )

    def test_merge_deduplicates_by_id_and_prefers_fresh_fields(self):
        """同一部剧两轮都有时只留一份，且用本轮抓到的字段（标题可能改过）。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(
                first,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '旧标题'}, {'id': 'hongguo:2', 'title': '乙'}],
            )
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hongguo', [{'id': 'hongguo:1', 'title': '新标题'}])
            index = build(second, output, merge=True)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            self.assertEqual([item['id'] for item in payload['items']], ['hongguo:1', 'hongguo:2'])
            self.assertEqual(payload['items'][0]['title'], '新标题')
            self.assertEqual(index['sources']['hongguo']['count'], 2)

    def test_merge_is_byte_stable_across_runs(self):
        """同一份输入连跑两遍，增量产物必须逐字节一致。

        否则 digest 每 6 小时都变 → 所有客户端每轮重下几 MB，
        0.8.19 的"内容不变就不发新版"直接作废。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            full = root / 'full'
            full.mkdir()
            self._dump(
                full,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '甲'}, {'id': 'hongguo:2', 'title': '乙'}],
            )
            build(full, output)
            fresh = root / 'fresh'
            fresh.mkdir()
            self._dump(fresh, 'hongguo', [{'id': 'hongguo:3', 'title': '丙'}])
            first = build(fresh, output, merge=True)
            before = (output / 'index.json').read_bytes()
            second = build(fresh, output, merge=True)
            self.assertEqual(second['digest'], first['digest'])
            self.assertEqual(second['generatedAt'], first['generatedAt'])
            self.assertEqual((output / 'index.json').read_bytes(), before)
            self.assertEqual(second['sources']['hongguo']['count'], 3)

    def test_full_mode_replaces_instead_of_merging(self):
        """全量模式必须真的全量：抓到的就是全部，不许把上一轮的残留带进来。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(
                first,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '甲'}, {'id': 'hongguo:2', 'title': '乙'}],
            )
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hongguo', [{'id': 'hongguo:9', 'title': '新'}])
            index = build(second, output, merge=False)
            self.assertEqual(index['sources']['hongguo']['count'], 1)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            self.assertEqual([item['id'] for item in payload['items']], ['hongguo:9'])

    def test_full_mode_keeps_previous_when_fresh_only_repeats_old_items(self):
        """全量轮一条新剧都没抓到 → 判定为接口截断，保留上一轮。

        红果的 App 分类接口同一天四轮分别给 1331 / 2803 / 3217 / 3595 条，
        两两交集才一千多 —— 每次都说"翻到底了"，其实是不同子集。如果哪一轮
        碰巧只吐了一个小子集，全量模式就会把 2000 部的站源缩成几十部，
        用户那边本机反而比远端多。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(
                first,
                'hongguo',
                [{'id': 'hongguo:1', 'title': '甲'}, {'id': 'hongguo:2', 'title': '乙'}],
            )
            build(first, output)
            second = root / 'second'
            second.mkdir()
            # 只抓到上一轮就有的那部，没有任何新剧。
            self._dump(second, 'hongguo', [{'id': 'hongguo:2', 'title': '乙'}])
            index = build(second, output, merge=False)
            self.assertEqual(index['sources']['hongguo']['count'], 2)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            self.assertEqual([item['id'] for item in payload['items']], ['hongguo:2', 'hongguo:1'])

    def test_replace_dump_overrides_subset_and_truncated_keep(self):
        # 手动全量指定站源清残留：新结果全是旧 ID 且 truncated 也直接覆盖。
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'; first.mkdir()
            self._dump(first, '51duanju', [{'id': '51duanju:1'}, {'id': '51duanju:2'}])
            build(first, output)
            second = root / 'second'; second.mkdir()
            self._dump(second, '51duanju', [{'id': '51duanju:2'}], truncated=True, pages=9, replace=True)
            index = build(second, output, merge=False)
            self.assertEqual(index['sources']['51duanju']['count'], 1)
            self.assertTrue(index['sources']['51duanju'].get('truncated'))

    def test_replace_ignored_in_merge_mode(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'; first.mkdir()
            self._dump(first, '51duanju', [{'id': '51duanju:1'}, {'id': '51duanju:2'}])
            build(first, output)
            second = root / 'second'; second.mkdir()
            self._dump(second, '51duanju', [{'id': '51duanju:2'}], replace=True)
            index = build(second, output, merge=True)
            self.assertEqual(index['sources']['51duanju']['count'], 2)

    def test_full_mode_allows_genuine_shrink(self):
        """真·缩水（有新剧、老剧下架）照旧按本轮写，别被截断保护挡住。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(
                first,
                'hongguo',
                [
                    {'id': 'hongguo:1', 'title': '甲'},
                    {'id': 'hongguo:2', 'title': '乙'},
                    {'id': 'hongguo:3', 'title': '丙'},
                ],
            )
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hongguo', [{'id': 'hongguo:3', 'title': '丙'}, {'id': 'hongguo:4', 'title': '新'}])
            index = build(second, output, merge=False)
            self.assertEqual(index['sources']['hongguo']['count'], 2)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            self.assertEqual([item['id'] for item in payload['items']], ['hongguo:3', 'hongguo:4'])

    def test_merge_falls_back_when_previous_file_is_corrupt(self):
        """上一轮快照解不开时只降级成"本轮抓到的"，不能让整轮崩掉。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'hongguo', [{'id': 'hongguo:1', 'title': '甲'}])
            build(first, output)
            (output / 'sources/hongguo.json.enc').write_bytes(b'not a ciphertext')
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hongguo', [{'id': 'hongguo:2', 'title': '乙'}])
            index = build(second, output, merge=True)
            self.assertEqual(index['sources']['hongguo']['count'], 1)
            payload = json.loads(decrypt((output / index['sources']['hongguo']['file']).read_bytes()))
            self.assertEqual([item['id'] for item in payload['items']], ['hongguo:2'])

    def test_truncated_dump_does_not_shrink_snapshot(self):
        """截断的 dump 不许覆盖更全的旧快照（0.8.24）。

        这是"手机端比远端全"的主因：网果在境外 runner 恒 403，快照只能靠
        国内手工 dump；那次用了 `-pages 1600` 而站点有 2116 页，写进快照的
        是 38349 条（真实 50767 条）。旧逻辑只看"有没有新剧"，截断的 dump
        一旦带上没见过的 id 就会被当成完整结果写进去。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            # 上一轮：全量 5 条。
            self._dump(first, 'wangguo', [{'id': f'wangguo:{n}', 'title': f'剧{n}'} for n in range(1, 6)])
            build(first, output)
            second = root / 'second'
            second.mkdir()
            # 本轮：撞到翻页上限，只有 2 条（且带一个新 id 7，旧逻辑会当成"有新增"）。
            self._dump(second, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}, {'id': 'wangguo:7', 'title': '剧7'}],
                       truncated=True, pages=1600)
            index = build(second, output, merge=False)
            # 必须保留上一轮的 5 条，而不是缩成 2 条。
            self.assertEqual(index['sources']['wangguo']['count'], 5)
            payload = json.loads(decrypt((output / index['sources']['wangguo']['file']).read_bytes()))
            self.assertEqual(len(payload['items']), 5)

    def test_truncated_dump_replaces_when_it_is_larger(self):
        """截断但条数更多时仍按本轮写 —— 只要比旧的更全就换。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}])
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'wangguo', [{'id': f'wangguo:{n}', 'title': f'剧{n}'} for n in range(1, 4)],
                       truncated=True, pages=1600)
            index = build(second, output, merge=False)
            self.assertEqual(index['sources']['wangguo']['count'], 3)

    def test_truncated_flag_is_persisted_and_inherited(self):
        """截断标记要写进 index，并在本轮没产出时继续挂着。

        网果这类站源永远抓不全：标记丢了，运维就再也看不出哪个站源残缺，
        下一轮沿用这份文件时也丢了"它不完整"这个事实。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}], truncated=True, pages=1600)
            index = build(first, output)
            self.assertTrue(index['sources']['wangguo'].get('truncated'))

            # 第二轮完全没产出（境外 403），标记必须继承下来。
            empty = root / 'empty'
            empty.mkdir()
            index = build(empty, output, merge=True)
            self.assertTrue(index['sources']['wangguo'].get('truncated'))
            self.assertEqual(index['sources']['wangguo']['count'], 1)

    def test_complete_dump_clears_truncated_flag(self):
        """真的抓全了就该把标记摘掉，否则它会永远挂着误导人。"""
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}], truncated=True, pages=1600)
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}, {'id': 'wangguo:2', 'title': '剧2'}])
            index = build(second, output, merge=False)
            self.assertFalse(index['sources']['wangguo'].get('truncated'))

    def test_incremental_partial_dump_does_not_mark_healthy_source(self):
        """增量只翻 3 页必然撞上限，不该把健康源也标成残缺（2026-11-10）。

        `catalogdump -pages 3` 下每个站源都会回 `truncated=True`，但增量有
        `--merge` 拿上一轮全量按 id 补齐，并不残缺。照搬进 index 的话，
        十几个能抓的源会永远挂着 True，运维再也分不出真正残缺的境外 403 源。
        增量模式应沿用上一版标记：健康的继续健康，真残血继续挂着。
        """
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(first, 'hema', [{'id': 'hema:1', 'title': '剧1'}])
            build(first, output)
            second = root / 'second'
            second.mkdir()
            self._dump(second, 'hema', [{'id': 'hema:2', 'title': '剧2'}],
                       truncated=True, pages=3)
            index = build(second, output, merge=True)
            self.assertFalse(index['sources']['hema'].get('truncated'))
            # 标记归标记，合并照旧生效：上一轮的剧不能丢。
            self.assertEqual(index['sources']['hema']['count'], 2)

            # 上一版确实残血的源，即使本轮增量产出了，标记也继续挂着。
            third = root / 'third'
            third.mkdir()
            self._dump(third, 'wangguo', [{'id': 'wangguo:1', 'title': '剧1'}],
                       truncated=True, pages=1600)
            build(third, output, merge=False)
            fourth = root / 'fourth'
            fourth.mkdir()
            self._dump(fourth, 'wangguo', [{'id': 'wangguo:2', 'title': '剧2'}],
                       truncated=True, pages=3)
            index = build(fourth, output, merge=True)
            self.assertTrue(index['sources']['wangguo'].get('truncated'))
            self.assertEqual(index['sources']['wangguo']['count'], 2)


@unittest.skipUnless(HAVE_CRYPTO, '缺少 cryptography')
class CatalogSnapshotPartedTests(unittest.TestCase):
    """index version=2 大源分片 + gzip（小源旧单文件格式不变）。"""

    def _dump(self, directory: Path, source: str, items: list[dict]) -> None:
        payload = {'source': source, 'generatedAt': '2026-12-26T00:00:00Z', 'items': items}
        (directory / f'{source}.json').write_text(
            json.dumps(payload, ensure_ascii=False), encoding='utf-8'
        )

    def _read_part(self, output: Path, part: dict) -> dict:
        blob = (output / part['file']).read_bytes()
        self.assertEqual(hashlib.sha256(blob).hexdigest(), part['sha256'])
        self.assertEqual(len(blob), part['size'])
        gzipped = decrypt(blob)
        self.assertEqual(gzipped[:2], b'\x1f\x8b')
        self.assertEqual(gzipped[4:8], b'\x00\x00\x00\x00')  # gzip mtime=0 确定性
        return json.loads(gzip.decompress(gzipped))

    def test_forced_source_is_parted_by_category_and_round_trips(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(
                incoming,
                'senlin',
                [
                    {
                        'id': 'senlin:1',
                        'title': '甲',
                        'category': '国产',
                        'description': '简介甲',
                        'episodes': [{'name': '第1集', 'url': 'https://cdn.test/1.m3u8'}],
                    },
                    {'id': 'senlin:2', 'title': '乙', 'category': '欧美'},
                    {'id': 'senlin:3', 'title': '丙', 'category': '国产'},
                    {'id': 'senlin:4', 'title': '丁'},
                ],
            )
            index = build(incoming, output)
            self.assertEqual(index['version'], 2)
            entry = index['sources']['senlin']
            self.assertEqual(
                set(entry),
                {'file', 'sha256', 'count', 'size', 'encoding', 'parts', 'baseGeneratedAt'},
            )
            self.assertEqual(entry['file'], '')  # 旧客户端跳过不崩
            self.assertEqual(entry['encoding'], 'gzip')
            self.assertEqual(entry['count'], 4)
            self.assertEqual(entry['size'], sum(p['size'] for p in entry['parts']))
            self.assertEqual(
                entry['sha256'],
                hashlib.sha256(
                    ''.join(p['sha256'] for p in entry['parts']).encode('utf-8')
                ).hexdigest(),
            )
            self.assertFalse((output / 'sources/senlin.json.enc').exists())
            # 按分类分组（组序=首次出现），组内原顺序，无分类归「全部」。
            self.assertEqual([p['label'] for p in entry['parts']], ['国产', '欧美', '全部'])
            self.assertEqual([p['id'] for p in entry['parts']], ['p001', 'p002', 'p003'])
            self.assertEqual([p['count'] for p in entry['parts']], [2, 1, 1])
            for part in entry['parts']:
                self.assertEqual(
                    set(part),
                    {'id', 'label', 'file', 'shard', 'sha256', 'count', 'size', 'encoding'},
                )
                self.assertEqual(part['file'], f"sources/senlin/{part['id']}.json.enc")
                self.assertTrue(part['shard'].startswith('catalog-s'))
                self.assertEqual(part['encoding'], 'gzip')
                payload = self._read_part(output, part)
                self.assertEqual(payload['source'], 'senlin')
                self.assertEqual(payload['part'], part['id'])
                self.assertEqual(payload['label'], part['label'])
                self.assertEqual(len(payload['items']), part['count'])
            first = self._read_part(output, entry['parts'][0])
            self.assertEqual([i['id'] for i in first['items']], ['senlin:1', 'senlin:3'])
            # 简介 + 分集原样保留，不删字段。
            self.assertEqual(first['items'][0]['description'], '简介甲')
            self.assertEqual(
                first['items'][0]['episodes'],
                [{'name': '第1集', 'url': 'https://cdn.test/1.m3u8'}],
            )
            # 同一份输入再跑一遍，index 逐字节不变。
            before = (output / 'index.json').read_bytes()
            build(incoming, output)
            self.assertEqual((output / 'index.json').read_bytes(), before)

    def test_small_source_keeps_legacy_single_file_format(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            self._dump(incoming, 'hongguo', [{'id': 'hongguo:1', 'title': '甲', 'category': '短剧'}])
            index = build(incoming, output)
            entry = index['sources']['hongguo']
            self.assertEqual(set(entry), {'file', 'sha256', 'count', 'shard'})
            self.assertEqual(entry['file'], 'sources/hongguo.json.enc')
            payload = json.loads(decrypt((output / entry['file']).read_bytes()))
            self.assertEqual(payload['items'][0]['id'], 'hongguo:1')

    def test_plain_over_24mib_is_parted_even_for_unlisted_source(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            items = [
                {
                    'id': f'bigsource:{n}',
                    'category': '甲类' if n < 13 else '乙类',
                    'description': 'x' * 1_000_000,
                }
                for n in range(26)
            ]
            self._dump(incoming, 'bigsource', items)
            index = build(incoming, output)
            entry = index['sources']['bigsource']
            self.assertEqual(entry['file'], '')
            self.assertEqual(entry['count'], 26)
            self.assertEqual([p['label'] for p in entry['parts']], ['甲类', '乙类'])
            recovered = []
            for part in entry['parts']:
                recovered.extend(self._read_part(output, part)['items'])
            self.assertEqual(len(recovered), 26)
            self.assertEqual(len(recovered[0]['description']), 1_000_000)

    def test_part_size_cap_by_recursive_halving(self):
        self.assertEqual(PART_MAX_BYTES, 10 << 20)
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            incoming, output = root / 'in', root / 'out'
            incoming.mkdir()
            rng = random.Random(7)
            items = [
                {
                    'id': f'senlin:{n}',
                    'category': '国产',
                    # 十六进制随机串基本压不动，逼递归对半切真正生效。
                    'description': rng.randbytes(30_000).hex(),
                }
                for n in range(40)
            ]
            self._dump(incoming, 'senlin', items)
            with mock.patch.object(snapshot_module, 'PART_MAX_BYTES', 64 << 10), mock.patch.object(
                snapshot_module, 'PART_PLAIN_TARGET_BYTES', 1 << 30
            ):
                index = build(incoming, output)
            entry = index['sources']['senlin']
            self.assertGreater(len(entry['parts']), 4)
            for part in entry['parts']:
                self.assertLessEqual(part['size'], 64 << 10)
            recovered = []
            for part in entry['parts']:
                recovered.extend(i['id'] for i in self._read_part(output, part)['items'])
            self.assertEqual(recovered, [f'senlin:{n}' for n in range(40)])

    def test_previous_parts_carried_and_merge_reads_them_back(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            first = root / 'first'
            first.mkdir()
            self._dump(
                first,
                'taohua',
                [
                    {'id': 'taohua:1', 'category': '国产'},
                    {'id': 'taohua:2', 'category': '欧美'},
                    {'id': 'taohua:3', 'category': '国产'},
                ],
            )
            index = build(first, output)
            part_shas = [p['sha256'] for p in index['sources']['taohua']['parts']]
            # 本轮未产出：parts 清单原样沿用，digest 不变。
            empty = root / 'empty'
            empty.mkdir()
            carried = build(empty, output, merge=True)
            self.assertEqual(carried['digest'], index['digest'])
            self.assertEqual(carried['sources']['taohua']['count'], 3)
            self.assertEqual(
                [p['sha256'] for p in carried['sources']['taohua']['parts']], part_shas
            )
            # 增量 merge 能读回全部分片 items 再补齐。
            fresh = root / 'fresh'
            fresh.mkdir()
            self._dump(fresh, 'taohua', [{'id': 'taohua:4', 'category': '国产'}])
            merged = build(fresh, output, merge=True)
            entry = merged['sources']['taohua']
            self.assertEqual(entry['count'], 4)
            recovered = set()
            for part in entry['parts']:
                recovered.update(i['id'] for i in self._read_part(output, part)['items'])
            self.assertEqual(recovered, {'taohua:1', 'taohua:2', 'taohua:3', 'taohua:4'})
            # 缺一片文件时整源不沿用，不发残缺清单。
            (output / entry['parts'][0]['file']).unlink()
            dropped = build(empty, output, merge=True)
            self.assertNotIn('taohua', dropped['sources'])

    def test_assign_shards_caps_branch_size_and_backfills_parts(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)
            entries = {
                'senlin': {
                    'file': '',
                    'sha256': 'x',
                    'count': 3,
                    'size': 180,
                    'encoding': 'gzip',
                    'parts': [
                        {'id': f'p00{n}', 'label': '全部',
                         'file': f'sources/senlin/p00{n}.json.enc', 'shard': '',
                         'sha256': 'y', 'count': 1, 'size': 60, 'encoding': 'gzip'}
                        for n in (1, 2, 3)
                    ],
                },
                'hongguo': {'file': 'sources/hongguo.json.enc', 'sha256': 'z', 'count': 1},
            }
            for part in entries['senlin']['parts']:
                path = output / part['file']
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b'x' * 60)
            (output / 'sources/hongguo.json.enc').write_bytes(b'x' * 10)
            with mock.patch.object(snapshot_module, 'SHARD_MAX_BYTES', 100):
                assignment = assign_shards(entries, output)
            totals: dict[str, int] = {}
            for file, branch in assignment.items():
                totals[branch] = totals.get(branch, 0) + (output / file).stat().st_size
            self.assertTrue(all(total <= 100 for total in totals.values()))
            self.assertNotIn('shard', entries['senlin'])
            for part in entries['senlin']['parts']:
                self.assertEqual(part['shard'], assignment[part['file']])
            self.assertEqual(
                entries['hongguo']['shard'], assignment['sources/hongguo.json.enc']
            )


@unittest.skipUnless(HAVE_CRYPTO, '缺少 cryptography')
class CatalogSnapshotDeltaTests(unittest.TestCase):
    """增量片叠加：基础片冻结、只产 delta、超阈值 compaction。"""

    def _dump(self, directory: Path, source: str, items: list[dict]) -> None:
        directory.mkdir(parents=True, exist_ok=True)
        payload = {'source': source, 'generatedAt': '2027-01-02T00:00:00Z', 'items': items}
        (directory / f'{source}.json').write_text(
            json.dumps(payload, ensure_ascii=False), encoding='utf-8'
        )

    def _items(self, start: int, count: int, title: str = '剧') -> list[dict]:
        return [
            {'id': f'senlin:{n}', 'title': f'{title}{n}', 'category': '国产'}
            for n in range(start, start + count)
        ]

    def test_incremental_rounds_only_produce_delta(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            self._dump(root / 'full', 'senlin', self._items(1, 100))
            index = build(root / 'full', output)
            base = index['sources']['senlin']
            base_shas = [p['sha256'] for p in base['parts']]
            self.assertNotIn('deltas', base)

            # 第一轮增量：2 条新剧 + 1 条改名，基础片 sha 不变、只多一个 delta。
            fresh = self._items(101, 2) + [
                {'id': 'senlin:1', 'title': '改名1', 'category': '国产'}
            ]
            self._dump(root / 'inc1', 'senlin', fresh)
            index = build(root / 'inc1', output, merge=True)
            entry = index['sources']['senlin']
            self.assertEqual([p['sha256'] for p in entry['parts']], base_shas)
            self.assertEqual(entry['count'], 102)
            self.assertEqual(len(entry['deltas']), 1)
            delta = entry['deltas'][0]
            self.assertEqual(delta['count'], 3)
            self.assertEqual(delta['baseGeneratedAt'], entry['baseGeneratedAt'])
            self.assertTrue(delta['shard'].startswith('catalog-s'))
            payload = json.loads(
                gzip.decompress(decrypt((output / delta['file']).read_bytes()))
            )
            self.assertEqual(
                [i['id'] for i in payload['items']],
                ['senlin:101', 'senlin:102', 'senlin:1'],
            )

            # 第二轮增量：链上再叠一个 delta，上一轮的 delta 文件不重写。
            first_delta_bytes = (output / delta['file']).read_bytes()
            self._dump(root / 'inc2', 'senlin', self._items(103, 1))
            index = build(root / 'inc2', output, merge=True)
            entry = index['sources']['senlin']
            self.assertEqual(len(entry['deltas']), 2)
            self.assertEqual(entry['count'], 103)
            self.assertEqual(
                (output / entry['deltas'][0]['file']).read_bytes(), first_delta_bytes
            )

            # 无变化轮次不产空 delta，digest 不变。
            self._dump(root / 'inc3', 'senlin', self._items(103, 1))
            again = build(root / 'inc3', output, merge=True)
            self.assertEqual(again['digest'], index['digest'])
            self.assertEqual(len(again['sources']['senlin']['deltas']), 2)

    def test_delta_over_threshold_triggers_compaction(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / 'out'
            self._dump(root / 'full', 'senlin', self._items(1, 100))
            build(root / 'full', output)
            self._dump(root / 'inc1', 'senlin', self._items(101, 5))
            index = build(root / 'inc1', output, merge=True)
            self.assertEqual(len(index['sources']['senlin']['deltas']), 1)
            old_delta_file = index['sources']['senlin']['deltas'][0]['file']

            # 累计 5+6=11 > 基础 100 的 10%，本轮 compaction 整源重切分。
            self._dump(root / 'inc2', 'senlin', self._items(106, 6))
            index = build(root / 'inc2', output, merge=True)
            entry = index['sources']['senlin']
            self.assertNotIn('deltas', entry)
            self.assertEqual(entry['count'], 111)
            recovered = set()
            for part in entry['parts']:
                payload = json.loads(
                    gzip.decompress(decrypt((output / part['file']).read_bytes()))
                )
                recovered.update(i['id'] for i in payload['items'])
            self.assertEqual(len(recovered), 111)
            # 旧 delta 保留一代防 CDN 滞后拼版。
            self.assertTrue((output / old_delta_file).is_file())
            self.assertEqual(
                [r['file'] for r in entry.get('retained') or []], [old_delta_file]
            )


if __name__ == '__main__':
    unittest.main()
