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
/// 0.8.47（用户："我要你改的是图标，文字给我还原回去"）：
///
/// 0.8.46 把光晕从背景搬到三角标身上、让它跟着三角标往下走了约 50dp，
/// 结果光晕压到了字标上 —— 字标本身没动，但衬底变了，看起来就像「文字被改了」。
/// 现在**光晕与文字整体还原成 0.8.45 的位置**（光晕圆心仍是背景里的
/// `height * [_haloCenterRatio]`，居中列仍是原来的排布），只把**三角标**
/// 单独定位到光晕圆心：它不再参与居中列的高度计算（列里留一个同尺寸占位），
/// 所以字标 / 进度线 / 文案的坐标与 0.8.45 逐像素一致。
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

/// 光晕圆心的纵向位置（占屏高比例）。0.8.45 及以前就是 0.35，字标 / 进度线 /
/// 文案都按这个圆心排过版，0.8.47 起不再改动它 —— 改的是三角标的位置。
const splashHaloCenterRatio = 0.35;

/// 光晕半径（占短边比例）。沿用 0.8.45 的 `min(w, h) * 0.34`。
const splashHaloRadiusRatio = 0.34;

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
      final width = constraints.maxWidth;
      final height = constraints.hasBoundedHeight
          ? constraints.maxHeight
          : constraints.maxWidth;
      // 三角标圆心 = 背景光晕圆心（高度 * 0.35），水平居中。
      final markLeft = (width - markSize) / 2;
      final markTop = height * splashHaloCenterRatio - markSize / 2;
      return DecoratedBox(
        decoration: const BoxDecoration(color: splashCanvas),
        child: Stack(
          fit: StackFit.expand,
          children: [
            // ── 静态层：暖白胶片底 + 光晕，只画一次 ────────────────────
            const IgnorePointer(
              child: RepaintBoundary(
                child: CustomPaint(painter: _SplashBackgroundPainter()),
              ),
            ),
            // ── 文字列：排布与 0.8.45 完全一致（用户要求"文字还原回去"）──
            Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  // 给三角标占位，保持整列高度不变；三角标本身在下面单独定位。
                  SizedBox(height: markSize),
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
            // ── 图标：圆心对齐光晕圆心（0.8.47 改的是它，不是文字）────────
            Positioned(
              left: markLeft,
              top: markTop,
              width: markSize,
              height: markSize,
              child: ScaleTransition(
                scale: _cardScale,
                child: RepaintBoundary(child: BrandArt.mark(size: markSize)),
              ),
            ),
          ],
        ),
      );
    },
  );
}

/// 静态背景：暖白底 + 淡珊瑚椭圆 + 光晕 + 双层红胶片波浪 + 两侧齿孔。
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

    // 左上角的淡珊瑚光斑、中心的光晕都只画一次，不做呼吸动画。
    canvas.drawOval(
      Rect.fromCenter(
        center: Offset(width * 0.08, height * 0.18),
        width: width * 1.05,
        height: height * 0.78,
      ),
      Paint()..color = _corner,
    );

    // 0.8.47 还原：光晕圆心回到 0.35h（与三角标单独定位后的圆心重合），
    // 字标仍在光晕之外的下方，和 0.8.45 逐像素一致。
    final halo = math.min(width, height) * splashHaloRadiusRatio;
    canvas.drawOval(
      Rect.fromCircle(
        center: Offset(width / 2, height * splashHaloCenterRatio),
        radius: halo,
      ),
      Paint()..color = _halo,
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
