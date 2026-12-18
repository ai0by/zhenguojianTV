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
    // 0.8.47：三角标改为单独定位（排在文字列之后），不能再按出现顺序取。
    final marks = tester.widgetList<BrandArt>(find.byType(BrandArt)).toList();
    expect(marks.length, 2, reason: '三角标 + 字标各一个');
    final mark = marks.firstWhere((widget) => widget.size != null);
    final wordmark = marks.firstWhere((widget) => widget.size == null);
    expect(mark.size, 112, reason: '手机三角标不再用 168dp 的大图标卡片');
    expect(wordmark.width, 196);
  });

  testWidgets('三角标圆心对齐光晕，文字列保持 0.8.45 的原位置（0.8.47）', (tester) async {
    // 0.8.46 把光晕挪到了三角标身上，光晕压到了字标上，用户反馈「文字被改了」。
    // 0.8.47 还原：光晕回到背景里的 0.35h，居中列排布不变（文字逐像素还原），
    // 只把三角标单独定位到光晕圆心 —— 也就是用户说的「改图标，不改文字」。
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
    expect(mark, findsOneWidget);
    final markCenter = tester.getCenter(mark);
    expect(markCenter.dx, closeTo(195, 0.5));
    expect(
      markCenter.dy,
      closeTo(844 * splashHaloCenterRatio, 0.5),
      reason: '三角标圆心必须落在光晕圆心上',
    );

    final column = find
        .descendant(
          of: find.byType(TvSplashSurface),
          matching: find.byType(Column),
        )
        .first;
    final columnRect = tester.getRect(column);
    expect(columnRect.center.dy, closeTo(422, 0.5), reason: '整列仍然垂直居中');
    final wordmark = find.byWidgetPredicate(
      (widget) => widget is BrandArt && widget.size == null,
    );
    expect(
      tester.getRect(wordmark).top - columnRect.top,
      closeTo(112 + 18, 0.01),
      reason: '字标仍在三角标占位下方 18dp，与 0.8.45 完全一致',
    );
  });

  testWidgets('品牌字标包含真果鉴与红色 TV，共五段路径', (tester) async {
    // 0.8.42：之前只取了 #101010 的「真果鉴」三组，漏掉 #ed0010 的 TV 两组，
    // 用户才会看到"只有真果鉴没有 TV"。这里钉住五段路径。
    expect(brandWordmarkShapes().length, 5);
    final colors = brandWordmarkShapes().map((shape) => shape.color?.value).toSet();
    expect(colors.contains(0xFF101010), isTrue, reason: '深灰真果鉴');
    expect(colors.contains(0xFFED0010), isTrue, reason: '红色 TV');
  });

  testWidgets('三角标镂空与主体同一坐标系：白三角 + 5 个胶片齿孔（0.8.48）', (tester) async {
    // 0.8.48：生成器以前没给 mask 镂空套上 `<g transform>`，开屏三角标只剩
    // 半块白三角、胶片齿孔全偏出主体，看起来跟应用图标不是同一个标志。
    final cutouts = brandMarkShapes().where((shape) => shape.isCutout).toList();
    expect(cutouts.length, 6, reason: '1 个播放三角 + 5 个胶片齿孔');
    final holes = <Rect>[];
    Rect? triangle;
    for (final cutout in cutouts) {
      final rect = cutout.path.getBounds();
      expect(
        brandMarkBounds.contains(rect.topLeft) &&
            brandMarkBounds.contains(rect.bottomRight),
        isTrue,
        reason: '镂空必须落在主体包围盒内：$rect',
      );
      if (rect.width > 300) {
        triangle = rect;
      } else {
        holes.add(rect);
      }
    }
    expect(triangle, isNotNull, reason: '播放三角镂空');
    expect(holes.length, 5, reason: '左侧胶片条上的 5 个齿孔');
    holes.sort((a, b) => a.top.compareTo(b.top));
    for (final hole in holes) {
      expect(hole.left, closeTo(160, 8), reason: '齿孔在左侧胶片条内：$hole');
      expect(hole.right, lessThan(245), reason: '齿孔在左侧胶片条内：$hole');
    }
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
