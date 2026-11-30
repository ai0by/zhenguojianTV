import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:duanju_app/app_layout.dart';
import 'package:duanju_app/app_splash.dart';
import 'package:duanju_app/tv_splash.dart';

void main() {
  testWidgets('TV 开屏渲染自绘深色开屏，不再用浅色位图', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      AppLayout(
        television: true,
        child: MaterialApp(
          home: AppSplash(ready: ready, child: const SizedBox.expand()),
        ),
      ),
    );

    // TV 自绘开屏在树上：应用名 + 标语 + 明确的加载提示。
    expect(find.byType(TvSplashSurface), findsOneWidget);
    expect(find.text('正在准备片库…'), findsOneWidget);
    expect(find.text('好片随心看'), findsOneWidget);
  });

  testWidgets('手机开屏也用同一套自绘品牌开屏，不再弹旧位图', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      AppLayout(
        television: false,
        child: MaterialApp(
          home: AppSplash(ready: ready, child: const SizedBox.expand()),
        ),
      ),
    );

    // 0.8.36：手机和 TV 完全统一，旧成品位图的分支已删除。
    expect(find.byType(TvSplashSurface), findsOneWidget);
    expect(find.text('正在准备片库…'), findsOneWidget);
    expect(find.text('好片随心看'), findsOneWidget);
  });

  testWidgets('开屏里不再引用 assets/splash 下的旧位图', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      MaterialApp(
        home: AppSplash(ready: ready, child: const SizedBox.expand()),
      ),
    );

    final oldAssets = tester.widgetList<Image>(find.byType(Image)).where((
      image,
    ) {
      final provider = image.image;
      return provider is AssetImage &&
          provider.assetName.startsWith('assets/splash/');
    });
    expect(oldAssets, isEmpty);
  });
}
