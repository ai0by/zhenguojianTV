import 'dart:async';

import 'package:duanju_app/app_bottom_navigation.dart';
import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/catalog_browser.dart';
import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/ranking_models.dart';
import 'package:duanju_app/widgets.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

class CategoryRepository extends FixtureRepository {
  final categoryRequests = <String>[];
  final sortRequests = <String>[];
  final searchModes = <String>[];
  Completer<CatalogPage>? pendingComic;
  bool failLegacy = false;
  bool paginate = false;
  final rankRequests = <String>[];

  @override
  Future<CatalogPage> search(
    String source, {
    required String query,
    int page = 1,
    String category = '',
    String sort = '',
    String searchMode = '',
    bool force = false,
    bool television = false,
  }) {
    searchModes.add(searchMode);
    return catalog(
      source,
      page: page,
      query: query,
      category: category,
      sort: sort,
      force: force,
    );
  }

  @override
  Future<CatalogPage> cached(
    String source, {
    String category = '',
    String sort = '',
    int page = 1,
  }) async =>
      category.isEmpty
      ? cachedPages[source] ?? CatalogPage([])
      : CatalogPage([]);

  @override
  Future<List<CatalogCategory>> categories(
    String source, {
    bool force = false,
  }) async => switch (source) {
    'hongguo' => const [
      CatalogCategory.all,
      CatalogCategory('short_play', '真人剧'),
      CatalogCategory('comic_series', '漫剧'),
      CatalogCategory('ai_series', 'AI 剧'),
    ],
    'huangguo-video' => const [CatalogCategory.all, CatalogCategory('2', '短片')],
    'huangguoai' => const [
      CatalogCategory.all,
      CatalogCategory('ai-duanju', 'AI 短剧'),
      CatalogCategory('ai-manju', 'AI 漫剧'),
    ],
    'cloudfront' => const [
      CatalogCategory.all,
      CatalogCategory('old-short', 'AI成人短剧'),
    ],
    '2048ai' => const [
      CatalogCategory.all,
      CatalogCategory('v:27', '原创精选·每日更新'),
    ],
    'senlin' => const [
      CatalogCategory.all,
      CatalogCategory('h:24', '近24小时'),
      CatalogCategory('47', '示例分类'),
      CatalogCategory('48', '另一分类'),
    ],
    'giri' => const [
      CatalogCategory.all,
      CatalogCategory('s:1', '冬季番'),
      CatalogCategory('y:2024', '2024年'),
    ],
    _ => const [CatalogCategory.all],
  };

  @override
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  }) async {
    categoryRequests.add('$source|$category|$page|$query');
    sortRequests.add('$source|$category|$sort|$query');
    if (source == 'cloudfront' && failLegacy) throw AppFailure('合成入口失败');
    if (category == 'ai-manju' && pendingComic != null) {
      return pendingComic!.future;
    }
    return CatalogPage(
      [
        Drama(
          id: '$source:$category:$page',
          source: source,
          title: '$source · ${category.isEmpty ? '全部' : category}',
          category: source == 'hongguo' ? '异能' : '',
        ),
      ],
      page: page,
      hasMore:
          paginate &&
          (source == 'huangguo-video' || source == 'senlin') &&
          page == 1,
    );
  }

  @override
  Future<List<RankingBoard>> rankingBoards() async => const [
    RankingBoard(id: 'hongguo-hot', source: 'hongguo', name: '总热播榜'),
    RankingBoard(id: 'hongguo-real', source: 'hongguo', name: '真人剧榜'),
  ];

  @override
  Future<RankingPage> rankings(
    String board, {
    int page = 1,
    bool force = false,
  }) async {
    rankRequests.add('$board|$page|$force');
    return RankingPage(
      items: [
        RankingItem(
          (page - 1) * 20 + 1,
          Drama(
            id: 'hongguo:rank:$board:$page',
            source: 'hongguo',
            title: '合成榜单第$page页',
          ),
        ),
      ],
      page: page,
      hasMore: page == 1,
    );
  }
}

class _SingleCategoryRepository extends CategoryRepository {
  @override
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  }) async {
    categoryRequests.add('$source|$category|$page');
    return CatalogPage(
      [
        Drama(
          id: '$source:one:$page',
          source: source,
          title: '单分类短剧 $page',
          category: '短片',
          description: '单分类站源的剧集简介，用来撑起轮播。',
          cover: 'https://example.test/one.jpg',
          heat: '10万',
        ),
      ],
      page: page,
      hasMore: false,
    );
  }
}

