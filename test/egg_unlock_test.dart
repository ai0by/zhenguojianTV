import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

/// 0.9.3 彩蛋回归：
/// - 未触发彩蛋时，站源弹窗里没有「切换到黑洞站源」入口；
/// - 关于页只保留「项目仓库」与「作者」两个可点击链接，其它仓库只展示
///   灰色仓库名；
/// - 长按作者 3 秒提示「已解锁」并解锁入口；
/// - 解锁后点切换仍要确认 + 口令（口令流程不变）。
void main() {
  testWidgets('0.9.3：关于页只留两个链接，长按作者 3 秒解锁切换入口', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await tester.pumpWidget(
      DuanjuApp(
        repository: FixtureRepository(),
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pumpAndSettle();

    Future<void> openAbout() async {
      await tester.tap(find.byTooltip('更多'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('关于$appName'));
      await tester.pumpAndSettle();
    }

    Future<void> closeAbout() async {
      await tester.tapAt(const Offset(4, 4));
      await tester.pumpAndSettle();
    }

    Future<void> openSources() async {
      await tester.tap(find.byKey(const ValueKey('source-switch')));
      await tester.pumpAndSettle();
    }

    expect(store.eggUnlocked, isFalse);

    // 未触发彩蛋：站源弹窗里没有切换黑洞站源的入口。
    await openSources();
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsNothing);
    expect(find.text('切换到黑洞站源'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();

    // 关于页：只有项目仓库 + 作者两个可点击链接，其它仓库只有灰色名字。
    await openAbout();
    expect(find.byKey(const ValueKey('about-credit-项目仓库')), findsOneWidget);
    expect(find.byKey(const ValueKey('about-credit-ai0by')), findsOneWidget);
    expect(find.byKey(const ValueKey('about-credit-Topkill')), findsNothing);
    expect(find.byKey(const ValueKey('about-credit-软萌小正太')), findsNothing);
    expect(find.text('Topkill/guoapp3'), findsOneWidget);
    expect(find.text('kuoluoss/zhenguojian'), findsOneWidget);
    expect(find.text('已解锁'), findsNothing);

    // 按 2 秒就松手：不算触发。
    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    final early = await tester.startGesture(tester.getCenter(author));
    await tester.pump(const Duration(seconds: 2));
    await early.cancel();
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isFalse);
    expect(find.text('已解锁'), findsNothing);

    // 长按 3 秒：提示已解锁。
    final hold = await tester.startGesture(tester.getCenter(author));
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    await hold.up();
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isTrue);
    expect(find.text('已解锁'), findsOneWidget);

    await closeAbout();

    // 解锁后入口出现；点进去仍要确认 + 口令。
    await openSources();
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsOneWidget);
    expect(find.text('切换到黑洞站源'), findsOneWidget);
    if (allSourcesEnabled) {
      await tester.tap(find.byKey(const ValueKey('source-sheet-scope')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('scope-confirm')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('blackhole-password')), findsOneWidget);
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：再次长按作者 3 秒重新锁定并自动切回红果站源', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues(const <String, Object>{
      'eggUnlocked': true,
      'scopeUnlocked': true,
      'sourceScope': 'blackhole',
      'source': 'jinguo',
      'multiSources': '["huangdou","jinguo"]',
    });
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.eggUnlocked, isTrue);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.source, 'jinguo');

    await tester.pumpWidget(
      DuanjuApp(
        repository: FixtureRepository(),
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('更多'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('关于$appName'));
    await tester.pumpAndSettle();

    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    final hold = await tester.startGesture(tester.getCenter(author));
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    await hold.up();
    await tester.pumpAndSettle();

    // 已解锁状态下再次长按 3 秒：重新锁定 + 提示「已锁定」+ 切回红果。
    expect(store.eggUnlocked, isFalse);
    expect(store.scopeUnlocked, isFalse);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.source, 'hongguo');
    expect(store.multiSources, isEmpty);
    expect(store.catalogView.allSources, isFalse);
    expect(find.text('已锁定'), findsOneWidget);
    expect(find.byKey(const ValueKey('about-egg-locked')), findsOneWidget);
    expect(find.text('已解锁'), findsNothing);

    // 关闭关于页：站源弹窗里的切换入口随之消失。
    await tester.tapAt(const Offset(4, 4));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('source-switch')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
}
