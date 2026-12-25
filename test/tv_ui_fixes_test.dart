import 'package:duanju_app/app_layout.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/remote_widgets.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

/// 0.9.4 TV 界面修复回归：
/// - 在线搜索（红果等有搜索能力的源）搜中文也要切到电视「搜索结果」页；
/// - 电视侧栏补「关于」入口，作者彩蛋可用遥控/点击解锁，署名卡片走 RemoteTarget；
/// - 电视模式恢复过扫描安全边距（AppLayout.overscan）。
void main() {
  Future<LocalStore> pumpTv(
    WidgetTester tester, {
    Map<String, Object> prefs = const {},
  }) async {
    tester.view.physicalSize = const Size(1280, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues(prefs);
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await tester.pumpWidget(
      DuanjuApp(
        repository: FixtureRepository(),
        store: store,
        television: true,
      ),
    );
    await tester.pumpAndSettle();
    return store;
  }

  testWidgets('0.9.4：电视搜中文关键词进入搜索结果页，清除后回首页', (tester) async {
    final store = await pumpTv(tester);
    expect(store.source, 'hongguo');
    expect(find.byKey(const ValueKey('tv-home-search')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('tv-home-search')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField).last, '测试');
    await tester.pump();
    await tester.tap(find.widgetWithText(FilledButton, '搜索'));
    await tester.pumpAndSettle();

    // 以前 TvHomeScreen.searchQuery 只传 _pinyinQuery：在线搜索中文/英文时
    // 它恒为空，电视永远停在常规海报行，看不到搜索结果页。
    expect(find.byKey(const ValueKey('tv-search-clear')), findsOneWidget);
    expect(find.text('「测试」· 找到 2 部'), findsOneWidget);
    expect(find.byKey(const ValueKey('tv-home-start-feed')), findsNothing);

    await tester.tap(find.byKey(const ValueKey('tv-search-clear')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('tv-search-clear')), findsNothing);
    expect(find.byKey(const ValueKey('tv-home-start-feed')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('0.9.4：电视侧栏有「关于」入口，作者彩蛋可解锁且署名卡片走 RemoteTarget', (
    tester,
  ) async {
    final store = await pumpTv(tester);
    expect(store.eggUnlocked, isFalse);
    // 电视过扫描安全边距已恢复。
    expect(
      find.byWidgetPredicate(
        (w) => w is Padding && w.padding == AppLayout.overscan,
      ),
      findsOneWidget,
    );

    final aboutEntry = find.byKey(const ValueKey('tv-nav-about'));
    expect(aboutEntry, findsOneWidget);
    await tester.tap(aboutEntry);
    await tester.pumpAndSettle();

    // 电视上署名卡片统一走 RemoteTarget（2.5px 主色焦点描边），不再是 InkWell。
    final author = find.byKey(const ValueKey('about-credit-ai0by'));
    expect(author, findsOneWidget);
    expect(
      find.byWidgetPredicate(
        (w) =>
            w is RemoteTarget && w.key == const ValueKey('about-credit-ai0by'),
      ),
      findsOneWidget,
    );

    for (var i = 0; i < 5; i++) {
      await tester.tap(author);
      await tester.pump(const Duration(milliseconds: 120));
    }
    await tester.pumpAndSettle();
    expect(store.eggUnlocked, isTrue);
    expect(find.text('已解锁黑洞站源入口'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
