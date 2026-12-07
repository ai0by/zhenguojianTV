import 'dart:math' as math;

import 'package:flutter/material.dart';

import 'brand_art.dart';

/// 品牌矢量图的渲染器。
///
/// 图形数据由 `brand_art.dart` 生成（SVG 路径直译成 Path 指令），这里只负责
/// 把「SVG 坐标系」映射到实际尺寸并按 [BrandShape] 描述绘制。
///
/// 为什么不引 flutter_svg：见 brand_art.dart 顶部说明 —— 本机没有 Flutter
/// SDK，无法验证新依赖在 CI 上能否解析，而构建只有 CI 一条路可走。
class BrandPainter extends CustomPainter {
  const BrandPainter({
    required this.shapes,
    required this.designSize,
    this.bounds,
    this.fit = BoxFit.contain,
    this.alignment = Alignment.center,
  });

  /// 图形列表（坐标仍在 SVG 坐标系里）。
  final List<BrandShape> shapes;

  /// SVG 画布尺寸（viewBox）。
  final Size designSize;

  /// 内容实际包围盒。给了就按它缩放，避免图形在画布里偏到一角。
  final Rect? bounds;

  final BoxFit fit;
  final Alignment alignment;

  @override
  void paint(Canvas canvas, Size size) {
    if (size.isEmpty || size.width.isInfinite || size.height.isInfinite) {
      return;
    }
    if (shapes.isEmpty) return;

    final source = bounds ?? (Offset.zero & designSize);
    if (source.width <= 0 || source.height <= 0) return;

    // contain 保证整幅可见、绝不放大；cover 只在确实需要铺满时用。
    final scale = fit == BoxFit.cover
        ? math.max(size.width / source.width, size.height / source.height)
        : math.min(size.width / source.width, size.height / source.height);

    // 按 alignment 把 source 居中/对齐到 target。
    final dx = (size.width - source.width * scale) * (alignment.x + 1) / 2 -
        source.left * scale;
    final dy = (size.height - source.height * scale) * (alignment.y + 1) / 2 -
        source.top * scale;

    canvas.save();
    canvas.translate(dx, dy);
    canvas.scale(scale);
    _paintShapes(canvas, source.inflate(source.longestSide * 0.05));
    canvas.restore();
  }

  void _paintShapes(Canvas canvas, Rect layerBounds) {
    final cutouts = shapes.where((s) => s.isCutout).toList(growable: false);
    if (cutouts.isEmpty) {
      for (final shape in shapes) {
        _drawOne(canvas, shape);
      }
      return;
    }
    // 有镂空（SVG mask）时先离屏合成，再用 dstOut 把洞挖出来。
    canvas.saveLayer(layerBounds, Paint());
    for (final shape in shapes) {
      if (!shape.isCutout) _drawOne(canvas, shape);
    }
    final punch = Paint()
      ..blendMode = BlendMode.dstOut
      ..isAntiAlias = true;
    for (final shape in cutouts) {
      canvas.drawPath(shape.path, punch);
    }
    canvas.restore();
  }

  void _drawOne(Canvas canvas, BrandShape shape) {
    final box = shape.path.getBounds();
    final opacity = shape.opacity.clamp(0.0, 1.0);

    // 描边形状（SVG 里的高光细线）单独走一条路：只有 stroke，没有 fill。
    if (shape.strokeColor != null && shape.strokeWidth > 0) {
      final paint = Paint()
        ..isAntiAlias = true
        ..style = PaintingStyle.stroke
        ..strokeWidth = shape.strokeWidth
        ..color = shape.strokeColor!.withValues(
          alpha: shape.strokeColor!.a * opacity,
        );
      canvas.drawPath(shape.path, paint);
      return;
    }

    final gradient = shape.gradient;
    final paint = Paint()..isAntiAlias = true;
    if (gradient == null) {
      paint.color = (shape.color ?? const Color(0xFF000000))
          .withValues(alpha: (shape.color ?? const Color(0xFF000000)).a * opacity);
      canvas.drawPath(shape.path, paint);
      return;
    }

    paint.shader = _shader(gradient, box);
    if (opacity >= 1) {
      canvas.drawPath(shape.path, paint);
      return;
    }
    // 渐变色的透明度已经烘进 stop 颜色里，只能在图层上再乘一次整体不透明度。
    canvas.saveLayer(
      box,
      Paint()..color = Colors.white.withValues(alpha: opacity),
    );
    canvas.drawPath(shape.path, paint);
    canvas.restore();
  }

  Shader _shader(BrandGradient grad, Rect box) {
    // SVG 的 objectBoundingBox 坐标 → 路径包围盒内的绝对坐标。
    if (grad.isRadial) {
      final center = Offset(
        box.left + box.width * grad.cx,
        box.top + box.height * grad.cy,
      );
      final radius = math.max(box.width, box.height) * grad.radius;
      return RadialGradient(colors: grad.colors, stops: grad.stops)
          .createShader(Rect.fromCircle(center: center, radius: radius));
    }
    return LinearGradient(colors: grad.colors, stops: grad.stops)
        .createShader(
      Rect.fromLTRB(
        box.left + box.width * grad.x1,
        box.top + box.height * grad.y1,
        box.left + box.width * grad.x2,
        box.top + box.height * grad.y2,
      ),
    );
  }

