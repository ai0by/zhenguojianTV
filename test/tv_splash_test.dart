import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:duanju_app/app_layout.dart';
import 'package:duanju_app/app_splash.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/tv_splash.dart';

import 'fixtures.dart';

/// 从开屏里取图标 widget 用的图片源。
ImageProvider<Object>? splashImageProvider(WidgetTester tester) {
  final images = tester.widgetList<Image>(find.byType(Image));
  if (images.isEmpty) return null;
  return images.first.image;
}

void main() {
  testWidgets('TV 开屏是白底 + 应用图标，不再是深色光晕', (tester) async {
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

    // 白底：开屏最外层的 DecoratedBox 必须是 splashCanvas。
    final canvas = tester
        .widgetList<DecoratedBox>(find.byType(DecoratedBox))
        .where((box) => box.decoration == const BoxDecoration(color: splashCanvas));
    expect(canvas, isNotEmpty, reason: '开屏底色必须是白底');
  });

  testWidgets('手机开屏与 TV 完全同源', (tester) async {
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
  });

  // 0.8.41：图标图里已经写着「真果鉴TV」，下面再写一遍就是重复。
  // 用户对上一版的评价是"有点丑"，名字重两遍是主因之一。
  testWidgets('开屏不再在图标下面重复一遍应用名', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      MaterialApp(
        home: AppSplash(ready: ready, child: const SizedBox.expand()),
      ),
    );

    expect(find.text(appName), findsNothing, reason: '应用名只出现在图标图里');
    expect(find.text('好片随心看'), findsNothing, reason: '上一版的标语已删除');
  });

  // 预载与渲染必须是同一个 provider，否则缓存键不一致，图标会被解码两次。
  testWidgets('开屏图标走 splashIconProvider，与预载同一个源', (tester) async {
    final ready = ValueNotifier<bool>(false);
    await tester.pumpWidget(
      MaterialApp(
        home: AppSplash(ready: ready, child: const SizedBox.expand()),
      ),
    );

    final provider = splashImageProvider(tester);
    expect(provider, isNotNull);
    expect(provider, splashIconProvider());
    final resize = provider! as ResizeImage;
    expect((resize.imageProvider as AssetImage).assetName, splashIconAsset);
    expect(splashIconAsset, 'assets/brand/app_icon.png');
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
  // 转圈」其实不在 assets/splash，而在 store == null 的初始化等待页。这条用例
  // 直接盯住那个分支：以后谁再把播放 icon / 转圈 / 「正在打开」加回来就红。
  //
  // 0.8.38：用户进一步要求"开屏动画别有两个，那个图标删了，直接用第二段动画"，
  // 所以这一层现在**连 logo 都不画**，只剩与原生启动窗口同色的纯色底。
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
    // 关键：这一层不能有任何图片，否则冷启动会变成"两段开屏"。
    expect(
      find.byType(Image),
      findsNothing,
      reason: '初始化等待页不允许再放 logo，冷启动只能有 AppSplash 那一段动画',
    );
    final backdrop = tester
        .widgetList<ColoredBox>(find.byType(ColoredBox))
        .where((box) => box.color == splashCanvas);
    expect(backdrop, isNotEmpty, reason: '底色要与原生 launch_background 一致（白底）');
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
