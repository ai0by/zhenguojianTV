import 'package:flutter/material.dart';

import 'app_build.dart';

/// 品牌开屏（0.8.41 重做：白底 + 应用图标本身）。
///
/// ## 视觉
/// 用户对 0.8.34 那版深色橙光晕开屏的评价是"有点丑"，并要求"换成我们已有
/// 图标的风格，白底风格"。所以这里直接**复用应用图标本身**（`assets/brand/
/// app_icon.png`，白底 + 红色胶片 logo + 「真果鉴TV」+ 红色波浪），不再自造
/// 一套光晕视觉：
/// - 纯白底 + 一层静态暖光，图标作为圆角卡片居中浮起；
/// - 图标里已经有应用名，所以**下面不再重复打一遍 appName**（0.8.34 那版
///   在 logo 图下面又写了一次「真果鉴TV」，名字重了两遍，是"丑"的主因之一）；
/// - 图标下方只有一条细进度线和一行灰色提示，克制、干净。
///
/// ## 流畅度（本次重点）
/// 0.8.34 那版每帧 `AnimatedBuilder` 重建**整棵 Stack**：全屏径向渐变、暗角、
/// 带 `BoxShadow` 的 logo、加载条全都要重画，而且光晕呼吸靠每帧改
/// `blurRadius` 和渐变 alpha —— 电视盒子的 GPU 上就是持续的掉帧。
///
/// 现在拆成三层，各管各的：
/// 1. **静态层**：白底 + 暖光渐变，只画一次，永不重绘；
/// 2. **进场层**：`ScaleTransition` 作用在 `RepaintBoundary` 包住的图标卡片上，
///    是纯图层变换（GPU 合成），不重建 widget、不重绘像素；560ms 跑完就停；
/// 3. **循环层**：只有那条进度线在动，`RepaintBoundary` 把它限制在
///    136×3 / 300×4 的小矩形里，每帧重绘面积可以忽略。
///
/// 进场结束后整棵树不再产生任何 build/layout，只剩一个几十像素的线在重绘。
class TvSplashSurface extends StatefulWidget {
  const TvSplashSurface({super.key});

  @override
  State<TvSplashSurface> createState() => _TvSplashSurfaceState();
}

/// 开屏底色。与 Android `splash_background`、`_BootstrapBackdrop` 三处同色。
const splashCanvas = Color(0xFFFFFFFF);

/// 品牌红取自图标渐变里最深的一档，保证进度线跟图标是同一套红。
const _brand = Color(0xFFE1000A);
const _track = Color(0xFFF4E6E5);
const _caption = Color(0xFF8E8E93);
const _hairline = Color(0xFFF1E7E6);

/// 开屏图标资源。1024² 白底 PNG，由 `assets/brand/app_icon.svg` 栅格化而来。
const splashIconAsset = 'assets/brand/app_icon.png';

/// 解码宽度。
///
/// 电视端图标 264dp、手机 168dp；按电视 2x 屏算需要 528px，取 640 留余量。
/// 图标本身是大色块，640 已经看不出与 1024 原图的差别，内存却从
/// 1024²×4=4MB 降到 640²×4=1.6MB。
/// **预载与渲染必须用同一个 provider**，否则缓存键不一致，等于解码两次。
const _iconDecodeWidth = 640;

/// 开屏图标的图片源（预载与渲染共用）。
ImageProvider<Object> splashIconProvider() =>
    ResizeImage(AssetImage(splashIconAsset), width: _iconDecodeWidth);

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

  /// 图标卡片：.92 → 1.0，前 90% 时间走完，收尾缓。
  late final Animation<double> _cardScale = Tween<double>(
    begin: .92,
    end: 1,
  ).animate(
    CurvedAnimation(
      parent: _intro,
      curve: const Interval(0, .9, curve: Curves.easeOutCubic),
    ),
  );

  /// 文字与进度线：后 70% 时间淡入，避免和图标抢。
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
      // 电视 / 平板走大屏尺寸，手机走窄屏尺寸。600 是常见的折叠屏/小平板分界。
      final compact = constraints.maxWidth < 600;
      final cardSize = compact ? 168.0 : 264.0;
      final lineWidth = compact ? 148.0 : 340.0;
      final lineHeight = compact ? 3.0 : 4.0;
      return DecoratedBox(
        decoration: const BoxDecoration(color: splashCanvas),
        child: Stack(
          fit: StackFit.expand,
          children: [
            // ── 静态层：一层暖光，只画一次 ──────────────────────────────
            // 纯白满屏在电视上会显得空，这里垫一层极淡的品牌暖光把图标托起来。
            // 注意：**不能**让它随动画呼吸，全屏渐变每帧重绘就是 0.8.34 卡顿的来源。
            const IgnorePointer(
              child: DecoratedBox(
                decoration: BoxDecoration(
                  gradient: RadialGradient(
                    center: Alignment(0, -.06),
                    radius: .62,
                    colors: [Color(0xFFFFF0EE), Color(0x00FFFFFF)],
                  ),
                ),
              ),
            ),
            // ── 主体 ────────────────────────────────────────────────
            Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  ScaleTransition(
                    scale: _cardScale,
                    child: RepaintBoundary(child: _SplashIcon(size: cardSize)),
                  ),
                  SizedBox(height: compact ? 38 : 52),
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

/// 居中的应用图标卡片。
///
/// 阴影是**静态常量**：0.8.34 那版把 `blurRadius` 跟着呼吸动画改，等于每帧
/// 重新算一次模糊；这里一次性栅格化进 `RepaintBoundary` 的图层里。
class _SplashIcon extends StatelessWidget {
  const _SplashIcon({required this.size});

  final double size;

  @override
  Widget build(BuildContext context) {
    final radius = BorderRadius.circular(size * .26);
    return Semantics(
      label: appName,
      image: true,
      child: Container(
        width: size,
        height: size,
        decoration: BoxDecoration(
          borderRadius: radius,
          // 白图标落在白底上，没有描边就分不清边界，会被当成"图片浮在空中"。
          border: Border.all(color: _hairline),
          boxShadow: const [
            BoxShadow(
              color: Color(0x14000000),
              blurRadius: 26,
              offset: Offset(0, 10),
            ),
            BoxShadow(
              color: Color(0x0A000000),
              blurRadius: 4,
              offset: Offset(0, 1),
            ),
          ],
        ),
        child: ClipRRect(
          borderRadius: radius,
          child: Image(
            image: splashIconProvider(),
            fit: BoxFit.cover,
            // 512 → 148/232 是缩小，mipmap 双线性比默认的 low 干净得多。
            filterQuality: FilterQuality.medium,
            errorBuilder: (context, error, stack) =>
                const ColoredBox(color: _brand),
          ),
        ),
      ),
    );
  }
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
