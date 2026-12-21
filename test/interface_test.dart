import 'dart:async';

import 'package:duanju_app/app_theme.dart';
import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/downloads_screen.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/widgets.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'interface_fixtures.dart';
import 'player_fixtures.dart';

void main() {
  Future<LocalStore> localStore() async {
    // 0.9.0：普通/黑洞是互斥作用域，默认普通（红果等普通站源可见）。
    // 需要黑洞站源的用例（黄豆）自己点弹窗里的切换按钮进去，不再预置作用域——
    // 预置黑洞会让红果消失，海报对齐那组用例就只剩 2 张卡。
    // 0.9.3 彩蛋：作用域切换入口默认隐藏，这里预置彩蛋已解锁，
    // 让这组用例继续覆盖切换与口令流程（彩蛋本身见 egg_unlock_test.dart）。
    SharedPreferences.setMockInitialValues(const <String, Object>{
      'eggUnlocked': true,
    });
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    return store;
  }

  void viewport(WidgetTester tester, Size size, [double scale = 1]) {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    tester.platformDispatcher.textScaleFactorTestValue = scale;
    addTearDown(tester.view.reset);
    addTearDown(tester.platformDispatcher.clearTextScaleFactorTestValue);
  }

  Widget catalogApp(
    InterfaceRepository repository,
    LocalStore store, {
    bool television = false,
  }) => DuanjuApp(
    repository: repository,
    store: store,
    television: television,
    initialTab: 1,
    feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
  );

  testWidgets(
    'refresh rotates during a request and stops after success or failure',
    (tester) async {
      // >=400px 时刷新按钮直接显示；更窄的手机按当前设计放进“更多”菜单。
      viewport(tester, const Size(420, 844));
      final repository = InterfaceRepository();
      final store = await localStore();
      await tester.pumpWidget(catalogApp(repository, store));
      await tester.pumpAndSettle();
      final refresh = find.byKey(const ValueKey('catalog-refresh'));
      final rotation = find.descendant(
        of: refresh,
        matching: find.byType(RotationTransition),
      );
      final button = find.descendant(
        of: refresh,
        matching: find.byType(IconButton),
      );
      for (final fails in [false, true]) {
        final pending = Completer<CatalogPage>();
        repository.pendingCatalog = pending;
        final requests = repository.requests.length;
        await tester.tap(refresh);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 150));
        final firstAngle = tester.widget<RotationTransition>(rotation).turns.value;
        await tester.pump(const Duration(milliseconds: 250));
        expect(
          tester.widget<RotationTransition>(rotation).turns.value,
          isNot(firstAngle),
        );
        expect(tester.widget<IconButton>(button).onPressed, isNull);
        expect(find.text('短标题'), findsWidgets);
        await tester.tap(refresh);
        expect(repository.requests.length, requests + 1);
        repository.pendingCatalog = null;
        if (fails) {
          pending.completeError(AppFailure('合成更新失败'));
        } else {
          pending.complete(CatalogPage(repository.dramas('hongguo')));
        }
        await tester.pumpAndSettle();
        expect(tester.widget<RotationTransition>(rotation).turns.value, 0);
        expect(tester.widget<IconButton>(button).onPressed, isNotNull);
        expect(find.text('短标题'), findsWidgets);
        // 0.8.38：加载失败不再在发现页展示任何错误文案或「重试」按钮，
        // 已有的列表原地保留，后台自己重试。
        if (fails) {
          expect(find.text('合成更新失败'), findsNothing);
          expect(find.text('重试'), findsNothing);
        }
      }
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets('only Huangdou exposes and applies the persistent VIP filter', (
    tester,
  ) async {
    viewport(tester, const Size(390, 844));
    final repository = InterfaceRepository();
    final store = await localStore();
    await tester.pumpWidget(catalogApp(repository, store));
    await tester.pumpAndSettle();
    /// 弹窗内当前作用域的按钮文案 —— 由弹窗内 `_scope` 副本决定，
    /// 是唯一能反映「用户刚点了切换」的信号（切换不到按「确定」不落盘）。
    bool sheetInBlackhole() =>
        find.text('切换到普通站源').evaluate().isNotEmpty;

    Future<void> select(String name) async {
      if (SourceGroup.fromSources(SourceSite.displayValues).length <= 1) return;
      // 0.9.0：普通/黑洞作用域互斥，弹窗只列当前作用域的站源。目标站源不在
      // 当前作用域时，得先点「切换到…站源」把作用域切过去，否则列表里根本
      // 没有那个分组（黄豆在黑洞，红果在普通）。
      final blackhole = SourceGroup.fromSources(
        SourceSite.displayValues,
      ).any((group) => group.name == name && SourceSite.isBlackhole(group.id));
      await tester.tap(find.byKey(const ValueKey('source-switch')));
      await tester.pumpAndSettle();
      final scopeKey = find.byKey(const ValueKey('source-sheet-scope'));
      if (sheetInBlackhole() != blackhole && scopeKey.evaluate().isNotEmpty) {
        await tester.tap(scopeKey);
        await tester.pumpAndSettle();
        if (find.byKey(const ValueKey('scope-confirm')).evaluate().isNotEmpty) {
          await tester.tap(find.byKey(const ValueKey('scope-confirm')));
          await tester.pumpAndSettle();
        }
        // 首次进黑洞要口令；解锁过一次后不再弹。
        final password = find.byKey(const ValueKey('blackhole-password'));
        if (password.evaluate().isNotEmpty) {
          await tester.enterText(password, 'github-zhenguojianTV');
          await tester.pumpAndSettle();
          await tester.tap(find.byKey(const ValueKey('blackhole-submit')));
          await tester.pumpAndSettle();
        }
      }
      await tester.tap(find.byKey(const ValueKey('source-sheet-clear')));
      await tester.pumpAndSettle();
      // 0.8.11 起站源变多（新增四个苹果CMS 采集站），后面的条目在 390×844 上
      // 会落到弹窗可视区之外；不先滚到可见位置，tap 会打空、弹窗随后被关掉，
      // 再找 source-sheet-confirm 就直接失败。
      final target = find.text(name).last;
      await tester.ensureVisible(target);
      await tester.pumpAndSettle();
      await tester.tap(target);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('source-sheet-confirm')));
      await tester.pumpAndSettle();
    }

    // 0.9.0：作用域互斥后，两个作用域的分组要分别遍历——普通作用域里
    // 根本看不到黄豆，黑洞作用域里也看不到红果。
    for (final blackhole in [false, true]) {
      final groups = SourceGroup.fromSources(
        SourceSite.displayValues.where(
          (site) => SourceSite.isBlackhole(site.id) == blackhole,
        ),
      );
      for (final group in groups) {
        await select(group.name);
        if (group.id == 'huangdou') {
          expect(find.text('会员合成剧'), findsNothing);
          await tester.tap(find.byTooltip('VIP：隐藏'));
          await tester.pumpAndSettle();
          expect(find.text('会员合成剧'), findsOneWidget);
        } else {
          expect(find.byTooltip('VIP：隐藏'), findsNothing);
          expect(find.byTooltip('VIP：显示'), findsNothing);
          expect(find.text('会员合成剧'), findsWidgets);
        }
      }
    }
    if (!allSourcesEnabled) {
      for (final source in SourceSite.knownValues.skip(1)) {
        expect(find.widgetWithText(ChoiceChip, source.name), findsNothing);
      }
      return;
    }
    await select('黄豆');
    expect(find.byTooltip('VIP：显示'), findsOneWidget);
    await tester.tap(find.byTooltip('VIP：显示'));
    await tester.pumpAndSettle();
    expect(store.hideVip, isTrue);
    await select('红果');
    expect(find.text('会员合成剧'), findsOneWidget);
    expect(find.textContaining('VIP：'), findsNothing);
  });

  for (final layout in [
    (const Size(390, 844), 1.0, false),
    (const Size(320, 844), 2.0, false),
    (const Size(1280, 800), 1.0, false),
    (const Size(960, 540), 1.0, true),
  ]) {
    testWidgets('posters align across catalog and saved pages at $layout', (
      tester,
    ) async {
      viewport(tester, layout.$1, layout.$2);
      final repository = InterfaceRepository();
      final store = await localStore();
      for (final drama in repository.dramas('hongguo')) {
        await store.toggleFavorite(drama);
        await store.saveWatch(
          WatchEntry(
            drama: drama,
            episode: 1,
            position: 15,
            duration: 60,
            updatedAt: DateTime.now(),
          ),
        );
      }
      await tester.pumpWidget(
        catalogApp(repository, store, television: layout.$3),
      );
      await tester.pumpAndSettle();
      Size? catalogSize;
      // 0.8.37 起手机 / Windows 导航顺序是「发现 / 追剧 / 最近观看 / 下载」，
      // 刷剧已从导航移除、改为发现页里的入口。IndexedStack 下标没变，
      // 只是显示位置变了；电视左导航仍按下标排。
      int navPosition(int tab) => layout.$3 ? tab : tab - 1;
      for (var tab = 1; tab < 4; tab++) {
        if (tab > 1) {
          final destination = layout.$3
              ? find.byKey(ValueKey('tv-nav-$tab'))
              : layout.$1.width < 840
              ? find.byKey(ValueKey('bottom-nav-${navPosition(tab)}'))
              : find.descendant(
                  of: find.byType(NavigationRail),
                  matching: find.text(tab == 2 ? '追剧' : '最近观看'),
                );
          await tester.tap(destination);
          await tester.pumpAndSettle();
        }
        // 0.9.3：追剧页改成收藏夹列表，海报网格在「全部收藏」文件夹里。
        final inFolder = tab == 2;
        if (inFolder) {
          await tester.tap(
            find.byKey(const ValueKey('favorite-folder-open-all')),
          );
          await tester.pumpAndSettle();
        }
        final covers = find.byType(DramaCover);
        final tiles = find.byType(DramaTile);
        expect(covers, findsNWidgets(3));
        final first = tester.getRect(covers.first);
        // 收藏夹页的网格留白与发现页不同（不是同一套栅格），只校验夹内
        // 三张海报彼此对齐；发现页与最近观看继续共用同一套尺寸。
        if (!inFolder) {
          catalogSize ??= first.size;
          expect(first.width, closeTo(catalogSize.width, .01));
          expect(first.height, closeTo(catalogSize.height, .01));
        }
        for (var index = 0; index < 3; index++) {
          final rect = tester.getRect(covers.at(index));
          expect(rect.width / rect.height, closeTo(2 / 3, .001));
          expect(rect.width, closeTo(first.width, .01));
          expect(rect.bottom, closeTo(first.bottom, .01));
          expect(
            tester.getSize(tiles.at(index)).height,
            tester.getSize(tiles.first).height,
          );
        }
        expect(tester.takeException(), isNull);
        if (inFolder) {
          await tester.tap(find.byType(BackButton));
          await tester.pumpAndSettle();
        }
      }
    });
  }

  for (final layout in [
    (const Size(360, 760), 1.0),
    (const Size(320, 844), 2.0),
    (const Size(1280, 800), 1.0),
  ]) {
    testWidgets(
      'download collections expose filters and whole-queue actions at $layout',
      (tester) async {
        viewport(tester, layout.$1, layout.$2);
        final repository = InterfaceRepository();
        await tester.pumpWidget(
          MaterialApp(
            theme: AppTheme.light,
            home: DownloadsScreen(
              repository: repository,
              store: await localStore(),
            ),
          ),
        );
        await tester.pumpAndSettle();
        final menu = find.byKey(const ValueKey('download-queue-actions'));
        final filters = find.byTooltip('筛选下载合集');
        final local = find.byKey(const ValueKey('download-local-media'));
        expect(menu, findsOneWidget);
        expect(filters, findsOneWidget);
        expect(local, findsOneWidget);
        expect(find.text('短标题'), findsOneWidget);

        await tester.tap(filters);
        await tester.pumpAndSettle();
        await tester.tap(find.widgetWithText(ChoiceChip, '已下载'));
        await tester.tap(find.text('应用'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('短标题'));
        await tester.pumpAndSettle();
        expect(find.byKey(const ValueKey('download-task-task-0')), findsNothing);
        expect(find.byKey(const ValueKey('download-task-task-2')), findsOneWidget);

        await tester.tap(menu);
        await tester.pumpAndSettle();
        await tester.tap(find.text('全部暂停'));
        await tester.pumpAndSettle();
        expect(repository.commands, contains('pause:task-0'));

        await tester.tap(menu);
        await tester.pumpAndSettle();
        await tester.tap(find.text('全部继续'));
        await tester.pumpAndSettle();
        expect(repository.commands, containsAll(['resume:task-0', 'resume:task-1']));
        expect(tester.takeException(), isNull);
        await tester.pumpWidget(const SizedBox.shrink());
      },
    );
  }
}
