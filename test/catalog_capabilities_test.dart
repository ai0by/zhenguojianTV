import 'package:duanju_app/catalog_sort.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';

Drama _drama(
  String id, {
  String views = '',
  String score = '',
  String remark = '',
  String releaseStatus = '',
}) => Drama(
  id: id,
  source: 'modu',
  title: '合成番$id',
  views: views,
  score: score,
  remark: remark,
  releaseStatus: releaseStatus,
);

void main() {
  group('catalogCapabilitiesFor', () {
    test('单集视频源无完结维度，MacCMS 无热度有播放量/评分', () {
      final senlin = catalogCapabilitiesFor(['senlin']);
      expect(senlin.release, isFalse);
      expect(senlin.sorts, contains(CatalogSort.views));
      expect(senlin.sorts, isNot(contains(CatalogSort.heat)));
      final modu = catalogCapabilitiesFor(['modu']);
      expect(modu.release, isTrue);
      expect(modu.sorts, {CatalogSort.date, CatalogSort.views});
      expect(modu.year, isTrue);
      expect(modu.isend, isTrue);
    });

    test('多选取交集：任一源没有的维度整组不显示', () {
      final mixed = catalogCapabilitiesFor(['modu', 'senlin']);
      expect(mixed.release, isFalse);
      final both = catalogCapabilitiesFor(['modu', 'giri']);
      expect(both.release, isTrue);
      expect(both.sorts, contains(CatalogSort.views));
      final disjoint = catalogCapabilitiesFor(['hongguo', 'modu']);
      expect(disjoint.sorts, {CatalogSort.date, CatalogSort.views});
      expect(catalogCapabilitiesFor(['hongguo']).tags, isTrue);
      expect(catalogCapabilitiesFor(['hongguo', 'yeguo']).tags, isFalse);
      final yearMixed = catalogCapabilitiesFor(['modu', 'giri']);
      expect(yearMixed.year, isFalse);
      expect(yearMixed.isend, isFalse);
      expect(catalogCapabilitiesFor(['modu', 'taohua']).isend, isTrue);
      expect(catalogCapabilitiesFor(['senlin', 'zy155']).year, isTrue);
    });

    test('91麻豆/鲨鱼：时间真、年份完结假、假指标不声明排序', () {
      final md91 = catalogCapabilitiesFor(['91md']);
      expect(md91.time, isTrue);
      expect(md91.year, isFalse);
      expect(md91.isend, isFalse);
      expect(md91.release, isFalse);
      expect(md91.sorts, {CatalogSort.date, CatalogSort.views});
      final shayu = catalogCapabilitiesFor(['shayu']);
      expect(shayu.time, isTrue);
      expect(shayu.year, isFalse);
      expect(shayu.isend, isFalse);
      expect(shayu.sorts, {CatalogSort.date});
      expect(catalogCapabilitiesFor(['91md', 'shayu']).time, isTrue);
    });

    test('声明修正：厂长只日期、红果补评分、51 撤播放量、MX/囧次元补状态', () {
      expect(catalogCapabilitiesFor(['changzhang']).sorts, {
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['modu-r18']).sorts, {
        CatalogSort.date,
        CatalogSort.views,
      });
      expect(
        catalogCapabilitiesFor(['hongguo']).sorts,
        contains(CatalogSort.score),
      );
      expect(
        catalogCapabilitiesFor(['huangdou']).sorts,
        isNot(contains(CatalogSort.score)),
      );
      expect(
        catalogCapabilitiesFor(['51duanju']).sorts,
        isNot(contains(CatalogSort.views)),
      );
      expect(catalogCapabilitiesFor(['mxdm']).release, isTrue);
      expect(catalogCapabilitiesFor(['jcydm']).release, isTrue);
    });

    test('远程排序表与多选交集', () {
      expect(catalogCapabilitiesFor(['hongguo']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.views,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['huangju']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['2048ai']).remoteSorts, {
        CatalogSort.views,
        CatalogSort.heat,
      });
      expect(catalogCapabilitiesFor(['yeguo']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['91dj']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['relang']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['huangguoai']).remoteSorts, {
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['huangdou']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['giri']).remoteSorts, {
        CatalogSort.views,
        CatalogSort.score,
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['hongguo', 'huangdou']).remoteSorts, {
        CatalogSort.heat,
        CatalogSort.date,
      });
      expect(catalogCapabilitiesFor(['hongguo', 'modu']).remoteSorts, isEmpty);
      final hongguo = catalogCapabilitiesFor(['hongguo']);
      expect(isRemoteCatalogSort(hongguo, CatalogSort.heat), isTrue);
      expect(isRemoteCatalogSort(hongguo, CatalogSort.score), isFalse);
      expect(remoteCatalogSortParam(hongguo, CatalogSort.views), 'views');
      expect(remoteCatalogSortParam(hongguo, CatalogSort.score), '');
      expect(remoteCatalogSortParam(hongguo, CatalogSort.source), '');
    });
  });

  group('availableCatalogSorts 覆盖率', () {
    test('字段大面积缺失时指标排序不显示，够覆盖率才显示', () {
      final caps = catalogCapabilitiesFor(['modu']);
      final sparse = [
        for (var i = 0; i < 20; i++) _drama('$i', views: i == 0 ? '100' : ''),
      ];
      expect(
        availableCatalogSorts(caps, sparse),
        isNot(contains(CatalogSort.views)),
      );
      final filled = [
        for (var i = 0; i < 20; i++)
          _drama('$i', views: i < 5 ? '${100 + i}' : ''),
      ];
      expect(availableCatalogSorts(caps, filled), contains(CatalogSort.views));
      // 条目太少时只看声明。
      expect(
        availableCatalogSorts(caps, [_drama('a')]),
        contains(CatalogSort.views),
      );
    });
  });

  group('effectiveCatalogView 切源回落', () {
    test('不支持的排序/状态/标签清掉，支持的保留', () {
      const view = CatalogView(
        sort: CatalogSort.heat,
        release: 'finished',
        year: '2024',
        tags: {'甜宠'},
      );
      final next = effectiveCatalogView(
        view,
        catalogCapabilitiesFor(['hongguo']),
        const [],
      );
      expect(next.sort, CatalogSort.heat);
      expect(next.release, 'finished');
      expect(next.year, '');
      expect(next.tags, {'甜宠'});
      final cleared = effectiveCatalogView(
        view,
        catalogCapabilitiesFor(['senlin']),
        const [],
      );
      expect(cleared.sort, CatalogSort.source);
      expect(cleared.release, '');
      expect(cleared.year, '2024');
      expect(cleared.tags, isEmpty);
      final kept = effectiveCatalogView(
        const CatalogView(
          sort: CatalogSort.views,
          release: 'finished',
          year: '2023',
        ),
        catalogCapabilitiesFor(['modu']),
        const [],
      );
      expect(kept.sort, CatalogSort.views);
      expect(kept.release, 'finished');
      expect(kept.year, '2023');
      final isendKept = effectiveCatalogView(
        const CatalogView(release: 'ongoing'),
        catalogCapabilitiesFor(['taohua']),
        [
          for (var i = 0; i < 20; i++) _drama('$i'),
        ],
      );
      expect(isendKept.release, 'ongoing');
    });
  });

  group('完结三态与角标', () {
    test('sortCatalog 认旧中文状态值', () {
      final rows = [
        _drama('a', releaseStatus: '完结'),
        _drama('b', releaseStatus: 'ongoing'),
        _drama('c'),
      ];
      expect(
        sortCatalog(rows, const CatalogView(release: 'finished'))
            .map((d) => d.id),
        ['a'],
      );
      expect(
        sortCatalog(rows, const CatalogView(release: 'unknown'))
            .map((d) => d.id),
        ['c'],
      );
    });

    test('episodeBadge 只认集数状态形态', () {
      expect(_drama('a', remark: '更新至09集').episodeBadge, '更新至09集');
      expect(_drama('b', remark: '全11集').episodeBadge, '全11集');
      expect(_drama('c', remark: '热度 12万').episodeBadge, '');
      expect(_drama('d', remark: 'HD').episodeBadge, '');
    });

    test('评分排序按 score 降序', () {
      final rows = [
        _drama('a', score: '7.0'),
        _drama('b', score: '9.0'),
        _drama('c'),
      ];
      expect(
        sortCatalog(rows, const CatalogView(sort: CatalogSort.score))
            .map((d) => d.id),
        ['b', 'a', 'c'],
      );
    });
  });

  group('release 覆盖率门', () {
    test('状态大面积缺失时整组不显示，够覆盖率才显示', () {
      final caps = catalogCapabilitiesFor(['hongguo']);
      final sparse = [
        for (var i = 0; i < 20; i++)
          _drama('$i', releaseStatus: i == 0 ? 'finished' : ''),
      ];
      expect(catalogReleaseEnabled(caps, sparse), isFalse);
      expect(
        effectiveCatalogView(
          const CatalogView(release: 'finished'),
          caps,
          sparse,
        ).release,
        '',
      );
      final filled = [
        for (var i = 0; i < 20; i++)
          _drama(
            '$i',
            releaseStatus: i < 4 ? (i.isEven ? '完结' : '连载中') : '',
          ),
      ];
      expect(catalogReleaseEnabled(caps, filled), isTrue);
      expect(catalogReleaseEnabled(caps, [_drama('a')]), isTrue);
      final isendCaps = catalogCapabilitiesFor(['changzhang']);
      expect(catalogReleaseEnabled(isendCaps, sparse), isTrue);
    });
  });

  group('FilterQuery 与复合编码', () {
    test('MacCMS 固定段序组装与解析往返', () {
      const query = FilterQuery(
        category: '47',
        time: 'h:24',
        year: '2024',
        isend: true,
        sort: CatalogSort.views,
        query: '示例',
        tags: {'甜宠'},
      );
      expect(query.compositeCategory, '47+h:24+y:2024+e:1');
      final parsed = parseFilterCategory(query.compositeCategory);
      expect(parsed.category, '47');
      expect(parsed.time, 'h:24');
      expect(parsed.year, '2024');
      expect(parsed.isend, isTrue);
      expect(
        composeFilterCategory(time: 'h:72', year: '2023', isend: false),
        'h:72+y:2023+e:0',
      );
      expect(composeNativeCategory('47', query), '47+h:24+y:2024+e:1');
      expect(composeNativeCategory('h:24', query), 'h:24+y:2024+e:1');
    });

    test('Giri 季度与年份两槽', () {
      const query = FilterQuery(time: 's:1', year: '2024');
      expect(query.compositeCategory, 's:1+y:2024');
      final parsed = parseFilterCategory('s:1+y:2024');
      expect(parsed.category, '');
      expect(parsed.time, 's:1');
      expect(parsed.year, '2024');
      expect(parseFilterCategory('y:2025').year, '2025');
      expect(query.copyWith(isend: null).isend, isNull);
      expect(query.copyWith(isend: false).compositeCategory, 's:1+y:2024+e:0');
    });

    test('CatalogView year 序列化兼容旧存档', () {
      const view = CatalogView(year: '2024');
      expect(CatalogView.fromJson(view.toJson()).year, '2024');
      expect(CatalogView.fromJson(const {}).year, '');
      expect(CatalogView.fromJson(const {'year': 'abc'}).year, '');
      expect(view.copyWith(year: '').year, '');
    });
  });

  group('标签 chip 与指标', () {
    test('已选标签置顶保留，计数缺失为 0', () {
      final chips = catalogTagChips(
        const [(tag: '都市', count: 5), (tag: '悬疑', count: 3)],
        {'逆袭', '悬疑'},
      );
      expect(chips.map((entry) => entry.tag), ['悬疑', '逆袭', '都市']);
      expect(chips[1].count, 0);
      expect(catalogTagChips(const [], {'甜宠'}).single.tag, '甜宠');
    });

    test('catalogMetric 认评分分后缀', () {
      expect(catalogMetric('8.5分'), 8.5);
      expect(catalogMetric('9分'), 9);
    });

    test('远程排序与远程状态不再本地重排过滤', () {
      final rows = [
        _drama('a', views: '10', releaseStatus: 'ongoing'),
        _drama('b', views: '999', releaseStatus: 'finished'),
      ];
      expect(
        sortCatalog(
          rows,
          const CatalogView(sort: CatalogSort.views, release: 'finished'),
          remoteSorted: true,
          remoteRelease: true,
        ).map((d) => d.id),
        ['a', 'b'],
      );
      expect(
        sortCatalog(
          rows,
          const CatalogView(sort: CatalogSort.views, release: 'unknown'),
          remoteSorted: true,
          remoteRelease: true,
        ),
        isEmpty,
      );
    });
  });
}
