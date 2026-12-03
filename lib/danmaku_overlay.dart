import 'dart:math' as math;

import 'package:flutter/material.dart';

import 'danmaku_controller.dart';
import 'danmaku_models.dart';

class DanmakuFlight {
  const DanmakuFlight(
    this.item,
    this.text,
    this.lane,
    this.width,
    this.lifetimeMs,
  );
  final DanmakuItem item;
  final String text;
  final int lane;
  final double width;

  /// 本条弹幕独立的跨屏时长：按像素速度滚动时，长弹幕会停留更久。
  final int lifetimeMs;
}

/// 弹幕行与行之间的最小横向间距（0.8.40）。
///
/// 原来是 24px：手机上只有 4 行时看着还行，但行数放开到 8 行后 24px 会让
/// 同屏能塞的条数少一半，密集段落看起来"没什么弹幕"。官方弹幕的横向
/// 间距大约是半个字，12px 在 16px 字号下既不会叠字也不显稀。
const _danmakuGap = 12.0;

/// 同屏最多同时存在的弹幕条数（0.8.40）。
///
/// 原来 24 条是配合"只有 4 行"定的；行数放开后热点剧的高潮段落会被这条
/// 卡住，表现为"这段弹幕突然没了"。
const _danmakuMaxOnScreen = 40;

/// 连续 emoji（含变体选择符 / 零宽连接符 / 国旗区段码）。
///
/// 官方 App 的表情是图片，Flutter 这边拿到的是 `expandDanmakuEmoji` 展开
/// 出来的 Unicode emoji，混在白色描边文字里大小和基线都不一致，看着"怪"。
/// 单独切出来用略小一号的字号渲染，彩色 emoji 自己带色、不加描边，
/// 视觉上更接近官方那种"小图标"。
final _danmakuEmojiRun = RegExp(
  r'[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{2B00}-\u{2BFF}'
  r'\u{FE0F}\u{200D}\u{1F1E6}-\u{1F1FF}]+',
  unicode: true,
);

List<TextSpan> danmakuSpans(String text, TextStyle style) {
  final spans = <TextSpan>[];
  var index = 0;
  for (final match in _danmakuEmojiRun.allMatches(text)) {
    if (match.start > index) {
      spans.add(
        TextSpan(text: text.substring(index, match.start), style: style),
      );
    }
    final size = style.fontSize ?? 16;
    spans.add(
      TextSpan(
        text: match.group(0),
        style: style.copyWith(fontSize: size * .92),
      ),
    );
    index = match.end;
  }
  if (index < text.length) {
    spans.add(TextSpan(text: text.substring(index), style: style));
  }
  return spans;
}

