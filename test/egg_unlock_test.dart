import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

/// 0.9.3 彩蛋回归（rc.10 连点版）：
/// - 关于页作者按钮连点 5 次触发，每次点击有按下效果与计数圆点；
/// - 计数窗口（3 秒）内没点满清零；TV 遥控 OK 连点同样触发；
/// - 解锁后站源弹窗才出现黑洞切换入口，点切换仍要口令（流程不变）。
void main() {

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

  Future<void> tapAuthor(WidgetTester tester, int times) async {
    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    for (var i = 0; i < times; i++) {
      await tester.tap(author);
      await tester.pump(const Duration(milliseconds: 120));
    }
    await tester.pumpAndSettle();
  }

  Future<void> openSources(WidgetTester tester) async {
    await tester.tap(find.byKey(const ValueKey('source-switch')));
    await tester.pumpAndSettle();
  }

  testWidgets('0.9.3：关于页新排版，作者连点 5 次解锁切换入口', (tester) async {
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
    expect(find.text('已解锁黑洞站源入口'), findsNothing);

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
    // 上框（作者）是连点热区、点击无跳转；下框（仓库）整框可点击跳转。
    expect(
      find.byWidgetPredicate(
        (w) =>
            w is InkWell && w.key == const ValueKey('about-credit-ai0by'),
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
        reason: '作者连点热区高度应 ≥ 56px，排版舒展且真机点得中');

    // 作者单击：只计数不触发，既不解锁也不跳转，计数圆点亮起。
    await tester.tap(author);
    await tester.pump(const Duration(milliseconds: 120));
    expect(store.eggUnlocked, isFalse);
    expect(find.text('已解锁黑洞站源入口'), findsNothing);
    expect(find.byKey(const ValueKey('about-egg-dot-0')), findsOneWidget);

    // 再点 3 次（共 4 次，未满 5 次）：仍不触发。
    await tapAuthor(tester, 3);
    expect(store.eggUnlocked, isFalse);
    expect(find.text('已解锁黑洞站源入口'), findsNothing);

    // 第 5 次：触发解锁，提示紧跟作者框下方。
    await tapAuthor(tester, 1);
    expect(store.eggUnlocked, isTrue);
    expect(find.text('已解锁黑洞站源入口'), findsOneWidget);
    expect(find.byKey(const ValueKey('about-egg-unlocked')), findsOneWidget);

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

  testWidgets('0.9.3：作者整行（含 author 标签）都可连点触发', (tester) async {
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
    for (var i = 0; i < 5; i++) {
      await tester.tapAt(leftEdge);
      await tester.pump(const Duration(milliseconds: 120));
    }
    await tester.pumpAndSettle();

    expect(store.eggUnlocked, isTrue,
        reason: '整行热区应覆盖 author 标签，点左端也能连点触发');
    expect(find.text('已解锁黑洞站源入口'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：计数窗口内没点满清零，重新连点 5 次才触发', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {});
    addTearDown(store.dispose);

    await openAbout(tester);

    // 点 4 次后等窗口（3 秒）过期：计数清零，圆点消失。
    await tapAuthor(tester, 4);
    expect(store.eggUnlocked, isFalse);
    await tester.pump(const Duration(seconds: 4));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('about-egg-dot-0')), findsNothing);

    // 清零后再点 1 次只是重新计数，不触发；补满 5 次才解锁。
    await tapAuthor(tester, 1);
    expect(store.eggUnlocked, isFalse);
    await tapAuthor(tester, 4);
    expect(store.eggUnlocked, isTrue);
    expect(find.text('已解锁黑洞站源入口'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：TV 遥控 OK 连点作者 5 次触发', (tester) async {
    tester.view.physicalSize = const Size(1280, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final store = await pumpApp(tester, prefs: const {});
    addTearDown(store.dispose);

    await openAbout(tester);
    expect(find.byKey(const ValueKey('about-credit-ai0by')), findsOneWidget);
    // 遥控方向键把焦点移到作者框（InkWell 可聚焦），再连按 OK。
    // InkWell 的 Focus 在它内部（是后代不是祖先），要从卡片内的文字节点取焦点。
    Focus.of(tester.element(find.text('ai0by'))).requestFocus();
    await tester.pumpAndSettle();
    for (var i = 0; i < 5; i++) {
      await tester.sendKeyEvent(LogicalKeyboardKey.select);
      await tester.pump(const Duration(milliseconds: 120));
    }
    await tester.pumpAndSettle();

    expect(store.eggUnlocked, isTrue,
        reason: 'TV 遥控 OK 连点应与触摸连点同样计数触发');
    expect(find.text('已解锁黑洞站源入口'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.3：再次连点作者 5 次重新锁定并自动切回红果站源', (tester) async {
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

    await tapAuthor(tester, 5);

    // 已解锁状态下再次连点 5 次：重新锁定 + 提示「已锁定」+ 切回红果。
    expect(store.eggUnlocked, isFalse);
    expect(store.scopeUnlocked, isFalse);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.source, 'hongguo');
    expect(store.multiSources, isEmpty);
    expect(store.catalogView.allSources, isFalse);
    expect(find.text('已锁定黑洞站源入口'), findsOneWidget);
    expect(find.byKey(const ValueKey('about-egg-locked')), findsOneWidget);
    expect(find.text('已解锁黑洞站源入口'), findsNothing);

    // 关闭关于页：站源弹窗里的切换入口随之消失。
    await closeAbout(tester);
    await openSources(tester);
    expect(find.byKey(const ValueKey('source-sheet-scope')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('source-sheet-cancel')));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
}
