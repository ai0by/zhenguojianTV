import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:duanju_app/app_layout.dart';
import 'package:duanju_app/app_splash.dart';
import 'package:duanju_app/brand_art.dart';
import 'package:duanju_app/brand_art_painter.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/tv_splash.dart';

import 'fixtures.dart';

void main() {
  testWidgets('TV 开屏是暖白胶片底 + 三角标 + 品牌字标', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      AppLayout(
        television: true,
        child: MaterialApp(
          home: AppSplash(ready: ready, child: const SizedBox.expand()),
        ),
      ),
    );

    expect(find.byType(TvSplashSurface), findsOneWidget);
    expect(find.text('正在准备片库…'), findsOneWidget);
    expect(
      find.byWidgetPredicate(
        (widget) => widget is BrandArt && widget.size == null,
      ),
      findsOneWidget,
      reason: '字标必须出现，且包含红色 TV',
    );

    final canvas = tester
        .widgetList<DecoratedBox>(find.byType(DecoratedBox))
        .where((box) => box.decoration == const BoxDecoration(color: splashCanvas));
    expect(canvas, isNotEmpty, reason: '开屏底色必须是暖白 splashCanvas');
    expect(splashCanvas, const Color(0xFFFFF8F6));
  });

  testWidgets('手机开屏与 TV 完全同源，只是尺寸更小', (tester) async {
    // 默认测试视口是 800×600，会被 tv_splash 判成宽屏；这里钉成手机宽度。
    await tester.binding.setSurfaceSize(const Size(390, 844));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      AppLayout(
        television: false,
        child: MaterialApp(
          home: AppSplash(ready: ready, child: const SizedBox.expand()),
        ),
      ),
    );

    expect(find.byType(TvSplashSurface), findsOneWidget);
    expect(find.text('正在准备片库…'), findsOneWidget);
    final marks = tester.widgetList<BrandArt>(find.byType(BrandArt)).toList();
    expect(marks.length, 2, reason: '三角标 + 字标各一个');
    expect(marks[0].size, 112, reason: '手机三角标不再用 168dp 的大图标卡片');
    expect(marks[1].width, 196);
  });

  testWidgets('三角标背后的光晕圆心必须和三角标同心（0.8.46）', (tester) async {
    // 旧实现把光晕圆心写死在 height * 0.35，而居中列里三角标圆心在 ~0.41h，
    // 光晕整体偏高，截图上看像图标掉到了光晕下半部。
    await tester.binding.setSurfaceSize(const Size(390, 844));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      AppLayout(
        television: false,
        child: MaterialApp(
          home: AppSplash(ready: ready, child: const SizedBox.expand()),
        ),
      ),
    );

    final mark = find.byWidgetPredicate(
      (widget) => widget is BrandArt && widget.size == 112,
    );
    final halo = find.byWidgetPredicate(
      (widget) =>
          widget is DecoratedBox &&
          widget.decoration is BoxDecoration &&
          (widget.decoration as BoxDecoration).shape == BoxShape.circle,
    );
    expect(mark, findsOneWidget);
    expect(halo, findsOneWidget);
    final markCenter = tester.getCenter(mark);
    final haloCenter = tester.getCenter(halo);
    expect((markCenter.dx - haloCenter.dx).abs(), lessThan(0.5));
    expect((markCenter.dy - haloCenter.dy).abs(), lessThan(0.5));
  });

  testWidgets('品牌字标包含真果鉴与红色 TV，共五段路径', (tester) async {
    // 0.8.42：之前只取了 #101010 的「真果鉴」三组，漏掉 #ed0010 的 TV 两组，
    // 用户才会看到"只有真果鉴没有 TV"。这里钉住五段路径。
    expect(brandWordmarkShapes().length, 5);
    final colors = brandWordmarkShapes().map((shape) => shape.color?.value).toSet();
    expect(colors.contains(0xFF101010), isTrue, reason: '深灰真果鉴');
    expect(colors.contains(0xFFED0010), isTrue, reason: '红色 TV');
  });

  testWidgets('开屏不再使用位图，预热走矢量 Path', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      MaterialApp(
        home: AppSplash(ready: ready, child: const SizedBox.expand()),
      ),
    );

    expect(find.byType(Image), findsNothing, reason: '三角标与字标都是矢量');
    await precacheSplashImage();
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

  // 0.8.37：用户反复截图要求删掉的「橙红圆形播放 icon + 正在打开真果鉴TV +
  // 转圈」其实不在 assets/splash，而在 store == null 的初始化等待页。
  testWidgets('原生核心初始化等待页只剩纯色底，没有任何图标或 logo', (tester) async {
    await tester.pumpWidget(DuanjuApp(repository: FixtureRepository()));
    await tester.pump();

    expect(
      find.byIcon(Icons.play_circle_fill_rounded),
      findsNothing,
      reason: '旧的橙红圆形播放 icon 不允许再出现',
    );
    expect(find.byType(CircularProgressIndicator), findsNothing);
    expect(find.textContaining('正在打开'), findsNothing);
    expect(
      find.byType(Image),
      findsNothing,
      reason: '初始化等待页不允许再放 logo，冷启动只能有 AppSplash 那一段动画',
    );
    final backdrop = tester
        .widgetList<ColoredBox>(find.byType(ColoredBox))
        .where((box) => box.color == splashCanvas);
    expect(backdrop, isNotEmpty, reason: '底色要与原生 launch_background 一致');
  });

  testWidgets('初始化失败页也不再复用旧开屏视觉', (tester) async {
    await tester.pumpWidget(
      DuanjuApp(repository: FixtureRepository(), bootstrapError: '原生核心未就绪'),
    );
    await tester.pump();

    expect(find.text('初始化失败'), findsOneWidget);
    expect(find.text('重新打开'), findsOneWidget);
    expect(find.byIcon(Icons.play_circle_fill_rounded), findsNothing);
    expect(find.byType(CircularProgressIndicator), findsNothing);
  });
}
