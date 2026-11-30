import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'interface_fixtures.dart';
import 'player_fixtures.dart';

void main() {
  testWidgets('phone lands on discover and brush-drama is the last tab', (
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

    // 第一个标签是发现，竖滑流退到末位并改名「刷剧」。
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('bottom-nav-0')),
        matching: find.text('发现'),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('bottom-nav-4')),
        matching: find.text('刷剧'),
      ),
      findsOneWidget,
    );
    // 落地页是剧库网格，不是一进来就自动播的竖滑流。
    expect(find.byKey(const ValueKey('catalog-refresh')), findsOneWidget);
    expect(find.text('首页'), findsNothing);
  });
}