  @override
  bool shouldRepaint(covariant BrandPainter old) =>
      old.shapes != shapes ||
      old.designSize != designSize ||
      old.fit != fit ||
      old.bounds != bounds ||
      old.alignment != alignment;
}

/// 品牌矢量图组件。
///
/// - [BrandArt.mark] 只画 logo 主体（关于对话框、列表占位等用它）
/// - [BrandArt.splash] 整幅开屏插画（铺满）
/// - [BrandArt.icon] 带白底与文字的完整图标
class BrandArt extends StatelessWidget {
  const BrandArt.mark({super.key, this.size = 64})
      : _kind = _BrandKind.mark,
        width = 200;

  const BrandArt.splash({super.key, required bool television})
      : _kind = television ? _BrandKind.splashTv : _BrandKind.splashPhone,
        size = null,
        width = 200;

  const BrandArt.icon({super.key, this.size = 96})
      : _kind = _BrandKind.icon,
        width = 200;

  /// 应用图标里那枚「真果鉴TV」字标，按给定宽度等比缩放。
  const BrandArt.wordmark({super.key, this.width = 200})
      : _kind = _BrandKind.wordmark,
        size = null;

  final _BrandKind _kind;

  /// 固定边长；为 null 表示铺满父级（开屏用）。
  final double? size;

  /// [BrandArt.wordmark] 的目标宽度。
  final double width;

  @override
  Widget build(BuildContext context) {
    // 0.8.26：全部改成 contain + 贴底对齐。
    //
    // 原来开屏用 cover，18:9 / 19.5:9 的手机比设计稿（1080×1920，9:16）更高，
    // cover 会先把整幅图放大约 25% 再左右裁掉一圈 —— 用户看到的是
    // "logo 变大、两侧装饰点被切掉"，跟设计稿完全不是一回事。
    //
    // 现在改成「整幅可见、绝不放大」：多出来的高度全部留在上方（开屏图顶部
    // 本来就是纸白留白，和底色无缝），底部的红色波形始终贴着屏幕下沿 ——
    // 这是设计稿里它唯一成立的位置。电视版横图是 16:9，屏幕通常也是 16:9，
    // contain 与 cover 等价，居中即可。
    final (design, bounds, fit, alignment) = switch (_kind) {
      _BrandKind.mark => (
          brandMarkSize,
          brandMarkBounds,
          BoxFit.contain,
          Alignment.center,
        ),
      _BrandKind.splashPhone => (
          brandSplashPhoneSize,
          brandSplashPhoneBounds,
          BoxFit.contain,
          Alignment.bottomCenter,
        ),
      _BrandKind.splashTv => (
          brandSplashTvSize,
          brandSplashTvBounds,
          BoxFit.contain,
          Alignment.center,
        ),
      _BrandKind.icon => (
          brandIconSize,
          brandIconBounds,
          BoxFit.contain,
          Alignment.center,
        ),
      _BrandKind.wordmark => (
          brandWordmarkSize,
          brandWordmarkBounds,
          BoxFit.contain,
          Alignment.center,
        ),
    };

    final painter = BrandPainter(
      shapes: _shapesFor(_kind),
      designSize: design,
      bounds: bounds,
      fit: fit,
      alignment: alignment,
    );

    if (size == null) {
      if (_kind == _BrandKind.wordmark) {
        final ratio = brandWordmarkBounds.height / brandWordmarkBounds.width;
        return CustomPaint(painter: painter, size: Size(width, width * ratio));
      }
      return CustomPaint(painter: painter, size: Size.infinite);
    }
    return CustomPaint(
      size: Size.square(size!),
      painter: painter,
    );
  }
}

enum _BrandKind { mark, splashPhone, splashTv, icon, wordmark }

/// 生成出来的 Path 只读复用：每次 build 重新构造几百段贝塞尔没有必要，
/// 开屏又恰好是最在意首帧的地方。
final Map<_BrandKind, List<BrandShape>> _shapeCache =
    <_BrandKind, List<BrandShape>>{};

List<BrandShape> _shapesFor(_BrandKind kind) => _shapeCache.putIfAbsent(
      kind,
      () => switch (kind) {
        _BrandKind.mark => brandMarkShapes(),
        _BrandKind.splashPhone => brandSplashPhoneShapes(),
        _BrandKind.splashTv => brandSplashTvShapes(),
        _BrandKind.icon => brandIconShapes(),
        _BrandKind.wordmark => brandWordmarkShapes(),
      },
    );

/// 启动前预热矢量路径（替代原来的位图 `precacheImage`）。
///
/// 位图开屏需要把图片解码进缓存才不会"闪一下出现"；矢量图没有解码这一步，
/// 但把几百段 Path 指令拼成 Path 对象也要几毫秒 —— 放在 `runApp` 之前做，
/// 首帧就只剩一次 `drawPath`，用户看不到任何跳变。
void warmUpBrandArt({bool television = false}) {
  _shapesFor(_BrandKind.mark);
  _shapesFor(_BrandKind.wordmark);
  _shapesFor(television ? _BrandKind.splashTv : _BrandKind.splashPhone);
}
