import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

/// 0.8.38 发现页舞台（热榜轮播 / 分类入口 / 图文混排）与无限下拉的回归。
///
/// 这一版换掉了"四排横滑小卡"：首页要有三种形状（轮播大卡、分类宫格、
/// 图文行），底下才是完整剧库，而且滚到底自动续页。三块都只读本地剧库
/// 缓存，一条目录请求都不许多发——那正是"刚进 App 就超时"的复现路径。
class StageRepository extends FixtureRepository {
  StageRepository({
    this.perCategory = 6,
    this.withHeat = true,
    this.withDates = false,
  });

  /// 每个分类在本地缓存里放几部。
  final int perCategory;

  /// 剧库带不带热度字段。没有热度的站源要退回「新上线 / 推荐」，不能硬挂
  /// 「热榜」（0.8.38 用户要求）。
  final bool withHeat;

  /// 剧库带不带上线时间。
  final bool withDates;

  /// 每页返回多少部（无限下拉用）。
  static const pageSize = 30;

  static const _categories = ['short_play', 'comic_series', 'ai_series'];

  static const _names = <String, String>{
    'short_play': '真人剧',
    'comic_series': '漫剧',
    'ai_series': 'AI 剧',
  };

  /// `站源|分类|页码`，用来确认点分类入口真的进了那个分类。
  final categoryRequests = <String>[];

  @override
  Future<List<CatalogCategory>> categories(
    String source, {
    bool force = false,
  }) async => const [
    CatalogCategory.all,
    CatalogCategory('short_play', '真人剧'),
    CatalogCategory('comic_series', '漫剧'),
    CatalogCategory('ai_series', 'AI 剧'),
  ];

  /// 本地剧库：每个分类 [perCategory] 部，舞台就是从这里面挑的。
  @override
  Future<CatalogPage> cached(
    String source, {
    String category = '',
    String sort = '',
    int page = 1,
  }) async =>
      CatalogPage([
        for (final id in _categories)
          for (var index = 0; index < perCategory; index++)
            Drama(
              id: 'hongguo:$id:$index',
              source: 'hongguo',
              title: '${_names[id]}第$index部',
              category: _names[id]!,
              episodes: 20 + index,
              heat: withHeat ? '${(perCategory - index) * 10}万' : '',
              onlineDate: withDates
                  ? '2026-11-${(10 + index).toString().padLeft(2, '0')}'
                  : '',
              description: '${_names[id]}第$index部的简介，用来验证轮播上的简介行。',
            ),
      ]);

  @override
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  }) async {
    pages.add(page);
    categoryRequests.add('$source|$category|$page');
    return CatalogPage(
      [
        for (var index = 0; index < pageSize; index++)
          Drama(
            id: 'hongguo:all:${page}_$index',
            source: 'hongguo',
            title: '剧库第$page页第$index部',
            category: '真人剧',
          ),
      ],
      page: page,
      hasMore: page < 3,
    );
  }
}

/// 远端分类菜单只有三个，但本地剧库里还有只在缓存里存在的分类。
///
/// 0.8.40 回归用：用户在「首页展示」里勾的这 3 个"本地分类"，以前会被
/// `_ensureStage` 里"只收 `category:` 前缀"的过滤直接丢掉。
class LocalOnlyRepository extends StageRepository {
  LocalOnlyRepository({super.perCategory = 4});

  static const localNames = ['都市', '逆袭', '甜宠'];

  @override
  Future<CatalogPage> cached(
    String source, {
    String category = '',
    String sort = '',
    int page = 1,
  }) async {
    final base = await super.cached(source, category: category);
    return CatalogPage([
      ...base.items,
      for (final name in localNames)
        for (var index = 0; index < perCategory; index++)
          Drama(
            id: 'hongguo:local:$name:$index',
            source: 'hongguo',
            title: '$name第$index部',
            category: name,
            episodes: 30,
            heat: '${(perCategory - index) * 8}万',
          ),
    ]);
  }
}