List<DanmakuFlight> planDanmaku(
  List<DanmakuItem> items, {
  required double width,
  required int rows,
  required double Function(String) measure,
  int lifetimeMs = danmakuLifetimeMs,
  double? pixelsPerSecond,
  int minLifetimeMs = danmakuTvLifetimeMinMs,
  int maxLifetimeMs = danmakuTvLifetimeMaxMs,
}) {
  if (!width.isFinite ||
      width <= 0 ||
      rows < 1 ||
      lifetimeMs <= 0 ||
      minLifetimeMs <= 0 ||
      maxLifetimeMs < minLifetimeMs) {
    return const [];
  }
  final lanes = List<DanmakuFlight?>.filled(rows.clamp(1, 8), null);
  final sorted = items.toList()..sort((a, b) => a.timeMs.compareTo(b.timeMs));
  final seen = <String>{};
  final flights = <DanmakuFlight>[];
  for (final item in sorted) {
    if (item.id.isEmpty ||
        item.text.trim().isEmpty ||
        item.timeMs < 0 ||
        !seen.add(item.id)) {
      continue;
    }
    // 同屏上限按每条弹幕自己的存活时间算，避免电视长弹幕被漏计。
    if (flights
            .where(
              (flight) =>
                  item.timeMs - flight.item.timeMs < flight.lifetimeMs,
            )
            .length >=
        _danmakuMaxOnScreen) {
      continue;
    }
    final runes = item.text.runes;
    final text = trimDanmakuText(item.text, 100) + (runes.length > 100 ? '…' : '');
    final size = measure(text).ceilToDouble() + 8;
    final flightLifetime = danmakuTravelLifetimeMs(
      screenWidth: width,
      textWidth: size,
      pixelsPerSecond: pixelsPerSecond,
      fixedLifetimeMs: lifetimeMs,
      minLifetimeMs: minLifetimeMs,
      maxLifetimeMs: maxLifetimeMs,
    );
    final lane = lanes.indexWhere((previous) {
      if (previous == null) return true;
      final gap = item.timeMs - previous.item.timeMs;
      if (gap >= previous.lifetimeMs) return true;
      // 进场时上一条的右边缘要离屏幕右缘至少 24px，避免叠字。
      final initialGap =
          (width + previous.width) * gap / previous.lifetimeMs -
              previous.width;
      if (initialGap < _danmakuGap) return false;
      // 退场前本条不能追上上一条；按各自速度算重叠期末尾的间距。
      final overlapMs = math.min(
        (previous.lifetimeMs - gap).toDouble(),
        flightLifetime.toDouble(),
      );
      // 速度 = (屏宽 + 自身宽度) / 各自时长；注意这里的 width 是屏宽，
      // 而 flight.width 是文字宽度，别混用。
      final previousSpeed = (width + previous.width) / previous.lifetimeMs;
      final currentSpeed = (width + size) / flightLifetime;
      final endGap = initialGap + (previousSpeed - currentSpeed) * overlapMs;
      return endGap >= _danmakuGap;
    });
    if (lane < 0) continue;
    final flight = DanmakuFlight(item, text, lane, size, flightLifetime);
    lanes[lane] = flight;
    flights.add(flight);
  }
  return flights;
}

class DanmakuOverlay extends StatefulWidget {
  const DanmakuOverlay({
    super.key,
    required this.controller,
    required this.aspectRatio,
    this.lifetimeMs = danmakuLifetimeMs,
    this.pixelsPerSecond,
    this.minLifetimeMs = danmakuTvLifetimeMinMs,
    this.maxLifetimeMs = danmakuTvLifetimeMaxMs,
    this.spacious = false,
  });
  final DanmakuController controller;
  final double aspectRatio;

  /// 固定档：手机 / Windows 一条弹幕跨屏时长。
  final int lifetimeMs;

  /// 速度档：电视按目标像素速度滚动，每条弹幕按自身宽度算时长。
  /// 为空表示走 [lifetimeMs] 固定档。
  final double? pixelsPerSecond;

  final int minLifetimeMs;
  final int maxLifetimeMs;

  /// 电视大屏用更大的字号，避免远处看不清。
  final bool spacious;

  @override
  State<DanmakuOverlay> createState() => _DanmakuOverlayState();
}

class _DanmakuOverlayState extends State<DanmakuOverlay> {
  Object? _layout;
  List<DanmakuFlight> _schedule = const [];

