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
  testWidgets('首帧只构建 v8 新首页，其余 tab 懒构建、点选即时切换', (tester) async {
    tester.view.physicalSize = const Size(420, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);

    await tester.pumpWidget(
      DuanjuApp(
        repository: InterfaceRepository(),
        store: store,
        feedPlayerFactory: () => Player(platformPlayer: ScriptedPlayer()),
      ),
    );
    await tester.pump();

    // 落地是 v8 新首页（搜索框 + 刷剧按钮），选中首项「首页」；
    // 旧发现页目录与追剧/最近观看标签页按设计不存在。
    expect(find.text('搜索剧名、演员…'), findsOneWidget);
    expect(find.byKey(const ValueKey('phone-start-feed')), findsOneWidget);
    expect(
      tester
          .widget<AppBottomNavigation>(find.byType(AppBottomNavigation))
          .selectedIndex,
      0,
    );
    expect(find.byKey(const ValueKey('catalog-refresh')), findsNothing);
    expect(
      find.byKey(const ValueKey('saved-tab-follow'), skipOffstage: false),
      findsNothing,
    );
    expect(
      find.byKey(const ValueKey('saved-tab-history'), skipOffstage: false),
      findsNothing,
    );
    // 其余 tab 首帧不构建：筛选页与我的页控件不在树中，
    // 不抢首帧资源与请求。
    expect(find.textContaining('查看结果', skipOffstage: false), findsNothing);
    expect(
      find.byKey(const ValueKey('phone-mine-settings'), skipOffstage: false),
      findsNothing,
    );

    // 点过去才构建该页。
    await tester.tap(find.byKey(const ValueKey('bottom-nav-1')));
    await tester.pump();
    expect(find.textContaining('查看结果'), findsOneWidget);
    expect(
      tester
          .widget<AppBottomNavigation>(find.byType(AppBottomNavigation))
          .selectedIndex,
      1,
    );

    await tester.tap(find.byKey(const ValueKey('bottom-nav-4')));
    await tester.pump();
    expect(find.byKey(const ValueKey('phone-mine-settings')), findsOneWidget);
    expect(
      tester
          .widget<AppBottomNavigation>(find.byType(AppBottomNavigation))
          .selectedIndex,
      4,
    );
  });
}
