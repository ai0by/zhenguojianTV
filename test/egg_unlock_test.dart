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
/// - 关于页作者按钮语义、单击无效果、长按 5 秒触发；
/// - 真机长按约 500ms 会弹系统文本选择菜单产生 pointer cancel，彩蛋不能被它打断；
/// - 解锁后站源弹窗才出现黑洞切换入口，点切换仍要口令（流程不变）。
void main() {
  const hold = Duration(seconds: 5);

  Future<LocalStore> pumpApp(
    WidgetTester tester, {
    required Map<String, Object> prefs,
  }) async {
    SharedPreferences.setMockInitialValues(prefs);
    final store = LocalStore(await SharedPreferences.getInstance());
    await tester.pumpWidget(
      DuanjuApp(
        repository: FixtureRepository(),
        store: store,
        initialTab: 1,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pumpAndSettle();
    return store;
  }

  Future<void> openAbout(WidgetTester tester) async {
    await tester.tap(find.byTooltip('更多'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('关于$appName'));
    await tester.pumpAndSettle();
  }

  Future<void> closeAbout(WidgetTester tester) async {
    await tester.tapAt(const Offset(4, 4));
    await tester.pumpAndSettle();
  }

  Future<void> openSources(WidgetTester tester) async {
    await tester.tap(find.byKey(const ValueKey('source-switch')));
    await tester.pumpAndSettle();
  }

  testWidgets('0.9.3：关于页新排版，作者单击无效果、长按 5 秒解锁切换入口', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {});
    addTearDown(store.dispose);

    expect(store.eggUnlocked, isFalse);

    // 未触发彩蛋：站源弹窗里没有切换黑洞站源的入口。
    await openSources(tester);
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsNothing);
    expect(find.text('切换到黑洞站源'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();

    await openAbout(tester);

    // 新版排版：新描述、author / repository 两行、底部来源仓库小字。
    expect(find.text('好片随心看，多站源短剧聚合播放器'), findsOneWidget);
    expect(find.text('独立运行，打开即可浏览和播放。观看记录与追剧收藏保存在当前设备。'),
        findsNothing);
    expect(find.byKey(const ValueKey('about-credit-ai0by')), findsOneWidget);
    expect(find.byKey(const ValueKey('about-credit-ai0by/zhenguojianTV')),
        findsOneWidget);
    expect(find.text('来源仓库：Topkill/guoapp3 · kuoluoss/zhenguojian'),
        findsOneWidget);
    // 括号小字已移除。
    expect(find.textContaining('作者 · TV 版适配与维护'), findsNothing);
    expect(find.textContaining('真果鉴 TV GitHub'), findsNothing);
    expect(find.text('已解锁'), findsNothing);

    // 两个署名各是一个独立卡片框（带圆角描边），配色走 App 主题语义色。
    for (final key in [
      const ValueKey('about-credit-ai0by'),
      const ValueKey('about-credit-ai0by/zhenguojianTV'),
    ]) {
      final cardBox = find.descendant(
        of: find.byKey(key),
        matching: find.byWidgetPredicate(
          (w) =>
              w is DecoratedBox &&
              w.decoration is BoxDecoration &&
              (w.decoration as BoxDecoration).borderRadius != null,
        ),
      );
      expect(cardBox, findsOneWidget,
          reason: '$key 应是一个独立卡片框（圆角描边）');
    }
    // 上框（作者）是长按热区、单击无跳转；下框（仓库）整框可点击跳转。
    expect(
      find.byWidgetPredicate(
        (w) =>
            w is Listener && w.key == const ValueKey('about-credit-ai0by'),
      ),
      findsOneWidget,
    );
    expect(
      find.byWidgetPredicate((w) {
        final repoKey = const ValueKey('about-credit-ai0by/zhenguojianTV');
        return w is InkWell && w.key == repoKey && w.onTap != null;
      }),
      findsOneWidget,
      reason: '仓库框点击应能跳转 GitHub',
    );

    // 作者整框热区足够大（手指好点）：高度 ≥ 56px，覆盖 label 到名字整行。
    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    final authorRect = tester.getRect(author);
    expect(authorRect.height, greaterThanOrEqualTo(56),
        reason: '作者长按热区高度应 ≥ 56px，排版舒展且真机点得中');

    // 作者单击：无任何效果，既不解锁也不跳转。
    await tester.tap(author);
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isFalse);
    expect(find.text('已解锁'), findsNothing);

    // 按 2 秒（不足 5 秒）松手：不算触发。
    final early = await tester.startGesture(tester.getCenter(author));
    await tester.pump(const Duration(seconds: 2));
    await early.up();
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isFalse);
    expect(find.text('已解锁'), findsNothing);

    // 长按满 5 秒：提示已解锁。
    final holdGesture = await tester.startGesture(tester.getCenter(author));
    await tester.pump(hold);
    await holdGesture.up();
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isTrue);
    expect(find.text('已解锁'), findsOneWidget);

    await closeAbout(tester);

    // 解锁后入口出现；点进去仍要确认 + 口令。
    await openSources(tester);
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

  testWidgets('0.9.3：作者整行（含 author 标签）都可长按触发', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {});
    addTearDown(store.dispose);

    await openAbout(tester);
    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    final rect = tester.getRect(author);

    // 点整行最左侧（author 标签处），而非名字中心 —— 真实手指常点这里。
    final leftEdge = Offset(rect.left + 6, rect.center.dy);
    final g = await tester.startGesture(leftEdge);
    await tester.pump(hold);
    await g.up();
    await tester.pumpAndSettle();

    expect(store.eggUnlocked, isTrue,
        reason: '整行热区应覆盖 author 标签，点左端也能长按触发');
    expect(find.text('已解锁'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：长按中系统文本选择菜单的 pointer cancel 不打断彩蛋', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {});
    addTearDown(store.dispose);

    await openAbout(tester);
    final author = find.byKey(const ValueKey('about-credit-ai0by'));

    // 模拟真机：按住约 500ms 后系统文本选择菜单弹出 —— 产生 pointer cancel，
    // 但 Listener 不监听 onPointerCancel，5 秒 Timer 应继续走到触发。
    final g = await tester.startGesture(tester.getCenter(author));
    await tester.pump(const Duration(milliseconds: 500));
    await g.cancel();
    await tester.pump(hold);
    await tester.pumpAndSettle();

    expect(store.eggUnlocked, isTrue,
        reason: '系统文本选择菜单的 pointer cancel 不应打断 5 秒彩蛋');
    expect(find.text('已解锁'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：再次长按作者 5 秒重新锁定并自动切回红果站源', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {
      'eggUnlocked': true,
      'scopeUnlocked': true,
      'sourceScope': 'blackhole',
      'source': 'jinguo',
      'multiSources': '["huangdou","jinguo"]',
    });
    addTearDown(store.dispose);
    expect(store.eggUnlocked, isTrue);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.source, 'jinguo');

    await openAbout(tester);

    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    final g = await tester.startGesture(tester.getCenter(author));
    await tester.pump(hold);
    await g.up();
    await tester.pumpAndSettle();

    // 已解锁状态下再次长按 5 秒：重新锁定 + 提示「已锁定」+ 切回红果。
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
    await closeAbout(tester);
    await openSources(tester);
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
}