  @override
  Widget build(BuildContext context) => IgnorePointer(
    child: ExcludeSemantics(
      child: LayoutBuilder(
        builder: (context, constraints) {
          if (!constraints.hasBoundedWidth ||
              !constraints.hasBoundedHeight ||
              constraints.maxWidth <= 0 ||
              constraints.maxHeight <= 0) {
            return const SizedBox.shrink();
          }
          final aspect = widget.aspectRatio.isFinite && widget.aspectRatio > 0
              ? widget.aspectRatio
              : 16 / 9;
          final width = math.min(
            constraints.maxWidth,
            constraints.maxHeight * aspect,
          );
          final height = math.min(
            constraints.maxHeight,
            constraints.maxWidth / aspect,
          );
          final fontSize = widget.spacious ? 26.0 : width < 600 ? 16.0 : 20.0;
          final scaler = MediaQuery.textScalerOf(context);
          final rowHeight = scaler.scale(fontSize) * 1.45;
          // 0.8.40：原来硬 clamp 到 4 行，竖屏弹幕只占屏幕上方 14%，
          // 密集段落里绝大部分弹幕在 lane 判定那步就被丢掉了 —— 用户看到
          // 的就是"弹幕偶尔不出来"。官方红果竖屏大约铺 6–8 行，这里放开到 8。
          final rows = ((height * .55 - 8) / rowHeight).floor().clamp(0, 8);
          // 0.8.40：字体加粗一档，投影改四向实心描边。
          //
          // 原来的 w600 + blurRadius 3 的投影在视频画面上糊成一团虚边，
          // 用户反馈"字体有点怪"。官方是白色粗体 + 黑色硬描边，这里用四个
          // 方向各 1px、零模糊的阴影模拟，边缘清晰、字也立得住。
          final style = TextStyle(
            fontSize: fontSize,
            fontWeight: FontWeight.w700,
            color: Colors.white,
            height: 1.2,
            shadows: const [
              Shadow(color: Color(0xCC000000), offset: Offset(-1, 0)),
              Shadow(color: Color(0xCC000000), offset: Offset(1, 0)),
              Shadow(color: Color(0xCC000000), offset: Offset(0, -1)),
              Shadow(color: Color(0xCC000000), offset: Offset(0, 1)),
            ],
          );
          return Center(
            child: SizedBox(
              width: width,
              height: height,
              child: ClipRect(
                child: AnimatedBuilder(
                  animation: widget.controller,
                  builder: (context, _) {
                    final controller = widget.controller;
                    if (!controller.visible || rows == 0) {
                      return const SizedBox.shrink();
                    }
                    final layout = (
                      controller,
                      controller.dataRevision,
                      width,
                      rows,
                      fontSize,
                      scaler,
                      widget.lifetimeMs,
                      widget.pixelsPerSecond,
                      widget.minLifetimeMs,
                      widget.maxLifetimeMs,
                      widget.spacious,
                    );
                    if (_layout != layout) {
                      _layout = layout;
                      _schedule = planDanmaku(
                        controller.items,
                        width: width,
                        rows: rows,
                        lifetimeMs: widget.lifetimeMs,
                        pixelsPerSecond: widget.pixelsPerSecond,
                        minLifetimeMs: widget.minLifetimeMs,
                        maxLifetimeMs: widget.maxLifetimeMs,
                        measure: (text) {
                          final painter = TextPainter(
                            text: TextSpan(
                              children: danmakuSpans(text, style),
                            ),
                            textDirection: TextDirection.ltr,
                            textScaler: scaler,
                            maxLines: 1,
                          )..layout();
                          final measured = painter.width;
                          painter.dispose();
                          return measured;
                        },
                      );
                    }
                    return Stack(
                      clipBehavior: Clip.none,
                      children: [
                        for (final flight in _schedule)
                          if (controller.positionMs >= flight.item.timeMs &&
                              controller.positionMs <
                                  flight.item.timeMs + flight.lifetimeMs)
                            Positioned(
                              key: ValueKey('danmaku-item-${flight.item.id}'),
                              left: 0,
                              top: 8 + flight.lane * rowHeight,
                              width: flight.width,
                              height: rowHeight,
                              child: _DanmakuMotion(
                                flight: flight,
                                width: width,
                                positionMs: controller.positionMs,
                                moving: controller.moving,
                                rate: controller.rate,
                                revision: controller.motionRevision,
                                style: style,
                                scaler: scaler,
                              ),
                            ),
                      ],
                    );
                  },
                ),
              ),
            ),
          );
        },
      ),
    ),
  );
}

