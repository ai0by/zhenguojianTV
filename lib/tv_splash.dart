import 'dart:math' as math;

import 'package:flutter/material.dart';

import 'brand_art_painter.dart';

/// 品牌开屏（0.8.42 重做：暖白胶片底 + 三角标 + 图标同款字标）。
///
/// ## 视觉
/// 用户嫌 0.8.41 那版「纯白底 + 整张应用图标卡片」太丑，要求：
/// - 背景别纯白，稍微有点东西，但别做会掉帧的动画；
/// - 开屏只放三角标，不要外面那层白框；
/// - 三角标小一点，下面用图标同款「真果鉴TV」字标（**TV 必须可见**）。
///
/// 所以这里改成：暖白底 + 左上淡珊瑚椭圆 + 底部双层红胶片波浪 + 两侧齿孔，
/// 中心是 [BrandArt.mark] 矢量三角标，下面是 [BrandArt.wordmark] 矢量字标。
/// 字标直接取自 `assets/brand/app_icon.svg` 的深灰「真果鉴」与红色「TV」
/// 两组路径，不再用系统字体拼字 —— 之前漏掉红色 TV 那组路径，用户才会觉得
/// 「只有真果鉴没有 TV」。
///
/// 0.8.46：图标背后那块淡粉光晕改为**以三角标为圆心**（[_MarkWithHalo]），
/// 不再用固定的 `height * 0.35`。整列内容居中时三角标的圆心在 ~0.41h，
/// 固定 0.35h 会让光晕整体偏高约 48dp，看起来像图标掉到了光晕下半部。
///
/// 手机 / 电视 / Windows 共用这一个 surface，只按宽度换尺寸。
///
/// ## 流畅度
/// - 背景是一次性 `CustomPaint`，`shouldRepaint=false`，不参与任何动画；
/// - 三角标 + 字标是缓存好的矢量 Path，进场只做一次 scale/fade，跑完停；
/// - 循环动画只剩那条 148×3 / 340×4 的进度线，`RepaintBoundary` 把重绘面积
///   限制在几十像素里。
class TvSplashSurface extends StatefulWidget {
  const TvSplashSurface({super.key});

  @override
  State<TvSplashSurface> createState() => _TvSplashSurfaceState();
}

/// 开屏底色。与 Android `splash_background`、`_BootstrapBackdrop` 三处同色。
const splashCanvas = Color(0xFFFFF8F6);

const _brand = Color(0xFFE1000A);
const _track = Color(0xFFF6DAD7);
const _caption = Color(0xFF9A8F8C);
const _corner = Color(0xFFFFEDEA);
const _halo = Color(0xFFFFEFEC);
const _waveLight = Color(0xFFFFDAD6);
const _waveRed = Color(0xFFF56A64);
const _perforation = Color(0xFFF2C9C5);

