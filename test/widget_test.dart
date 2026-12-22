import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/remote_widgets.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

void main() {
  Future<LocalStore> store() async {
    // 0.9.0：普通/黑洞互斥作用域，默认普通。这里保持默认（不预置作用域）：
    // 首屏要断言红果的「测试短剧」，而红果属于普通作用域；黄豆在黑洞作用域，
    // 用例里点「切换到黑洞站源」进去。
    // 0.9.3 彩蛋：作用域切换入口默认隐藏，只有触发彩蛋（关于页长按作者 3 秒）
    // 才出现。这里预置已解锁，专注测切换流程；彩蛋本身见 egg_unlock_test.dart。
    SharedPreferences.setMockInitialValues(const <String, Object>{
      'eggUnlocked': true,
    });
    return LocalStore(await SharedPreferences.getInstance());
  }

  Widget catalogApp(FixtureRepository repository, LocalStore local) =>
      DuanjuApp(
        repository: repository,
        store: local,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      );

  for (final size in [const Size(390, 844), const Size(1280, 800)]) {
    testWidgets('catalog, VIP filter and fresh details at $size', (
      tester,
    ) async {
      tester.view.physicalSize = size;
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      final repository = FixtureRepository();
      final local = await store();
      addTearDown(local.dispose);
      await tester.pumpWidget(catalogApp(repository, local));
      await tester.pumpAndSettle();
      expect(find.byTooltip('VIP：隐藏'), findsNothing);
      expect(find.text('测试短剧'), findsOneWidget);
      if (allSourcesEnabled) {
        // 0.9.0：黄豆在黑洞作用域，先点弹窗里的切换按钮过去。
        await tester.tap(find.byKey(const ValueKey('source-switch')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('scope-confirm')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const ValueKey('blackhole-password')),
          'github-zhenguojianTV',
        );
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('blackhole-submit')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-clear')));
        await tester.pumpAndSettle();
        await tester.tap(find.text('黄豆'));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-confirm')));
        await tester.pumpAndSettle();
        expect(find.text('会员测试剧'), findsNothing);
        expect(find.byTooltip('VIP：隐藏'), findsOneWidget);
        await tester.tap(find.byTooltip('VIP：隐藏'));
        await tester.pumpAndSettle();
        expect(find.byTooltip('VIP：显示'), findsOneWidget);
        // 0.9.4：舞台为空时刷新也会重建（修切源/刷新后轮播、分类不加载），
        // 所以 VIP 放开后剧名会同时出现在轮播大标题和卡片标题上。
        expect(find.text('会员测试剧'), findsWidgets);
        await tester.tap(find.byTooltip('VIP：显示'));
        await tester.pumpAndSettle();
        // 后续断言要回到红果（「测试短剧」）的详情，先切回普通作用域。
        await tester.tap(find.byKey(const ValueKey('source-switch')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('scope-confirm')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-clear')));
        await tester.pumpAndSettle();
        await tester.tap(find.text('红果'));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('source-sheet-confirm')));
        await tester.pumpAndSettle();
        // 0.9.0：切回普通作用域后应当只剩红果那批。
        // 注意列表里可能有多个「测试短剧」文本（舞台标题 + 卡片标题）：
        // 0.9.0 起分类/舞台在首帧固定下来，轮播会稳定地同时渲染剧名。
        expect(find.text('测试短剧'), findsWidgets);
      } else {
        expect(find.text('黄豆'), findsNothing);
        // 红果鉴分发线里没有黑洞站源：既没有 VIP 过滤入口，黄豆那部
        // 「会员测试剧」也不在允许的站源里，压根不会出现。
        expect(find.byTooltip('VIP：隐藏'), findsNothing);
        expect(find.byTooltip('VIP：显示'), findsNothing);
        expect(find.text('会员测试剧'), findsNothing);
      }
      // 0.9.0：VIP 过滤是**黄豆自己的能力**，离开黄豆分组就不再隐藏会员剧
      // （红果等普通站源没有这个开关）。这条断言只在黄豆作用域里成立，
      // 所以放在上面那个分支里，不再跨作用域统一断言。
      // 0.9.0：舞台首帧固定后，同一部剧的名字会同时出现在轮播大标题和
      // 卡片标题上；大标题不可点，取字号 14 的那张卡片标题。
      final card = find.byWidgetPredicate(
        (w) => w is Text && w.data == '测试短剧' && w.style?.fontSize == 14,
      );
      await tester.ensureVisible(card);
      await tester.pumpAndSettle();
      await tester.tap(card);
      await tester.pumpAndSettle();
      expect(repository.detailCalls, 1);
      expect(find.byKey(const ValueKey('episode-2')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('follow-status')));
      await tester.pumpAndSettle();
      await tester.tap(find.byType(CheckedPopupMenuItem<String>).first);
      await tester.pumpAndSettle();
      expect(local.isFavorite(FixtureRepository.free.id), isTrue);
      for (final episode in [1, 2]) {
        await local.saveWatch(
          WatchEntry(
            drama: FixtureRepository.free,
            episode: episode,
            position: 18.5,
            duration: 90,
            updatedAt: DateTime.now(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('继续播放 · 第 $episode 集'), findsOneWidget);
        for (final number in [1, 2]) {
          final button = tester.widget<RemoteEpisodeButton>(
            find.byKey(ValueKey('episode-$number')),
          );
          expect(button.current, number == episode);
        }
      }
      await local.clearHistory();
      await tester.pumpAndSettle();
      expect(find.text('立即播放'), findsOneWidget);
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('failed catalog retries silently without showing errors', (
    tester,
  ) async {
    final repository = FixtureRepository()..fail = true;
    final local = await store();
    addTearDown(local.dispose);
    await tester.pumpWidget(catalogApp(repository, local));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 200));
    // 0.8.38：加载失败不往发现页抛任何错误文案 / 重试按钮，只留加载态。
    expect(find.text('暂时无法加载'), findsNothing);
    expect(find.text('重试'), findsNothing);
    expect(find.textContaining('超时'), findsNothing);
    // 后台按退避自动重试：站源恢复后不用用户操作，内容自己出现。
    repository.fail = false;
    await tester.pump(const Duration(seconds: 5));
    await tester.pumpAndSettle();
    expect(find.text('测试短剧'), findsOneWidget);
  });

  testWidgets('fresh disk catalog skips the network and resumes pagination', (
    tester,
  ) async {
    final repository = FixtureRepository();
    repository.cachedPages['hongguo'] = CatalogPage(
      [FixtureRepository.free],
      fresh: true,
      page: 3,
      hasMore: true,
    );
    final local = await store();
    addTearDown(local.dispose);
    await tester.pumpWidget(catalogApp(repository, local));
    await tester.pumpAndSettle();
    expect(find.text('测试短剧'), findsOneWidget);
    expect(repository.requests, isEmpty);
    await tester.scrollUntilVisible(
      find.text('加载更多'),
      200,
      scrollable: find.descendant(
        of: find.byType(CustomScrollView),
        matching: find.byType(Scrollable),
      ),
    );
    await tester.tap(find.text('加载更多'));
    await tester.pumpAndSettle();
    expect(repository.pages, [4]);
    final refresh = find.byKey(const ValueKey('catalog-refresh'));
    if (refresh.evaluate().isNotEmpty) {
      await tester.tap(refresh);
    } else {
      await tester.tap(find.byTooltip('更多'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('更新剧库'));
    }
    await tester.pumpAndSettle();
    expect(repository.pages, [4, 1]);
    expect(repository.forced, [false, true]);
    expect(tester.takeException(), isNull);
  });

  testWidgets('stale disk catalog remains usable when refresh fails', (
    tester,
  ) async {
    final repository = FixtureRepository()..fail = true;
    repository.cachedPages['hongguo'] = CatalogPage([FixtureRepository.free]);
    final local = await store();
    addTearDown(local.dispose);
    await tester.pumpWidget(catalogApp(repository, local));
    await tester.pumpAndSettle();
    // 缓存内容照常可用；刷新失败**不再**在发现页亮错误横幅（0.8.38）。
    expect(find.text('测试短剧'), findsOneWidget);
    expect(find.text('合成网络错误'), findsNothing);
    expect(find.text('暂时无法加载'), findsNothing);
    expect(repository.requests, ['hongguo']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('scope switch can toggle back and forth inside one source sheet', (
    tester,
  ) async {
    if (!allSourcesEnabled) return;
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    final repository = FixtureRepository();
    final local = await store();
    addTearDown(local.dispose);
    await tester.pumpWidget(catalogApp(repository, local));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('source-switch')));
    await tester.pumpAndSettle();
    // 普通 → 黑洞：首次要口令。
    await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('scope-confirm')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('blackhole-password')),
      SourceSite.blackholePassword,
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('blackhole-submit')));
    await tester.pumpAndSettle();
    expect(find.text('切换到普通站源'), findsOneWidget);
    // 黑洞 → 普通：同一个弹窗内要能切回去（0.9.0 曾卡住：目标按存档作用域算）。
    await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('scope-confirm')));
    await tester.pumpAndSettle();
    expect(find.text('切换到黑洞站源'), findsOneWidget);
    expect(find.byKey(const ValueKey('blackhole-password')), findsNothing);
    // 再切回黑洞：已解锁过，不再问口令。
    await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('scope-confirm')));
    await tester.pumpAndSettle();
    expect(find.text('切换到普通站源'), findsOneWidget);
    expect(find.byKey(const ValueKey('blackhole-password')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });

  test('watch progress and favorites survive a new store', () async {
    final local = await store();
    await local.saveWatch(
      WatchEntry(
        drama: FixtureRepository.free,
        episode: 2,
        position: 18.5,
        duration: 90,
        updatedAt: DateTime.now(),
      ),
    );
    await local.toggleFavorite(FixtureRepository.free);
    final restored = LocalStore(local.preferences);
    expect(restored.watched(FixtureRepository.free.id)?.position, 18.5);
    expect(restored.watched(FixtureRepository.free.id)?.episode, 2);
    expect(restored.isFavorite(FixtureRepository.free.id), isTrue);
    local.dispose();
    restored.dispose();
  });
}
