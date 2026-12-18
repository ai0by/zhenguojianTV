import 'package:duanju_app/catalog_sort.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';

Drama _drama(String id, {List<String> tags = const [], String title = '合成剧'}) =>
    Drama(id: id, source: 'hongguo', title: title, tags: tags);

void main() {
  group('CatalogView 标签筛选（0.9.0）', () {
    test('tags 往返 JSON：排序去重、忽略空串', () {
      const view = CatalogView(tags: {'逆袭', '甜宠'});
      final json = view.toJson();
      expect(json['tags'], ['甜宠', '逆袭']);
      final restored = CatalogView.fromJson(json);
      expect(restored.tags, {'甜宠', '逆袭'});
    });

    test('fromJson 容忍旧存档 / 脏数据', () {
      // 0.9.0 之前没有 tags 字段，读出来必须是空集而不是报错。
      expect(CatalogView.fromJson(const {}).tags, isEmpty);
      expect(
        CatalogView.fromJson(const {
          'tags': ['甜宠', ' ', '', 12, '甜宠'],
        }).tags,
        {'甜宠'},
      );
    });

    test('copyWith 能单独替换 tags', () {
      const view = CatalogView(sort: CatalogSort.heat, tags: {'甜宠'});
      final next = view.copyWith(tags: {'逆袭'});
      expect(next.sort, CatalogSort.heat);
      expect(next.tags, {'逆袭'});
      expect(view.tags, {'甜宠'});
    });
  });

  group('matchesTags', () {
    test('空集不筛', () {
      expect(matchesTags(_drama('a'), const {}), isTrue);
    });

    test('多选是「与」语义', () {
      final drama = _drama('a', tags: const ['甜宠', '逆袭']);
      expect(matchesTags(drama, const {'甜宠'}), isTrue);
      expect(matchesTags(drama, const {'甜宠', '逆袭'}), isTrue);
      expect(matchesTags(drama, const {'甜宠', '虐恋'}), isFalse);
    });

    test('比较前做全半角 / 空白归一', () {
      final drama = _drama('a', tags: const ['甜 宠']);
      expect(matchesTags(drama, const {'甜宠'}), isTrue);
      expect(matchesTags(drama, const {' 甜宠 '}), isTrue);
    });

    test('没有标签的剧只在未选标签时可见', () {
      final drama = _drama('a');
      expect(matchesTags(drama, const {}), isTrue);
      expect(matchesTags(drama, const {'甜宠'}), isFalse);
    });
  });

  group('catalogTagCounts', () {
    test('按出现次数降序，次数相同按名称排', () {
      final rows = [
        _drama('a', tags: const ['甜宠', '逆袭']),
        _drama('b', tags: const ['甜宠']),
        _drama('c', tags: const ['虐恋', '甜宠']),
      ];
      final counts = catalogTagCounts(rows);
      expect(counts.first.tag, '甜宠');
      expect(counts.first.count, 3);
      expect(counts.map((entry) => entry.tag), ['甜宠', '虐恋', '逆袭']);
      expect(counts.map((entry) => entry.count), [3, 1, 1]);
    });

    test('空白与重复标签被合并 / 丢弃', () {
      final rows = [
        _drama('a', tags: const ['  ', '甜宠', '甜 宠']),
        _drama('b', tags: const ['甜宠']),
      ];
      final counts = catalogTagCounts(rows);
      expect(counts.length, 1);
      expect(counts.single.count, 3);
    });

    test('年份与评分这类伪标签不进筛选面板（0.9.2）', () {
      final rows = [
        _drama('a', tags: const ['都市', '2024年', '评分 8.5', '中国大陆']),
        _drama('b', tags: const ['都市', '2025年', '评分 9.1']),
      ];
      final counts = catalogTagCounts(rows);
      expect(
        counts.map((entry) => entry.tag).toSet(),
        {'都市', '中国大陆'},
      );
    });
  });

  group('sortCatalog 应用标签筛选', () {
    test('筛掉不匹配的剧，顺序保持原样', () {
      final rows = [
        _drama('a', tags: const ['甜宠'], title: '甲'),
        _drama('b', tags: const ['逆袭'], title: '乙'),
        _drama('c', tags: const ['甜宠', '逆袭'], title: '丙'),
      ];
      final result = sortCatalog(rows, const CatalogView(tags: {'甜宠'}));
      expect(result.map((drama) => drama.id), ['a', 'c']);
    });

    test('标签筛选与上线状态筛选叠加', () {
      final rows = [
        const Drama(
          id: 'a',
          source: 'hongguo',
          title: '甲',
          tags: ['甜宠'],
          releaseStatus: 'completed',
        ),
        const Drama(
          id: 'b',
          source: 'hongguo',
          title: '乙',
          tags: ['甜宠'],
          releaseStatus: 'ongoing',
        ),
      ];
      final result = sortCatalog(
        rows,
        const CatalogView(tags: {'甜宠'}, release: 'finished'),
      );
      expect(result.map((drama) => drama.id), ['a']);
    });
  });
}
