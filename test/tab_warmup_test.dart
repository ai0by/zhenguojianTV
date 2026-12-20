import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'interface_fixtures.dart';
import 'player_fixtures.dart';

void main() {
  testWidgets('首帧只构建落地页，其余标签页延迟预构建', (tester) async {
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

    // 落地页（发现）在，其余页首帧不构建：不抢封面请求与解码。
    expect(find.byKey(const ValueKey('catalog-refresh')), findsOneWidget);
    expect(
      find.byKey(const ValueKey('saved-tab-follow'), skipOffstage: false),
      findsNothing,
    );
    expect(
      find.byKey(const ValueKey('saved-tab-history'), skipOffstage: false),
      findsNothing,
    );

    // 空闲预构建逐页完成后，追剧 / 最近观看已在树中待命，
    // 首次点击不再等首帧构建。
    await tester.pump(const Duration(seconds: 4));
    await tester.pump();
    expect(
      find.byKey(const ValueKey('saved-tab-follow'), skipOffstage: false),
      findsOneWidget,
    );
    expect(
      find.byKey(const ValueKey('saved-tab-history'), skipOffstage: false),
      findsOneWidget,
    );

    // 点过去直接显示已预构建的页面。
    await tester.tap(find.byKey(const ValueKey('bottom-nav-1')));
    await tester.pump();
    expect(find.byKey(const ValueKey('saved-tab-follow')), findsOneWidget);
  });
}