class _TvSplashSurfaceState extends State<TvSplashSurface>
    with TickerProviderStateMixin {
  /// 进场：一次性，跑完自动停，之后不再有帧回调。
  late final AnimationController _intro = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 560),
  )..forward();

  /// 循环：只驱动进度线。
  late final AnimationController _loop = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 1500),
  )..repeat();

  /// 三角标：.92 → 1.0，前 90% 时间走完，收尾缓。
  late final Animation<double> _cardScale = Tween<double>(
    begin: .92,
    end: 1,
  ).animate(
    CurvedAnimation(
      parent: _intro,
      curve: const Interval(0, .9, curve: Curves.easeOutCubic),
    ),
  );

  /// 字标 / 进度线 / 文案：后 70% 时间淡入，避免和图标抢。
  late final Animation<double> _textFade = CurvedAnimation(
    parent: _intro,
    curve: const Interval(.3, 1, curve: Curves.easeOut),
  );

  @override
  void dispose() {
    _intro.dispose();
    _loop.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => LayoutBuilder(
    builder: (context, constraints) {
      // 600 是常见折叠屏 / 小平板分界：手机走紧凑尺寸，TV / Windows 走大屏尺寸。
      final compact = constraints.maxWidth < 600;
      final markSize = compact ? 112.0 : 168.0;
      final wordmarkWidth = compact ? 196.0 : 300.0;
      final lineWidth = compact ? 148.0 : 340.0;
      final lineHeight = compact ? 3.0 : 4.0;
      // 光晕直径沿用原来的比例（min(w,h) * 0.34 为半径），只是圆心改由
      // 三角标自己决定，不再挂在屏幕高度上。
      final minSide = math.min(
        constraints.maxWidth,
        constraints.hasBoundedHeight ? constraints.maxHeight : constraints.maxWidth,
      );
      final haloDiameter = minSide * 0.68;
      return DecoratedBox(
        decoration: const BoxDecoration(color: splashCanvas),
        child: Stack(
          fit: StackFit.expand,
          children: [
            // ── 静态层：暖白胶片底，只画一次 ──────────────────────────
            const IgnorePointer(
              child: RepaintBoundary(
                child: CustomPaint(painter: _SplashBackgroundPainter()),
              ),
            ),
            // ── 主体 ────────────────────────────────────────────────
            Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  _MarkWithHalo(
                    markSize: markSize,
                    haloDiameter: haloDiameter,
                    scale: _cardScale,
                  ),
                  SizedBox(height: compact ? 18 : 26),
                  FadeTransition(
                    opacity: _textFade,
                    child: RepaintBoundary(
                      child: BrandArt.wordmark(width: wordmarkWidth),
                    ),
                  ),
                  SizedBox(height: compact ? 54 : 72),
                  FadeTransition(
                    opacity: _textFade,
                    child: _SplashProgressLine(
                      width: lineWidth,
                      height: lineHeight,
                      animation: _loop,
                    ),
                  ),
                  SizedBox(height: compact ? 16 : 24),
                  FadeTransition(
                    opacity: _textFade,
                    child: Text(
                      '正在准备片库…',
                      style: TextStyle(
                        color: _caption,
                        fontSize: compact ? 12.5 : 18,
                        letterSpacing: compact ? 1.5 : 3,
                      ),
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      );
    },
  );
}

/// 三角标 + 以它为圆心的淡粉光晕。
///
/// 光晕比三角标大，用 `Clip.none` 的 Stack 溢出绘制：圆心恒等于三角标的
/// 几何中心（[BrandPainter] 会把内容包围盒居中到方框里），不依赖整列内容
/// 的高度或屏幕比例。0.8.46 之前光晕画在背景里、圆心写死 `height * 0.35`，
/// 和居中列里三角标的实际位置对不上。
class _MarkWithHalo extends StatelessWidget {
  const _MarkWithHalo({
    required this.markSize,
    required this.haloDiameter,
    required this.scale,
  });

  final double markSize;
  final double haloDiameter;
  final Animation<double> scale;

  @override
  Widget build(BuildContext context) {
    final overhang = (haloDiameter - markSize) / 2;
    return Stack(
      clipBehavior: Clip.none,
      alignment: Alignment.center,
      children: [
        Positioned(
          left: -overhang,
          top: -overhang,
          width: haloDiameter,
          height: haloDiameter,
          child: const IgnorePointer(
            child: RepaintBoundary(
              child: DecoratedBox(
                decoration: BoxDecoration(
                  shape: BoxShape.circle,
                  color: _halo,
                ),
              ),
            ),
          ),
        ),
        ScaleTransition(
          scale: scale,
          child: RepaintBoundary(child: BrandArt.mark(size: markSize)),
        ),
      ],
    );
  }
}

/// 静态背景：暖白底 + 淡珊瑚椭圆 + 双层红胶片波浪 + 两侧齿孔。
///
/// 没有任何随时间变化的参数，`shouldRepaint` 永远是 false。
class _SplashBackgroundPainter extends CustomPainter {
  const _SplashBackgroundPainter();

  @override
  void paint(Canvas canvas, Size size) {
    final width = size.width;
    final height = size.height;
    if (width <= 0 || height <= 0) return;

    canvas.drawRect(
      Offset.zero & size,
      Paint()..color = splashCanvas,
    );

    // 左上角的淡珊瑚光斑只画一次，不做呼吸动画。
    canvas.drawOval(
      Rect.fromCenter(
        center: Offset(width * 0.08, height * 0.18),
        width: width * 1.05,
        height: height * 0.78,
      ),
      Paint()..color = _corner,
    );

    final lightWave = Path()
      ..moveTo(0, height * 0.73)
      ..cubicTo(
        width * 0.27,
        height * 0.66,
        width * 0.60,
        height * 0.84,
        width,
        height * 0.75,
      )
      ..lineTo(width, height)
      ..lineTo(0, height)
      ..close();
    canvas.drawPath(lightWave, Paint()..color = _waveLight);

    final redWave = Path()
      ..moveTo(0, height * 0.86)
      ..cubicTo(
        width * 0.37,
        height * 0.79,
        width * 0.67,
        height * 0.94,
        width,
        height * 0.86,
      )
      ..lineTo(width, height)
      ..lineTo(0, height)
      ..close();
    canvas.drawPath(redWave, Paint()..color = _waveRed);

    // 胶片齿孔：静态、低对比，只给一点"胶片"暗示。
    final holeWidth = math.max(2.0, width * 0.012);
    final holeHeight = holeWidth * 2.2;
    final holePaint = Paint()..color = _perforation;
    for (final x in <double>[width * 0.045, width * 0.93]) {
      for (final ratio in <double>[0.08, 0.15]) {
        canvas.drawRRect(
          RRect.fromRectAndRadius(
            Rect.fromLTWH(x, height * ratio, holeWidth, holeHeight),
            Radius.circular(holeWidth / 2),
          ),
          holePaint,
        );
      }
    }
  }

  @override
  bool shouldRepaint(covariant _SplashBackgroundPainter oldDelegate) => false;
}

/// 细进度线：一条 38% 宽的品牌红片段从左往右匀速扫过。
///
/// 外面包了 `RepaintBoundary`，所以整个开屏循环播放期间，每帧真正重绘的
/// 只有这一小块矩形。
class _SplashProgressLine extends StatelessWidget {
  const _SplashProgressLine({
    required this.width,
    required this.height,
    required this.animation,
  });

  final double width;
  final double height;
  final Animation<double> animation;

  @override
  Widget build(BuildContext context) {
    final segment = width * .38;
    return RepaintBoundary(
      child: SizedBox(
        width: width,
        height: height,
        child: ClipRRect(
          borderRadius: BorderRadius.circular(height / 2),
          child: Stack(
            children: [
              const Positioned.fill(child: ColoredBox(color: _track)),
              Positioned.fill(
                child: AnimatedBuilder(
                  animation: animation,
                  // 用 Transform.translate 移动而不是改 left/width：不触发布局。
                  builder: (context, child) => Transform.translate(
                    offset: Offset(
                      animation.value * (width + segment) - segment,
                      0,
                    ),
                    child: child,
                  ),
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: SizedBox(
                      width: segment,
                      height: height,
                      child: const ColoredBox(color: _brand),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