void main() {
  Future<LocalStore> mount(
    WidgetTester tester,
    StageRepository repository,
  ) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource('hongguo');
    await tester.pumpWidget(
      DuanjuApp(
        repository: repository,
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    // 分类请求是错开 240ms 发的（避免和首屏那条抢同一把锁），
    // 这里把时间推过去，等它落地。
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    return store;
  }

  testWidgets('discover shows a billboard, category entries and a mixed feed', (
    tester,
  ) async {
    final repository = StageRepository();
    await mount(tester, repository);

    expect(find.byKey(const ValueKey('discover-stage')), findsOneWidget);

    // 1. 热榜轮播：带简介的大卡 + 排名角标。
    expect(find.byKey(const ValueKey('discover-billboard')), findsOneWidget);
    expect(find.text('热榜 1'), findsOneWidget);
    // 0.10.2 起轮播卡播放按钮文案从「立即播放」收紧为「播放」。
    expect(find.text('播放'), findsWidgets);

    // 2. 分类入口：三个分类各 6 部，都够 4 部，所以三张卡全上。
    expect(find.text('3 个入口'), findsOneWidget);
    for (final name in ['真人剧', '漫剧', 'AI 剧']) {
      expect(find.byKey(ValueKey('discover-category-$name')), findsOneWidget);
    }

    // 3. 图文混排：通栏大卡 + 信息行。
    expect(find.text('值得一看'), findsOneWidget);

    // 舞台是读本地缓存的，不该为此多发目录请求。
    // 0.8.41：断言放在滚动之前 —— 「全部剧集」标题行改成吸顶后，
    // scrollUntilVisible 的行程会顺带触发正常的翻页（page 2），
    // 那是列表分页而不是舞台在打目录接口。
    expect(repository.pages, [1]);
    // 舞台末尾的分隔标题，用来和下面的完整剧库区分开。
    // 0.8.40：这行从舞台里搬到了常驻 sliver，390×844 下在折叠线以下，
    // 懒构建要滚一下才出现。页面里有两个 Scrollable（分类条横滑 + 主列表），
    // 必须显式指定主列表那个。
    await tester.scrollUntilVisible(
      find.text('全部剧集'),
      300,
      scrollable: find
          .descendant(
            of: find.byType(CustomScrollView),
            matching: find.byType(Scrollable),
          )
          .first,
    );
    expect(find.text('全部剧集'), findsOneWidget);
    // 刷新（换一批）按钮必须在：顶栏在 390 宽上挤不下第四个图标，所以它挂在
    // 轮播卡上（0.10.2 起窄屏在右上角，不再和底部指示点挤一行）。
    expect(find.byKey(const ValueKey('discover-refresh')), findsOneWidget);
    final board = tester.getRect(
      find.byKey(const ValueKey('discover-billboard')),
    );
    final refresh = tester.getCenter(
      find.byKey(const ValueKey('discover-refresh')),
    );
    expect(refresh.dx, greaterThan(board.center.dx));
    expect(refresh.dy, lessThan(board.top + board.height / 3));
    expect(tester.takeException(), isNull);
  });

  testWidgets('tapping a category entry opens that category', (tester) async {
    final repository = StageRepository();
    await mount(tester, repository);

    await tester.tap(find.byKey(const ValueKey('discover-category-漫剧')));
    await tester.pumpAndSettle();

    expect(repository.categoryRequests, contains('hongguo|comic_series|1'));
    // 进了具体分类，舞台就该让位给这一类的完整列表。
    expect(find.byKey(const ValueKey('discover-stage')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('every category entry really lands on that category', (
    tester,
  ) async {
    final repository = StageRepository();
    await mount(tester, repository);

    // 每个入口都要能进得去、筛选条上的 chip 要真的选中，再从「全部」回到舞台。
    for (final entry in const [
      ('真人剧', 'short_play', 'category:真人剧'),
      ('漫剧', 'comic_series', 'category:漫剧'),
      ('AI 剧', 'ai_series', 'category:AI 剧'),
    ]) {
      await tester.tap(find.byKey(ValueKey('discover-category-${entry.$1}')));
      await tester.pumpAndSettle();

      expect(
        repository.categoryRequests,
        contains('hongguo|${entry.$2}|1'),
        reason: '${entry.$1} 没请求到对应分类',
      );
      expect(find.byKey(const ValueKey('discover-stage')), findsNothing);
      // 关键断言：筛选条上这个分类的 chip 必须处于选中态。id 没落到真实分类
      // 上时（例如退化成整库第一页）这个 chip 是不会亮的。
      final chip = tester.widget<ChoiceChip>(
        find.byKey(ValueKey('category-${entry.$3}')),
      );
      expect(chip.selected, isTrue, reason: '${entry.$1} 的 chip 没点亮');

      // 回到「全部」（`CatalogCategory.all` 的 id 是空串，chip key 就是
      // `category-`），舞台应该重新出现。
      await tester.tap(find.byKey(const ValueKey('category-')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('discover-stage')), findsOneWidget);
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('sources without a ranking fall back to newest first', (
    tester,
  ) async {
    // 没有热度字段的站源：角标不能写「热榜」，按上线时间倒序。
    final repository = StageRepository(withHeat: false, withDates: true);
    await mount(tester, repository);

    expect(find.text('新上线 1'), findsOneWidget);
    expect(find.text('热榜 1'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a source with neither heat nor dates still shows a carousel', (
    tester,
  ) async {
    final repository = StageRepository(withHeat: false);
    await mount(tester, repository);

    expect(find.text('推荐 1'), findsOneWidget);
    expect(find.byKey(const ValueKey('discover-billboard')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('换一批 pulls the next slice of the billboard', (tester) async {
    final repository = StageRepository();
    await mount(tester, repository);

    expect(find.text('热榜 1'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('discover-refresh')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 600));

    // 18 部候选，第一批 1-5，换一批之后是 6-10。
    expect(find.text('热榜 6'), findsOneWidget);
    expect(find.text('热榜 1'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('home picks which categories are shown, and remembers it', (
    tester,
  ) async {
    final repository = StageRepository();
    final store = await mount(tester, repository);
    expect(find.byKey(const ValueKey('discover-category-漫剧')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('catalog-categories-all')));
    await tester.pumpAndSettle();
    await tester.tap(
      find.byKey(const ValueKey('category-panel-edit-sections')),
    );
    await tester.pumpAndSettle();

    // 多选面板：勾选状态就是当前展示的这三张卡。
    expect(find.text('首页展示分类'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('section-pick-漫剧')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('section-picker-done')));
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('discover-category-漫剧')), findsNothing);
    expect(find.byKey(const ValueKey('discover-category-真人剧')), findsOneWidget);
    expect(store.discoverSections, isNot(contains('漫剧')));
    expect(store.discoverSections.length, 2);
    expect(tester.takeException(), isNull);
  });

  testWidgets('explicitly picked categories all show up with a thin cache', (
    tester,
  ) async {
    // 0.8.39 回归：站源菜单里每个分类本地都只有 2 部（不足 _minSectionItems）。
    // 旧版先用 counts>=4 过滤候选，用户就算在「首页展示」里勾了三个，
    // 最后也只剩一个达标分类 —— "不管怎么设置都只有一个分类"。
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource('hongguo');
    await store.setDiscoverSections(['真人剧', '漫剧', 'AI 剧']);
    final repository = StageRepository(perCategory: 2);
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

    expect(find.text('3 个入口'), findsOneWidget);
    for (final name in ['真人剧', '漫剧', 'AI 剧']) {
      expect(
        find.byKey(ValueKey('discover-category-$name')),
        findsOneWidget,
        reason: '$name 被用户勾了却没显示',
      );
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('locally cached categories picked by the user still show up', (
    tester,
  ) async {
    // 0.8.40 回归：远端分类菜单只有 真人剧 / 漫剧 / AI 剧 三个，本地剧库里
    // 还有 都市 / 逆袭 / 甜宠 三个"只在缓存里存在"的分类。用户勾了 6 个，
    // 旧版 `available` 只收 `category:` 前缀的远端分类，另外 3 个被
    // `byName.containsKey(name)` 丢掉 —— "勾 6 个只显示 3 个"。
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource('hongguo');
    const picked = ['真人剧', '漫剧', 'AI 剧', '都市', '逆袭', '甜宠'];
    await store.setDiscoverSections(picked);
    await tester.pumpWidget(
      DuanjuApp(
        repository: LocalOnlyRepository(),
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    expect(find.text('6 个入口'), findsOneWidget);
    for (final name in picked) {
      expect(
        find.byKey(ValueKey('discover-category-$name')),
        findsOneWidget,
        reason: '$name 被用户勾了却没显示',
      );
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：已保存的首页分类不会因为暂时缺分类菜单被覆盖', (
    tester,
  ) async {
    // 更新后首启：分类菜单还没回来 / 本地剧库还没补齐时，用户以前保存的
    // 分类里有一部分暂时对不上 `byName`。旧版 `_ensureStage` 会把过滤后的
    // 子集当成「用户的选择」回写，覆盖掉已保存的配置 —— 表现就是每次更新
    // 后首页分类保存丢失。这里要求：已保存的清单永远不被自动覆盖。
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource('hongguo');
    const picked = ['真人剧', '漫剧', 'AI 剧', '都市', '逆袭', '甜宠'];
    await store.setDiscoverSections(picked);
    // 这个仓库的本地剧库只有 真人剧 / 漫剧 / AI 剧，后三个名字对不上。
    final repository = StageRepository();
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
    await tester.pump(const Duration(milliseconds: 300));

    expect(
      store.discoverSections,
      containsAll(picked),
      reason: '暂时对不上的分类名字被过滤后，不能把子集回写覆盖用户保存的清单',
    );
    expect(store.discoverSections.length, picked.length);
    expect(tester.takeException(), isNull);
  });

  testWidgets('scrolling near the bottom pulls the next catalog page', (
    tester,
  ) async {
    final repository = StageRepository();
    await mount(tester, repository);
    expect(repository.pages, [1]);

    final list = find.byType(CustomScrollView).first;
    for (var attempt = 0; attempt < 16; attempt++) {
      await tester.drag(list, const Offset(0, -1200));
      await tester.pumpAndSettle();
      if (repository.pages.contains(2)) break;
    }
    expect(repository.pages, contains(2));
    expect(tester.takeException(), isNull);
  });
}