void main() {
  Future<LocalStore> mount(
    WidgetTester tester,
    CategoryRepository repository, {
    String source = 'hongguo',
    double width = 390,
    double scale = 1,
  }) async {
    tester.view.physicalSize = Size(width, 844);
    tester.view.devicePixelRatio = 1;
    tester.platformDispatcher.textScaleFactorTestValue = scale;
    addTearDown(tester.view.reset);
    addTearDown(tester.platformDispatcher.clearTextScaleFactorTestValue);
    // 0.8.15 第二批：黄果（黄果 AI / 剧场 / 旧版）属于「黑洞」站源，
    // 默认不展示；本组用例要验证黄果入口的目录行为，先把它打开。
    // 0.9.0：布尔开关换成互斥作用域 —— 而且**互斥**，进黑洞就看不到红果。
    // 所以只有用例本身要挂黑洞站源时才进黑洞，其余保持普通作用域，
    // 否则 `setSource('hongguo')` 会指向一个不在当前作用域里的源。
    final blackhole = allSourcesEnabled && SourceSite.isBlackhole(source);
    SharedPreferences.setMockInitialValues(
      blackhole ? {'sourceScope': SourceScope.blackhole.id} : const <String, Object>{},
    );
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource(source);
    await tester.pumpWidget(
      DuanjuApp(
        repository: repository,
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    return store;
  }

  for (final width in [390.0, 320.0]) {
    testWidgets('compact home keeps search collapsed at $width', (
      tester,
    ) async {
      await mount(
        tester,
        CategoryRepository(),
        width: width,
        scale: width == 320 ? 2 : 1,
      );
      expect(find.byType(TextField), findsNothing);
      final coverTop = tester.getTopLeft(find.byType(DramaCover).first).dy;
      // 0.8.40：「全部剧集」标题行从舞台内部搬到常驻 sliver —— 舞台不显示
      // （本地缓存不足）时这行现在也在，多占约一行高度。320 那一组还带
      // 2 倍字体，实测 169；390 / 1 倍字体是 151。断言本意是"首屏海报够
      // 靠上"，按字体放大后的实际值放宽到 175 仍然钉得住。
      expect(coverTop, lessThan(175));
      final switcher = find.byKey(const ValueKey('source-switch'));
      final rankings = find.byKey(const ValueKey('open-rankings'));
      // 0.8.40：榜单从顶栏挪到分类条右端（`open-rankings` 这个 key 还在，
      // 只是位置从 AppBar 换到了筛选条），所以两种宽度下它都应该存在。
      expect(rankings, findsOneWidget);
      // 顶栏这一行现在只剩：站源胶囊 + 刷剧 + 搜索 + 更多，站源和搜索
      // 必然在同一行。
      expect(
        tester.getCenter(switcher).dy,
        closeTo(
          tester.getCenter(find.byKey(const ValueKey('toggle-search'))).dy,
          2,
        ),
      );
      if (width < 360) {
        // 超窄屏仍有溢出菜单兜底（排序与筛选在里面）。
        final more = find.byTooltip('更多');
        expect(more, findsOneWidget);
        await tester.tap(more);
        await tester.pumpAndSettle();
        expect(find.text('设置与备份'), findsOneWidget);
        Navigator.of(tester.element(find.text('设置与备份'))).pop();
        await tester.pumpAndSettle();
      }
      await tester.tap(find.byKey(const ValueKey('toggle-search')));
      await tester.pumpAndSettle();
      expect(find.byType(TextField), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('toggle-search')));
      await tester.pumpAndSettle();
      expect(find.byType(TextField), findsNothing);
      expect(tester.getTopLeft(find.byType(DramaCover).first).dy, coverTop);
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('search box lets user choose remote or local cache search', (
    tester,
  ) async {
    final repository = CategoryRepository();
    final store = await mount(tester, repository);
    await tester.tap(find.byKey(const ValueKey('toggle-search')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('search-mode-remote')), findsOneWidget);
    expect(find.byKey(const ValueKey('search-mode-local')), findsOneWidget);
    await tester.enterText(find.byType(TextField), '示例');
    await tester.tap(find.byTooltip('搜索'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(repository.searchModes, isNotEmpty);
    expect(repository.searchModes.last, 'local');
    await tester.tap(find.byKey(const ValueKey('search-mode-remote')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(repository.searchModes.last, 'remote');
    expect(store.searchMode, 'remote');
    await tester.tap(find.byKey(const ValueKey('search-mode-local')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(repository.searchModes.last, 'local');
    expect(store.searchMode, 'local');
    expect(find.text('只搜索本地缓存（分片索引 / 本机剧库），不联网'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'each Huangguo entry stands alone and rejects stale replies',
    (tester) async {
      final repository = CategoryRepository();
      await mount(tester, repository, source: 'huangguoai');
      // 0.8.36：黄果三入口拆开，选中 AI 只拉 AI 自己，不再偷偷合并另两个。
      // 0.8.39：顶栏胶囊固定显示「站源」，当前站源名不再出现在胶囊里；
      // 当前源确实是黄果AI 由下面的 `categoryRequests` 断言保证。
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('source-switch')),
          matching: find.text('站源'),
        ),
        findsOneWidget,
      );
      expect(find.text('黄果剧场'), findsNothing);
      expect(find.text('黄果旧版'), findsNothing);
      expect(
        repository.categoryRequests.toSet(),
        containsAll(['huangguoai||1|']),
      );
      expect(repository.categoryRequests, isNot(contains('huangguo-video||1|')));
      expect(repository.categoryRequests, isNot(contains('cloudfront||1|')));
      expect(find.text('AI成人短剧'), findsNothing);
      expect(find.text('AI 短剧'), findsOneWidget);
      Future<void> choose(String name) async {
        final chip = find.widgetWithText(ChoiceChip, name);
        await tester.ensureVisible(chip);
        await tester.tap(chip);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 250));
      }

      final pending = Completer<CatalogPage>();
      repository.pendingComic = pending;
      await choose('AI 漫剧');
      await choose('AI 短剧');
      await tester.pump(const Duration(milliseconds: 500));
      pending.complete(
        CatalogPage(const [
          Drama(id: 'huangguoai:stale', source: 'huangguoai', title: '过期分类结果'),
        ]),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 500));
      expect(find.text('过期分类结果'), findsNothing);
      expect(
        repository.categoryRequests,
        containsAll(['huangguoai|ai-duanju|1|']),
      );
      expect(repository.categoryRequests, isNot(contains('cloudfront|old-short|1|')));
      expect(find.text('huangguoai · ai-duanju'), findsOneWidget);
      expect(find.text('cloudfront · old-short'), findsNothing);
      expect(tester.takeException(), isNull);
    },
    skip: !allSourcesEnabled,
  );

  test(
    'remote content types never hide fine categories from cached pages',
    () async {
      final repository = CategoryRepository();
      repository.cachedPages['hongguo'] = CatalogPage(const [
        Drama(
          id: 'hongguo:old1',
          source: 'hongguo',
          title: '缓存剧甲',
          category: '都市',
        ),
        Drama(
          id: 'hongguo:old2',
          source: 'hongguo',
          title: '缓存剧乙',
          category: '成长',
        ),
      ], page: 7);
      final browser = CatalogBrowser(repository);
      const group = SourceGroup('hongguo', '红果', [SourceSite.hongguo]);
      await browser.loadCategories(group);
      await browser.load(group, category: 'category:漫剧');
      expect(
        browser.categories(group).map((category) => category.name),
        containsAll(['真人剧', '漫剧', 'AI 剧', '都市', '成长', '异能']),
      );
      final local = await browser.load(group, category: 'local:都市');
      expect(local.items.map((drama) => drama.id), contains('hongguo:old1'));
    },
  );

  test(
    'multi-selecting Huangguo entries still aggregates and retries failed members',
    () async {
      final repository = CategoryRepository()
        ..failLegacy = true
        ..paginate = true;
      final browser = CatalogBrowser(repository);
      // 0.8.36：三入口默认独立，但用户在弹窗里手动多选时仍走同一套聚合逻辑。
      final group = SourceGroup('huangguo-multi', '黄果多选', [
        SourceSite.huangguoVideo,
        SourceSite.huangguoAI,
        SourceSite.cloudfront,
      ]);
      final first = await browser.load(group);
      expect(first.items.length, 2);
      expect(first.warning, '合成入口失败');
      repository.failLegacy = false;
      final next = await browser.load(group, more: true);
      expect(
        repository.categoryRequests
            .where((request) => request == 'cloudfront||1|')
            .length,
        2,
      );
      expect(repository.categoryRequests, contains('huangguo-video||2|'));
      expect(repository.categoryRequests, isNot(contains('huangguoai||2|')));
      expect(next.items.length, 4);
      expect(next.warning, isEmpty);
    },
  );

  // 森林 / 桃花 / 鲨鱼改走分片快照缓存后本地优先筛选：本地分类可以
  // 出现在筛选里、本地条目可补充分类结果，后台刷新由原生 / auto
  // updater 负责。菜单分类 + 关键词搜索仍走在线接口，搜索结果不混
  // 本地条目（这三站都有在线搜索能力）。
  test('senlin filtering is local-first after shard caching', () async {
    for (final id in ['senlin', 'taohua', 'shayu', 'zy155', 'naixx']) {
      expect(onlineFilterSources, isNot(contains(id)), reason: '$id 本地优先');
    }
    final repository = CategoryRepository();
    repository.cachedPages['senlin'] = CatalogPage(const [
      Drama(
        id: 'senlin:old1',
        source: 'senlin',
        title: '缓存条目',
        category: '本地伪分类',
      ),
    ], page: 3);
    final browser = CatalogBrowser(repository);
    const group = SourceGroup('senlin', '森林资源', [SourceSite.senlin]);
    await browser.loadCategories(group);
    expect(
      browser.categories(group).map((category) => category.name),
      contains('本地伪分类'),
    );
    final local = await browser.load(group, category: 'local:本地伪分类');
    expect(local.items.map((drama) => drama.id), contains('senlin:old1'));
    final page = await browser.load(
      group,
      category: 'category:示例分类',
      query: '示例',
    );
    expect(repository.categoryRequests, contains('senlin|47|1|示例'));
    expect(page.items.map((drama) => drama.id), isNot(contains('senlin:old1')));
  });

  test('2048 filtering can use local cache', () async {
    final repository = CategoryRepository();
    repository.cachedPages['2048ai'] = CatalogPage(const [
      Drama(
        id: '2048ai:old1',
        source: '2048ai',
        title: '缓存示例甲',
        category: '原创精选·每日更新',
      ),
      Drama(
        id: '2048ai:old2',
        source: '2048ai',
        title: '缓存示例乙',
        category: '本地分类',
      ),
    ], page: 2);
    final browser = CatalogBrowser(repository);
    const group = SourceGroup('2048ai', '2048AI', [SourceSite.ai2048]);
    await browser.loadCategories(group);
    // 2048 本地缓存分类可以出现在筛选里。
    expect(
      browser.categories(group).map((category) => category.name),
      contains('本地分类'),
    );
    final local = await browser.load(group, category: 'local:本地分类');
    expect(local.items.map((drama) => drama.id), contains('2048ai:old2'));
    // 菜单分类：在线请求 + 本地缓存同分类条目补充。
    final page = await browser.load(
      group,
      category: 'category:原创精选·每日更新',
    );
    expect(repository.categoryRequests, contains('2048ai|v:27|1|'));
    expect(page.items.map((drama) => drama.id), contains('2048ai:old1'));
    // 搜索只认在线结果，不把本地缓存条目混进搜索结果（即使分类 + 关键词一起传）。
    final search = await browser.load(
      group,
      category: 'category:原创精选·每日更新',
      query: '甲',
    );
    expect(repository.categoryRequests, contains('2048ai|v:27|1|甲'));
    expect(search.items.map((drama) => drama.id), isNot(contains('2048ai:old1')));
    final miss = await browser.load(
      group,
      category: 'category:原创精选·每日更新',
      query: '不存在的词',
    );
    expect(miss.items.map((drama) => drama.id), isNot(contains('2048ai:old1')));
  });

  test('composite category and remote sort reach repository', () async {
    final repository = CategoryRepository()..paginate = true;
    final browser = CatalogBrowser(repository);
    const senlin = SourceGroup('senlin', '森林资源', [SourceSite.senlin]);
    await browser.loadCategories(senlin);
    final segment = browser.categorySegment(senlin, 'category:近24小时');
    expect(segment?.kind, 'h');
    expect(segment?.segment, 'h:24');
    await browser.load(
      senlin,
      category: 'category:示例分类+h:24+y:2024+e:1',
      query: '示例',
      sort: 'views',
    );
    expect(
      repository.categoryRequests,
      contains('senlin|47+h:24+y:2024+e:1|1|示例'),
    );
    expect(
      repository.sortRequests,
      contains('senlin|47+h:24+y:2024+e:1|views|示例'),
    );
    await browser.load(
      senlin,
      category: 'category:示例分类+h:24+y:2024+e:1',
      query: '示例',
      sort: 'views',
      more: true,
    );
    expect(
      repository.categoryRequests,
      contains('senlin|47+h:24+y:2024+e:1|2|示例'),
    );
    await browser.load(
      senlin,
      category: 'category:示例分类+h:24+y:2024+e:1',
      query: '示例',
      sort: 'heat',
      more: true,
    );
    expect(
      repository.categoryRequests
          .where((request) => request == 'senlin|47+h:24+y:2024+e:1|1|示例')
          .length,
      2,
    );
    const giri = SourceGroup('giri', 'Giri动漫', [SourceSite.giri]);
    await browser.loadCategories(giri);
    expect(browser.categorySegment(giri, 'category:冬季番')?.segment, 's:1');
    expect(browser.categorySegment(giri, 'category:2024年')?.kind, 'y');
    await browser.load(giri, category: 's:1+y:2024', sort: 'score');
    expect(repository.categoryRequests, contains('giri|s:1+y:2024|1|'));
    expect(repository.sortRequests, contains('giri|s:1+y:2024|score|'));
  });

  test('sources without online search keep offline search', () async {
    final repository = CategoryRepository();
    repository.cachedPages['wangguo'] = CatalogPage(const [
      Drama(
        id: 'wangguo:old1',
        source: 'wangguo',
        title: '离线缓存示例',
      ),
    ], page: 1);
    final browser = CatalogBrowser(repository);
    const mixed = SourceGroup('mixed', '混合', [
      SourceSite.hongguo,
      SourceSite.wangguo,
    ]);
    final page = await browser.load(mixed, query: '示例');
    // 有在线搜索的成员走在线；没有在线搜索的成员保留离线搜索：不抛错、
    // 照常向原生层要本地剧库过滤结果。
    expect(
      repository.categoryRequests,
      unorderedEquals(['hongguo||1|示例', 'wangguo||1|示例']),
    );
    expect(page.items, isNotEmpty);
    const offlineOnly = SourceGroup('offline', '离线', [SourceSite.wangguo]);
    final offline = await browser.load(offlineOnly, query: '示例');
    expect(offline.items, isNotEmpty);
    expect(repository.categoryRequests, contains('wangguo||1|示例'));
  });

  testWidgets(
    'rankings are separate from categories and preserve upstream rank numbers',
    (tester) async {
      final repository = CategoryRepository();
      await mount(tester, repository);
      await tester.tap(find.byKey(const ValueKey('open-rankings')));
      await tester.pumpAndSettle();
      // 0.9.0：进榜一律走远程（force=true），不吃 TTL 内存缓存。
      expect(repository.rankRequests, ['hongguo-hot|1|true']);
      expect(find.text('总热播榜'), findsOneWidget);
      await tester.tap(find.text('加载更多'));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('rank-21-hongguo:rank:hongguo-hot:2')),
        findsOneWidget,
      );
      await tester.tap(find.text('真人剧榜'));
      await tester.pumpAndSettle();
      expect(repository.rankRequests.last, 'hongguo-real|1|true');
      expect(
        find.byKey(const ValueKey('rank-21-hongguo:rank:hongguo-hot:2')),
        findsNothing,
      );
      expect(repository.categoryRequests, ['hongguo||1|']);
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets('discover page hosts the brush-drama entry, not the bottom nav', (
    tester,
  ) async {
    final repository = CategoryRepository();
    await mount(tester, repository);
    // 刷剧入口在发现页里。
    expect(find.byKey(const ValueKey('discover-feed-entry')), findsOneWidget);
    // 底部导航只剩 4 项，不再有刷剧槽位。
    expect(find.byKey(const ValueKey('bottom-nav-4')), findsNothing);
    // 点入口进独立竖滑播放页（有返回键），而不是切换底部 tab。
    await tester.tap(find.byKey(const ValueKey('discover-feed-entry')));
    await tester.pumpAndSettle();
    expect(find.byType(AppBottomNavigation), findsNothing);
    expect(tester.takeException(), isNull);
  });

  // 0.8.38：分类不再靠"展开成换行"或长距离横滑，改成右侧固定的「分类」
  // 按钮打开底部面板，一次性网格铺开全部 54 个分类。
  testWidgets('category strip opens a full panel and applies the picked one', (
    tester,
  ) async {
    final repository = CategoryRepository();
    await mount(tester, repository);
    // 默认只有一行 chips，没有展开/收起两态。
    expect(find.text('收起'), findsNothing);
    expect(find.byKey(const ValueKey('catalog-categories')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('catalog-categories-all')));
    await tester.pumpAndSettle();

    // 面板里铺开全部分类（hongguo fixture：全部 / 真人剧 / 漫剧 / AI 剧）。
    expect(find.byKey(const ValueKey('catalog-category-panel')), findsOneWidget);
    expect(find.text('全部分类'), findsOneWidget);
    for (final name in ['真人剧', '漫剧', 'AI 剧']) {
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('catalog-category-panel')),
          matching: find.text(name),
        ),
        findsOneWidget,
      );
    }

    // 点一个分类 → 面板关闭并生效。
    await tester.tap(
      find.byKey(const ValueKey('panel-category-category:真人剧')),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('catalog-category-panel')), findsNothing);
    // 面板给的是展示用 id（`category:真人剧`），上游请求仍用站源真实 id。
    expect(repository.categoryRequests.last, 'hongguo|short_play|1|');
    expect(tester.takeException(), isNull);
  });

  // 0.9.2：站源只有一个分类时，分类选择条和首页分类模块都不展示。
  testWidgets(
    'single-category source hides the category strip and home shelf',
    (tester) async {
      final repository = _SingleCategoryRepository();
      repository.cachedPages['huangguo-video'] = CatalogPage(
        [
          for (var index = 0; index < 6; index++)
            Drama(
              id: 'huangguo-video:$index',
              source: 'huangguo-video',
              title: '单分类剧集 $index',
              category: '短片',
              description: '单分类站源的剧集简介，用来撑起轮播。',
              cover: 'https://example.test/$index.jpg',
              heat: '${(6 - index) * 10}万',
            ),
        ],
        page: 1,
        hasMore: false,
      );
      await mount(tester, repository, source: 'huangguo-video');

      // 分类选择整条隐藏：没有「分类」入口、没有横滑 chips。
      expect(find.byKey(const ValueKey('catalog-categories-all')), findsNothing);
      expect(find.byKey(const ValueKey('catalog-categories')), findsNothing);
      // 首页分类模块（宫格 / 编辑入口 / N 个入口）也不展示。
      expect(find.byKey(const ValueKey('discover-category-短片')), findsNothing);
      expect(
        find.byKey(const ValueKey('discover-edit-categories')),
        findsNothing,
      );
      expect(find.textContaining('个入口'), findsNothing);
      // 轮播和列表仍然在。
      expect(find.byKey(const ValueKey('discover-billboard')), findsOneWidget);
      expect(find.text('全部剧集'), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
    skip: !allSourcesEnabled,
  );

  testWidgets(
    'senlin all clears the time slot and reselects all',
    (tester) async {
      final repository = CategoryRepository();
      await mount(tester, repository, source: 'senlin');
      Future<void> choose(String id) async {
        final chip = find.byKey(ValueKey('category-$id'));
        await tester.ensureVisible(chip);
        await tester.tap(chip);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 250));
      }

      repository.categoryRequests.clear();
      await choose('category:近24小时');
      expect(repository.categoryRequests.last, 'senlin|h:24|1|');
      await choose('');
      expect(repository.categoryRequests.last, 'senlin||1|');
      expect(
        tester
            .widget<ChoiceChip>(find.byKey(const ValueKey('category-')))
            .selected,
        isTrue,
      );
      expect(tester.takeException(), isNull);
    },
    skip: !allSourcesEnabled,
  );

  testWidgets('giri all clears the year slot and reselects all', (tester) async {
    final repository = CategoryRepository();
    await mount(tester, repository, source: 'giri');
    Future<void> choose(String id) async {
      final chip = find.byKey(ValueKey('category-$id'));
      await tester.ensureVisible(chip);
      await tester.tap(chip);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 250));
    }

    repository.categoryRequests.clear();
    await choose('category:2024年');
    expect(repository.categoryRequests.last, 'giri|y:2024|1|');
    await choose('');
    expect(repository.categoryRequests.last, 'giri||1|');
    expect(
      tester
          .widget<ChoiceChip>(find.byKey(const ValueKey('category-')))
          .selected,
      isTrue,
    );
    expect(tester.takeException(), isNull);
  }, skip: !allSourcesEnabled);

  testWidgets(
    'retapping the time chip toggles it off and keeps the category',
    (tester) async {
      final repository = CategoryRepository();
      await mount(tester, repository, source: 'senlin');
      Future<void> choose(String id) async {
        final chip = find.byKey(ValueKey('category-$id'));
        await tester.ensureVisible(chip);
        await tester.tap(chip);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 250));
      }

      repository.categoryRequests.clear();
      await choose('category:示例分类');
      expect(repository.categoryRequests.last, 'senlin|47|1|');
      await choose('category:近24小时');
      expect(repository.categoryRequests.last, 'senlin|47+h:24|1|');
      await choose('category:近24小时');
      expect(repository.categoryRequests.last, 'senlin|47|1|');
      expect(
        tester
            .widget<ChoiceChip>(
              find.byKey(const ValueKey('category-category:示例分类')),
            )
            .selected,
        isTrue,
      );
      expect(tester.takeException(), isNull);
    },
    skip: !allSourcesEnabled,
  );

  testWidgets('catalog update progress never shows a banner on discover', (
    tester,
  ) async {
    final repository = CategoryRepository();
    // 刷新按钮只在宽度 ≥ 400 时出现，所以这里用平板宽度挂载。
    final store = await mount(tester, repository, width: 420);
    // 触发一次站源更新：发现页不应冒出「正在更新 / 更新失败」横幅。
    await tester.tap(find.byKey(const ValueKey('catalog-refresh')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.textContaining('准备更新剧库'), findsNothing);
    expect(find.textContaining('正在更新'), findsNothing);
    expect(store.sources, isNotEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'filter panel stacks category time year and syncs the category bar',
    (tester) async {
      final repository = CategoryRepository();
      await mount(tester, repository, source: 'senlin');
      Future<void> tapKey(String key) async {
        final finder = find.byKey(ValueKey(key));
        await tester.ensureVisible(finder);
        await tester.tap(finder);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 250));
      }

      repository.categoryRequests.clear();
      await tapKey('open-catalog-view');
      expect(find.text('排序与筛选'), findsOneWidget);
      await tapKey('catalog-category-option-category:示例分类');
      expect(repository.categoryRequests.last, 'senlin|47|1|');
      // 面板保持展开，分类条 chip 同步点亮。
      expect(find.text('排序与筛选'), findsOneWidget);
      expect(
        tester
            .widget<ChoiceChip>(
              find.byKey(const ValueKey('category-category:示例分类')),
            )
            .selected,
        isTrue,
      );
      await tapKey('catalog-time-option-category:近24小时');
      expect(repository.categoryRequests.last, 'senlin|47+h:24|1|');
      final year = '${DateTime.now().year}';
      await tapKey('catalog-year-$year');
      expect(repository.categoryRequests.last, 'senlin|47+h:24+y:$year|1|');
      // 胶囊计数含分类/时间/年份三维。
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('open-catalog-view')),
          matching: find.text('筛选·3'),
        ),
        findsOneWidget,
      );
      // 已选汇总 chip 单独清时间，保留分类与年份。
      await tapKey('filter-summary-time-category:近24小时');
      expect(repository.categoryRequests.last, 'senlin|47+y:$year|1|');
      // 一键清除清全部维度回到全部。
      await tapKey('catalog-view-reset');
      expect(repository.categoryRequests.last, 'senlin||1|');
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('open-catalog-view')),
          matching: find.text('筛选'),
        ),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
    },
    skip: !allSourcesEnabled,
  );

  testWidgets('filter panel giri season and year stack', (tester) async {
    final repository = CategoryRepository();
    await mount(tester, repository, source: 'giri');
    Future<void> tapKey(String key) async {
      final finder = find.byKey(ValueKey(key));
      await tester.ensureVisible(finder);
      await tester.tap(finder);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 250));
    }

    repository.categoryRequests.clear();
    await tapKey('open-catalog-view');
    await tapKey('catalog-season-option-category:冬季番');
    expect(repository.categoryRequests.last, 'giri|s:1|1|');
    await tapKey('catalog-year-2024');
    expect(repository.categoryRequests.last, 'giri|s:1+y:2024|1|');
    await tapKey('catalog-view-reset');
    expect(repository.categoryRequests.last, 'giri||1|');
    expect(tester.takeException(), isNull);
  }, skip: !allSourcesEnabled);
}
