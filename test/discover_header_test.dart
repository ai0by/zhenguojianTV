import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/catalog_sort.dart';
import 'package:duanju_app/home_screen.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/remote_widgets.dart';
import 'package:duanju_app/tv_splash.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

/// 0.8.41 的发现页交互回归：
/// 1. 开屏从第一帧就在，不再"先黑几秒"；
/// 2. 「全部剧集」标题行吸顶；
/// 3. 点「多选」不再把列表拉回顶部；
/// 4. 排序与筛选搬到标题行（`open-catalog-view`）。
class _ManyDramasRepository extends FixtureRepository {
  _ManyDramasRepository() {
    cachedPages['hongguo'] = CatalogPage(
      [
        for (var index = 0; index < 60; index++)
          Drama(
            id: 'hongguo:$index',
            source: 'hongguo',
            title: '合成剧集 $index',
            episodes: 2,
            heat: '${index + 1}万',
            releaseStatus: index.isEven ? 'ongoing' : 'finished',
          ),
      ],
      page: 1,
      hasMore: false,
    );
  }

  @override
  bool get supportsDownloads => true;

  @override
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  }) async => cachedPages[source] ?? CatalogPage([]);
}

void main() {
  void viewport(WidgetTester tester, Size size, {double scale = 1}) {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    tester.platformDispatcher.textScaleFactorTestValue = scale;
    addTearDown(tester.view.reset);
    addTearDown(tester.platformDispatcher.clearTextScaleFactorTestValue);
  }

  Future<LocalStore> create() async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSource('hongguo');
    return store;
  }

  Future<void> mount(WidgetTester tester) async {
    final store = await create();
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: _ManyDramasRepository(),
          store: store,
          initialTab: 1,
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
  }

  ScrollPosition positionOf(WidgetTester tester) => tester
      .state<ScrollableState>(
        find
            .descendant(
              of: find.byType(CustomScrollView),
              matching: find.byType(Scrollable),
            )
            .first,
      )
      .position;

  testWidgets('开屏第一帧就在，初始化完成后才淡出', (tester) async {
    viewport(tester, const Size(390, 844));
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    final ready = ValueNotifier<bool>(false);

    await tester.pumpWidget(
      DuanjuApp(
        repository: FixtureRepository(),
        bootstrapError: '合成初始化失败',
        shellReady: ready,
      ),
    );
    await tester.pump();

    // 初始化还没完成：开屏已经在画（品牌动画 + 加载条），而不是纯黑。
    expect(find.byType(TvSplashSurface), findsOneWidget);
    expect(find.text('正在准备片库…'), findsOneWidget);

    ready.value = true;
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 1200));
    // 0.8.41：白底开屏淡出改成 320ms（原来是 240ms），这里要多等一点。
    await tester.pump(const Duration(milliseconds: 400));

    expect(find.byType(TvSplashSurface), findsNothing);
    expect(find.text('初始化失败'), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('全部剧集标题行滚过之后吸在顶部', (tester) async {
    viewport(tester, const Size(390, 844));
    await mount(tester);

    await tester.drag(find.byType(CustomScrollView), const Offset(0, -900));
    await tester.pump();
    final pinnedTop = tester.getTopLeft(find.text('全部剧集')).dy;
    expect(pinnedTop, lessThan(120));

    await tester.drag(find.byType(CustomScrollView), const Offset(0, -400));
    await tester.pump();
    expect(
      tester.getTopLeft(find.text('全部剧集')).dy,
      closeTo(pinnedTop, .5),
      reason: '吸顶后继续滚动，标题行不能跟着走',
    );
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('点「多选」不改变列表位置', (tester) async {
    viewport(tester, const Size(390, 844));
    await mount(tester);

    await tester.drag(find.byType(CustomScrollView), const Offset(0, -700));
    await tester.pump();
    final before = positionOf(tester).pixels;
    expect(before, greaterThan(0));

    await tester.tap(find.byKey(const ValueKey('select-catalog-dramas')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    expect(
      positionOf(tester).pixels,
      closeTo(before, .5),
      reason: '进入多选只切换状态，不能重建滚动视图导致跳回顶部',
    );
    expect(find.byKey(const ValueKey('cancel-catalog-selection')), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('排序与筛选入口在标题行，点击在下方行内展开', (tester) async {
    viewport(tester, const Size(390, 844));
    await mount(tester);

    final entry = find.byKey(const ValueKey('open-catalog-view'));
    expect(entry, findsOneWidget);
    await tester.tap(entry);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.text('排序与筛选'), findsOneWidget);
    // 0.9.2：行内卡片，不是底部弹窗 —— 没有遮罩，标题行入口还在原位。
    expect(find.byType(BottomSheet), findsNothing);
    expect(entry, findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('筛选入口显示「筛选」，展开面板可上下滑动', (tester) async {
    viewport(tester, const Size(390, 640));
    final store = await create();
    final repository = _ManyDramasRepository();
    repository.cachedPages['hongguo'] = CatalogPage(
      [
        for (var index = 0; index < 40; index++)
          Drama(
            id: 'hongguo:$index',
            source: 'hongguo',
            title: '合成剧集 $index',
            episodes: 2,
            tags: ['标签$index'],
          ),
      ],
      page: 1,
      hasMore: false,
    );
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: repository,
          store: store,
          initialTab: 1,
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    final entry = find.byKey(const ValueKey('open-catalog-view'));
    expect(
      find.descendant(of: entry, matching: find.text('筛选')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: entry, matching: find.text('默认顺序')),
      findsNothing,
    );

    await tester.tap(entry);
    await tester.pumpAndSettle();
    final panelScroll = find.byKey(const ValueKey('catalog-view-scroll'));
    expect(panelScroll, findsOneWidget);
    final position = tester
        .state<ScrollableState>(
          find.descendant(of: panelScroll, matching: find.byType(Scrollable)),
        )
        .position;
    expect(position.maxScrollExtent, greaterThan(0));
    await tester.drag(panelScroll, const Offset(0, -240));
    await tester.pumpAndSettle();
    expect(position.pixels, greaterThan(0));
    await tester.pumpWidget(const SizedBox.shrink());
  });

  // 0.9.2：面板改成行内卡片后，收起靠标题行胶囊再点一次或面板右上角
  // 的收起按钮，不再依赖下拉手势。
  testWidgets('排序与筛选面板可以收起，再点入口重新展开', (tester) async {
    viewport(tester, const Size(390, 844));
    await mount(tester);

    final entry = find.byKey(const ValueKey('open-catalog-view'));
    await tester.tap(entry);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.text('排序与筛选'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('catalog-view-close')));
    await tester.pumpAndSettle();
    expect(find.text('排序与筛选'), findsNothing);

    await tester.tap(entry);
    await tester.pumpAndSettle();
    expect(find.text('排序与筛选'), findsOneWidget);

    // 再点一次标题行胶囊也能收起。
    await tester.tap(entry);
    await tester.pumpAndSettle();
    expect(find.text('排序与筛选'), findsNothing);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('点选排序 / 状态即生效，不用再按应用', (tester) async {
    viewport(tester, const Size(390, 844));
    final store = await create();
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: _ManyDramasRepository(),
          store: store,
          initialTab: 1,
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    await tester.tap(find.byKey(const ValueKey('open-catalog-view')));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const ValueKey('catalog-sort-heat')));
    await tester.tap(find.byKey(const ValueKey('catalog-sort-heat')));
    await tester.pumpAndSettle();
    expect(store.catalogView.sort, CatalogSort.heat);
    expect(find.text('排序与筛选'), findsOneWidget);

    await tester.ensureVisible(
      find.byKey(const ValueKey('catalog-release-ongoing')),
    );
    await tester.tap(find.byKey(const ValueKey('catalog-release-ongoing')));
    await tester.pumpAndSettle();
    expect(store.catalogView.release, 'ongoing');

    // 重置把排序与筛选恢复默认（列表为空时不会出现空态，这里只查存储）。
    await tester.tap(find.byKey(const ValueKey('catalog-view-reset')));
    await tester.pumpAndSettle();
    expect(store.catalogView.sort, CatalogSort.source);
    expect(store.catalogView.release, '');
    await tester.pumpWidget(const SizedBox.shrink());
  });

  // 0.9.2：标签筛选可多选（与语义），全部筛掉时给出「清除筛选」的出路。
  testWidgets('标签筛选可多选，筛空后可以一键清除', (tester) async {
    viewport(tester, const Size(390, 844));
    final store = await create();
    final repository = _ManyDramasRepository();
    repository.cachedPages['hongguo'] = CatalogPage(
      [
        for (var index = 0; index < 30; index++)
          Drama(
            id: 'hongguo:$index',
            source: 'hongguo',
            title: '合成剧集 $index',
            episodes: 2,
            tags: [index < 15 ? '甜宠' : '逆袭'],
          ),
      ],
      page: 1,
      hasMore: false,
    );
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: repository,
          store: store,
          initialTab: 1,
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    await tester.tap(find.byKey(const ValueKey('open-catalog-view')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('catalog-tag-甜宠')), findsOneWidget);
    expect(find.byKey(const ValueKey('catalog-tag-逆袭')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('catalog-tag-甜宠')));
    await tester.pumpAndSettle();
    expect(store.catalogView.tags, {'甜宠'});
    final chip = find.byKey(const ValueKey('open-catalog-view'));
    expect(
      find.descendant(of: chip, matching: find.text('筛选·1')),
      findsOneWidget,
    );

    // 再选一个「逆袭」：与语义 → 一部都不剩 → 空态给出「清除筛选」。
    await tester.tap(find.byKey(const ValueKey('catalog-tag-逆袭')));
    await tester.pumpAndSettle();
    expect(store.catalogView.tags, {'甜宠', '逆袭'});
    expect(find.text('没有符合筛选的短剧'), findsOneWidget);

    await tester.tap(find.text('清除筛选'));
    await tester.pumpAndSettle();
    expect(store.catalogView.tags, isEmpty);
    expect(find.text('没有符合筛选的短剧'), findsNothing);
    expect(find.byKey(const ValueKey('open-catalog-view')), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  // 0.9.2：标签筛选扩到野果 / 黄果AI / 黄果旧版 / 51 / 黄剧。
  testWidgets(
    '野果的标签筛选也走行内面板',
    (tester) async {
      viewport(tester, const Size(390, 844));
      SharedPreferences.setMockInitialValues({
        'sourceScope': SourceScope.blackhole.id,
        'scopeUnlocked': true,
      });
      final store = LocalStore(await SharedPreferences.getInstance());
      addTearDown(store.dispose);
      await store.setSource('yeguo');
      final repository = _ManyDramasRepository();
      repository.cachedPages['yeguo'] = CatalogPage(
        [
          for (var index = 0; index < 12; index++)
            Drama(
              id: 'yeguo:$index',
              source: 'yeguo',
              title: '野果剧集 $index',
              episodes: 2,
              tags: [index < 6 ? '都市' : '悬疑'],
            ),
        ],
        page: 1,
        hasMore: false,
      );
      await tester.pumpWidget(
        MaterialApp(
          home: HomeScreen(
            repository: repository,
            store: store,
            initialTab: 1,
          ),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));

      await tester.tap(find.byKey(const ValueKey('open-catalog-view')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('catalog-tag-都市')), findsOneWidget);
      expect(find.byKey(const ValueKey('catalog-tag-悬疑')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('catalog-tag-都市')));
      await tester.pumpAndSettle();
      expect(store.catalogView.tags, {'都市'});
      await tester.pumpWidget(const SizedBox.shrink());
    },
    skip: !allSourcesEnabled,
  );

  // 0.9.2：只勾标签筛选时，标题行外面的胶囊之前仍显示排序名（默认顺序），
  // 看不出列表被筛过；现在统一显示「已筛选」。
  testWidgets('只勾标签筛选时外面胶囊显示「已筛选」', (tester) async {
    viewport(tester, const Size(390, 844));
    final store = await create();
    final repository = _ManyDramasRepository();
    // 标签筛选会把没有标签的剧全筛掉；给几条带标签的剧，列表非空时
    // 标题行（`open-catalog-view`）才会渲染出来。
    repository.cachedPages['hongguo'] = CatalogPage(
      [
        for (var index = 0; index < 30; index++)
          Drama(
            id: 'hongguo:$index',
            source: 'hongguo',
            title: '合成剧集 $index',
            episodes: 2,
            tags: const ['甜宠'],
          ),
      ],
      page: 1,
      hasMore: false,
    );
    await store.setCatalogView(const CatalogView(tags: {'甜宠'}));
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: repository,
          store: store,
          initialTab: 1,
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    final chip = find.byKey(const ValueKey('open-catalog-view'));
    expect(
      find.descendant(of: chip, matching: find.text('筛选·1')),
      findsOneWidget,
    );
    expect(
      find.descendant(of: chip, matching: find.text('默认顺序')),
      findsNothing,
    );
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('320 宽 + 2 倍字体下标题行不溢出', (tester) async {
    viewport(tester, const Size(320, 640), scale: 2);
    await mount(tester);
    expect(tester.takeException(), isNull);
    expect(find.text('全部剧集'), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  // 0.8.42：站源下拉和「刷剧」在同一行并排，必须等高。
  //
  // 原来站源是 minHeight 40 + 圆角 12 + 16px 字，刷剧是 33 + 全圆胶囊 + 13px
  // 字，一行里高低不齐（用户反馈"站源的下拉框明显比刷剧高了"）。现在两边
  // 共用 topBarChipHeight，外层再套 IntrinsicHeight + stretch 兜住大字号。
  testWidgets('站源下拉与刷剧按钮等高（含 2 倍字号）', (tester) async {
    for (final scale in [1.0, 2.0]) {
      viewport(tester, const Size(390, 844), scale: scale);
      await mount(tester);

      final pill = tester.getRect(find.byKey(const ValueKey('source-switch')));
      final chip = tester.getRect(
        find.byKey(const ValueKey('discover-feed-entry')),
      );
      expect(
        pill.height,
        closeTo(chip.height, .01),
        reason: 'scale=$scale：两个胶囊必须等高',
      );
      expect(
        pill.top,
        closeTo(chip.top, .01),
        reason: 'scale=$scale：顶沿也要对齐，否则看着一高一低',
      );
      expect(pill.height, greaterThanOrEqualTo(topBarChipHeight - .01));
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    }
  });
}
