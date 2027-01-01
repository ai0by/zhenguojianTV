import 'package:duanju_app/app_bottom_navigation.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'interface_fixtures.dart';
import 'player_fixtures.dart';

void main() {
  testWidgets('phone lands on v8 home with five tabs and feed entry', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    final repository = InterfaceRepository();

    await tester.pumpWidget(
      DuanjuApp(
        repository: repository,
        store: store,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pumpAndSettle();

    // v8 五 bar：首页 / 筛选 / 排行榜 / 搜索 / 我的，落地选中首页。
    const labels = ['首页', '筛选', '排行榜', '搜索', '我的'];
    for (final (index, label) in labels.indexed) {
      expect(
        find.descendant(
          of: find.byKey(ValueKey('bottom-nav-$index')),
          matching: find.text(label),
        ),
        findsOneWidget,
      );
    }
    expect(find.byKey(const ValueKey('bottom-nav-5')), findsNothing);
    expect(
      tester
          .widget<AppBottomNavigation>(find.byType(AppBottomNavigation))
          .selectedIndex,
      0,
    );
    // 旧发现页与站源胶囊按设计不存在；刷剧是首页轮播下方的按钮，
    // 不是底部标签，落地也不是一进来就自动播的竖滑流。
    expect(find.text('发现'), findsNothing);
    expect(find.byKey(const ValueKey('source-switch')), findsNothing);
    expect(find.byKey(const ValueKey('catalog-refresh')), findsNothing);
    expect(find.byKey(const ValueKey('phone-start-feed')), findsOneWidget);
    expect(find.text('刷剧'), findsOneWidget);
    // 首页顶栏搜索框在（点它切到搜索 tab）。
    expect(find.text('搜索剧名、演员…'), findsOneWidget);
  });
}
