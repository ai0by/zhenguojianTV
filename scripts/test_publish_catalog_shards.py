import tempfile
import unittest
from pathlib import Path

from publish_catalog_shards import collect_files


class CollectFilesTests(unittest.TestCase):
    def test_parted_source_files_go_to_part_shards_and_legacy(self):
        """分片源按 part.file / part.shard 逐个搬运，legacy 收齐全部。"""
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)
            for relative in (
                'sources/hongguo.json.enc',
                'sources/senlin/p001.json.enc',
                'sources/senlin/p002.json.enc',
            ):
                path = output / relative
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b'x')
            sources = {
                'hongguo': {
                    'file': 'sources/hongguo.json.enc',
                    'sha256': 'a',
                    'count': 1,
                    'shard': 'catalog-s1',
                },
                'senlin': {
                    'file': '',
                    'sha256': 'b',
                    'count': 2,
                    'size': 2,
                    'encoding': 'gzip',
                    'parts': [
                        {
                            'id': 'p001',
                            'label': '国产',
                            'file': 'sources/senlin/p001.json.enc',
                            'shard': 'catalog-s1',
                            'sha256': 'c',
                            'count': 1,
                            'size': 1,
                            'encoding': 'gzip',
                        },
                        {
                            'id': 'p002',
                            'label': '欧美',
                            'file': 'sources/senlin/p002.json.enc',
                            'shard': 'catalog-s2',
                            'sha256': 'd',
                            'count': 1,
                            'size': 1,
                            'encoding': 'gzip',
                        },
                    ],
                },
            }
            shard_files, legacy_files, missing = collect_files(sources, output)
            self.assertEqual(missing, [])
            self.assertEqual(
                set(shard_files['catalog-s1']),
                {'sources/hongguo.json.enc', 'sources/senlin/p001.json.enc'},
            )
            self.assertEqual(set(shard_files['catalog-s2']), {'sources/senlin/p002.json.enc'})
            self.assertEqual(
                set(legacy_files),
                {
                    'sources/hongguo.json.enc',
                    'sources/senlin/p001.json.enc',
                    'sources/senlin/p002.json.enc',
                },
            )

    def test_missing_part_file_is_reported(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary)
            sources = {
                'senlin': {
                    'file': '',
                    'parts': [
                        {'id': 'p001', 'file': 'sources/senlin/p001.json.enc',
                         'shard': 'catalog-s1'}
                    ],
                }
            }
            _shard_files, _legacy_files, missing = collect_files(sources, output)
            self.assertEqual(missing, ['senlin:sources/senlin/p001.json.enc'])


if __name__ == '__main__':
    unittest.main()