/// 弹幕加载失败时的小提示（0.8.21）。
///
/// 弹幕失败以前是**完全静默**的：`status` / `canRetry` 写好了却没有任何界面
/// 用它，用户只能觉得"这一集弹幕没加载上"，也无从判断是该等一会儿还是重进。
/// 这里给一条能点的提示：文案短、不挡画面、只在当前窗口确实失败过时出现。
///
/// 放在视频层内部（`_withDanmaku`）而不是控件层，竖屏与全屏都能看到。
class DanmakuRetryHint extends StatelessWidget {
  const DanmakuRetryHint({super.key, required this.controller});

  final DanmakuController controller;

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: controller,
    builder: (context, _) {
      if (!controller.canRetry) return const SizedBox.shrink();
      // 用 Align 而不是 Positioned：Stack 的非定位子节点按 loose 约束铺满后
      // 对齐，避免依赖 ParentDataWidget 的祖先链（外层可能再包一层）。
      return Align(
        alignment: Alignment.topCenter,
        child: Padding(
          // 让开顶部的标题 / 返回行（竖屏 38 高、全屏返回键同高），
          // 不跟自己画的控件抢位置。
          padding: EdgeInsets.only(top: MediaQuery.paddingOf(context).top + 52),
          child: GestureDetector(
            key: const ValueKey('danmaku-retry'),
            behavior: HitTestBehavior.opaque,
            onTap: controller.retry,
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
              decoration: BoxDecoration(
                color: Colors.black.withValues(alpha: .58),
                borderRadius: BorderRadius.circular(999),
              ),
              child: const Text(
                '弹幕加载失败 · 点击重试',
                style: TextStyle(
                  fontSize: 12,
                  height: 1.2,
                  color: Colors.white,
                  fontWeight: FontWeight.w500,
                ),
              ),
            ),
          ),
        ),
      );
    },
  );
}

class _DanmakuMotion extends StatefulWidget {
  const _DanmakuMotion({
    required this.flight,
    required this.width,
    required this.positionMs,
    required this.moving,
    required this.rate,
    required this.revision,
    required this.style,
    required this.scaler,
  });
  final DanmakuFlight flight;
  final double width;
  final int positionMs;
  final bool moving;
  final double rate;
  final int revision;
  final TextStyle style;
  final TextScaler scaler;

  @override
  State<_DanmakuMotion> createState() => _DanmakuMotionState();
}

class _DanmakuMotionState extends State<_DanmakuMotion>
    with SingleTickerProviderStateMixin {
  late final AnimationController _motion = AnimationController(vsync: this);

  @override
  void initState() {
    super.initState();
    _sync();
  }

  @override
  void didUpdateWidget(_DanmakuMotion oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.revision != widget.revision ||
        oldWidget.width != widget.width ||
        oldWidget.flight.width != widget.flight.width ||
        oldWidget.flight.lifetimeMs != widget.flight.lifetimeMs ||
        oldWidget.flight.item.timeMs != widget.flight.item.timeMs) {
      _sync();
    }
  }

  void _sync() {
    _motion.stop();
    final lifetimeMs = widget.flight.lifetimeMs;
    final elapsed = (widget.positionMs - widget.flight.item.timeMs).clamp(
      0,
      lifetimeMs,
    );
    _motion.value = elapsed / lifetimeMs;
    if (widget.moving && elapsed < lifetimeMs) {
      _motion.animateTo(
        1,
        duration: Duration(
          microseconds: ((lifetimeMs - elapsed) * 1000 / widget.rate)
              .round()
              .clamp(1, 86400000000),
        ),
        curve: Curves.linear,
      );
    }
  }

  @override
  void dispose() {
    _motion.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: _motion,
    child: RepaintBoundary(
      child: Text.rich(
        TextSpan(children: danmakuSpans(widget.flight.text, widget.style)),
        style: widget.style,
        textScaler: widget.scaler,
        textDirection: TextDirection.ltr,
        maxLines: 1,
        softWrap: false,
      ),
    ),
    builder: (context, child) => Transform.translate(
      key: ValueKey('danmaku-motion-${widget.flight.item.id}'),
      offset: Offset(
        widget.width - (widget.width + widget.flight.width) * _motion.value,
        0,
      ),
      child: child,
    ),
  );
}
