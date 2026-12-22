import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';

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
  int maxOnScreen = _danmakuMaxOnScreen,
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
    // 0.9.3：原来每条都对 flights 全量 where 扫一遍（O(n²)），弹幕一多
    // 每次加载窗口都要白跑十几万次判定；倒序数到上限就停，超出最长存活
    // 时间的更早条目也不可能还在屏上，直接跳出。
    var onScreen = 0;
    for (var index = flights.length - 1; index >= 0; index--) {
      final flight = flights[index];
      final gap = item.timeMs - flight.item.timeMs;
      if (gap >= maxLifetimeMs && gap >= lifetimeMs) break;
      if (gap < flight.lifetimeMs && ++onScreen >= maxOnScreen) {
        break;
      }
    }
    if (onScreen >= maxOnScreen) continue;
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

/// 弹幕渲染层（0.8.47 重写）。
///
/// 借鉴姊妹项目 youniube/zhenguo-app：不再给每条弹幕挂一个
/// `AnimationController` + `Positioned` + `AnimatedBuilder`（同屏 40 条就是
/// 40 个 ticker、每帧 40 次 widget 重建），改成**单个 `Ticker` 驱动一个
/// `CustomPaint`**，用缓存的 `TextPainter` 把当前在屏的弹幕画出来：
///   - 每帧只 `_paint.value++` 触发 painter 重绘，**不重建 widget 树**；
///   - 暂停 / 缓冲时停掉 ticker，零帧开销；
///   - 弹幕时间轴由 `controller.timelinePositionMs` 自算，不依赖播放器事件
///     频率，弱网下视频再抖也不会带着弹幕层一起重建。
class _DanmakuOverlayState extends State<DanmakuOverlay>
    with SingleTickerProviderStateMixin {
  late final Ticker _ticker = createTicker(_onTick);
  final ValueNotifier<int> _paint = ValueNotifier<int>(0);
  _DanmakuTextCache? _text;
  TextStyle? _textStyle;
  TextScaler? _textScaler;
  Object? _layout;
  List<DanmakuFlight> _schedule = const [];
  double _rowHeight = 0;

  /// 上次触发重建时控制器可见性与数据版本（0.9.3）。
  ///
  /// 弹幕控制器每次开始/结束加载、切换状态都会 notifyListeners；以前这里
  /// 无条件 `setState`，等于每次窗口加载都重建一遍弹幕层（连带
  /// `LayoutBuilder` 与排布重算）。只有可见性或数据版本真的变了才需要重建。
  bool _lastVisible = false;
  int _lastDataRevision = -1;
  bool _lastRateTier = false;
  bool _warmupScheduled = false;

  /// 分帧排版新窗口文本：每帧 12 条，排完用真实宽度重排一次。
  void _scheduleTextWarmup() {
    if (_warmupScheduled) return;
    _warmupScheduled = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _warmupScheduled = false;
      if (!mounted) return;
      final text = _text;
      if (text == null || !text.hasPending) return;
      if (text.layoutPending(12)) {
        _scheduleTextWarmup();
      } else {
        // 全部排完：失效排布，下一帧 build 用真实宽度重排。
        setState(() => _layout = null);
      }
    });
  }

  @override
  void initState() {
    super.initState();
    _lastVisible = widget.controller.visible;
    _lastDataRevision = widget.controller.dataRevision;
    widget.controller.addListener(_changed);
    _syncTicker();
  }

  @override
  void didUpdateWidget(DanmakuOverlay oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller.removeListener(_changed);
      widget.controller.addListener(_changed);
      _lastVisible = widget.controller.visible;
      _lastDataRevision = widget.controller.dataRevision;
      _layout = null;
      _syncTicker();
    }
  }

  void _changed() {
    if (!mounted) return;
    _syncTicker();
    final controller = widget.controller;
    final visible = controller.visible;
    final revision = controller.dataRevision;
    final rateTier = controller.rate > 1.01;
    if (visible == _lastVisible &&
        revision == _lastDataRevision &&
        rateTier == _lastRateTier) {
      return;
    }
    _lastVisible = visible;
    _lastDataRevision = revision;
    _lastRateTier = rateTier;
    setState(() {});
  }

  void _syncTicker() {
    if (!mounted) return;
    if (widget.controller.moving) {
      if (!_ticker.isActive) _ticker.start();
    } else if (_ticker.isActive) {
      _ticker.stop();
    }
  }

  Duration _lastPaint = Duration.zero;

  void _onTick(Duration elapsed) {
    if (!mounted || !widget.controller.visible) return;
    // 弹幕限帧 30fps：滚动 30fps 足够顺滑，每 vsync 全量重绘在
    // 120Hz 屏上是 120 次/秒，与视频纹理合成抢 GPU，密度峰值时
    // 偶发越线丢帧。限到约 33ms 一帧，合成成本直接减半以上。
    if (elapsed >= _lastPaint &&
        elapsed - _lastPaint < const Duration(milliseconds: 33)) {
      return;
    }
    _lastPaint = elapsed;
    _paint.value++;
  }

  @override
  void dispose() {
    widget.controller.removeListener(_changed);
    _ticker.dispose();
    _paint.dispose();
    _text?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    _syncTicker();
    return IgnorePointer(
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
            final controller = widget.controller;
            _lastVisible = controller.visible;
            _lastDataRevision = controller.dataRevision;
            if (!controller.visible) return const SizedBox.shrink();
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
              // 单向阴影：四向阴影等于每条弹幕画 5 遍，满载 40 条时
              // 重绘量翻倍。单向 + w700 粗体在视频上仍立得住。
              shadows: const [
                Shadow(color: Color(0xCC000000), offset: Offset(1, 1)),
              ],
            );
            // 0.9.3：文字排版缓存只跟字体/缩放有关，**不要**随 dataRevision
            // 一起销毁重建。
            //
            // 以前每次新弹幕窗口回来（dataRevision 变化）都会 new 一个
            // `_DanmakuTextCache` 并把旧的 `TextPainter` 全 dispose 掉，接着
            // `planDanmaku` 对全部在缓存里的弹幕（最多 6 个窗口 × 90 条）
            // 重新 `TextPainter.layout()` 一遍 —— 这一步就在 build 里同步跑，
            // 于是"每加载一次弹幕就卡一下"。缓存跨窗口复用后，新窗口只排版
            // 新出现的那 ~90 条文本，旧文本直接命中宽度缓存。
            if (_text == null ||
                _textStyle != style ||
                _textScaler != scaler) {
              _text?.dispose();
              _text = _DanmakuTextCache(style, scaler);
              _textStyle = style;
              _textScaler = scaler;
              _layout = null;
            }
            // 倍速 >1 时同屏上限 40→24：帧产出与弹幕周转同时 +25%，
            // 密度峰值最容易越线；降上限保顺滑，1.0x 不受影响。
            final maxOnScreen = controller.rate > 1.01 ? 24 : _danmakuMaxOnScreen;
            final layout = (
              controller,
              controller.dataRevision,
              maxOnScreen,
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
              final text = _text!;
              _rowHeight = rowHeight;
              _schedule = rows == 0
                  ? const []
                  : planDanmaku(
                      controller.items,
                      width: width,
                      rows: rows,
                      lifetimeMs: widget.lifetimeMs,
                      maxOnScreen: maxOnScreen,
                      pixelsPerSecond: widget.pixelsPerSecond,
                      minLifetimeMs: widget.minLifetimeMs,
                      maxLifetimeMs: widget.maxLifetimeMs,
                      measure: text.measure,
                    );
            }
            final text = _text;
            if (text != null && text.hasPending) _scheduleTextWarmup();
            if (text == null || _schedule.isEmpty) return const SizedBox.shrink();
            return Center(
              child: SizedBox(
                width: width,
                height: height,
                child: ClipRect(
                  child: RepaintBoundary(
                    child: CustomPaint(
                      key: const ValueKey('danmaku-canvas'),
                      size: Size(width, height),
                      painter: _DanmakuPainter(
                        repaint: _paint,
                        controller: controller,
                        schedule: _schedule,
                        text: text,
                        rowHeight: _rowHeight,
                      ),
                    ),
                  ),
                ),
              ),
            );
          },
        ),
      ),
    );
  }
}

/// 弹幕文字排版缓存（0.8.47）。
///
/// `TextPainter.layout()` 是弹幕渲染里最贵的一步，以前每帧、每条弹幕都新建
/// 一个。这里按文本内容缓存：同一集里重复弹幕直接复用，测量和绘制共用同一份
/// `TextPainter`，保证宽度一致不叠字。
/// 一条弹幕的预渲染结果：排版宽度 + 录好的 [ui.Picture]。
///
/// 每帧 `TextPainter.paint` 要逐字光栅化（带阴影更贵），同屏
/// 24–40 条 × 30fps 与视频纹理同帧合成，密度峰值时越线丢帧。
/// 录成 Picture 后每帧只 `drawPicture` 回放显示列表。
class _DanmakuGlyph {
  _DanmakuGlyph(this.width, this.picture, this._painter);
  final double width;
  final ui.Picture picture;
  final TextPainter _painter;
  void dispose() {
    picture.dispose();
    _painter.dispose();
  }
}

class _DanmakuTextCache {
  _DanmakuTextCache(this.style, this.scaler);
  final TextStyle style;
  final TextScaler scaler;
  final _cache = <String, _DanmakuGlyph>{};

  /// 待分帧排版的新文本（窗口加载时一次进来约 90 条）。
  ///
  /// 以前 planDanmaku 在 build 里对全部新文本同步 TextPainter.layout()，
  /// 每加载一窗（1.25 倍速约每 24 秒）就卡一下。现在 measure 未命中
  /// 先按字数估宽排布、把文本排进队列，overlay 每帧只排 12 条，
  /// 排完再用真实宽度重排一次；在屏弹幕绘制时未命中仍立即排版
  /// （同屏最多几十条、且只排真正画到的）。
  final _pending = <String>{};

  bool get hasPending => _pending.isNotEmpty;

  double measure(String text) {
    final cached = _cache[text];
    if (cached != null) return cached.width;
    _pending.add(text);
    final fontSize = style.fontSize ?? 16;
    return text.runes.length * fontSize * .95 + 8;
  }

  /// 分帧排版：每帧最多排 [limit] 条，返回是否还有剩余。
  bool layoutPending(int limit) {
    var done = 0;
    while (_pending.isNotEmpty && done < limit) {
      final text = _pending.first;
      _pending.remove(text);
      _obtain(text);
      done++;
    }
    return _pending.isNotEmpty;
  }

  _DanmakuGlyph _obtain(String text) {
    final cached = _cache.remove(text);
    if (cached != null) {
      _cache[text] = cached;
      return cached;
    }
    final painter = TextPainter(
      text: TextSpan(children: danmakuSpans(text, style)),
      textDirection: TextDirection.ltr,
      textScaler: scaler,
      maxLines: 1,
    )..layout();
    final recorder = ui.PictureRecorder();
    final canvas = Canvas(recorder);
    painter.paint(canvas, Offset.zero);
    final picture = recorder.endRecording();
    final glyph = _DanmakuGlyph(painter.width, picture, painter);
    _cache[text] = glyph;
    // 一集最多缓存 6 个 30 秒窗口 × 90 条 = 540 条，旧上限 512 会在满载时
    // 反复淘汰刚排好的文本，下一次窗口加载又得重新 layout。抬到 1024。
    while (_cache.length > 1024) {
      _cache.remove(_cache.keys.first)?.dispose();
    }
    return glyph;
  }

  /// 绘制热路径（0.9.3）：每帧每条在屏弹幕都会走到这里，**不要再做 LRU
  /// 的 remove+put**（一帧几十次 map 改写纯属浪费）。只有未命中时才去排版
  /// 并插入；命中直接画。
  void paint(Canvas canvas, String text, Offset offset) {
    var glyph = _cache[text];
    if (glyph == null) {
      glyph = _obtain(text);
    }
    canvas.save();
    canvas.translate(offset.dx, offset.dy);
    canvas.drawPicture(glyph.picture);
    canvas.restore();
  }

  void dispose() {
    for (final glyph in _cache.values) {
      glyph.dispose();
    }
    _cache.clear();
  }
}

class _DanmakuPainter extends CustomPainter {
  _DanmakuPainter({
    required Listenable repaint,
    required this.controller,
    required this.schedule,
    required this.text,
    required this.rowHeight,
  }) : _maxLifetimeMs = schedule.fold(
         0,
         (max, flight) => math.max(max, flight.lifetimeMs),
       ),
       super(repaint: repaint);
  final int _maxLifetimeMs;
  final DanmakuController controller;
  final List<DanmakuFlight> schedule;
  final _DanmakuTextCache text;
  final double rowHeight;

  @override
  void paint(Canvas canvas, Size size) {
    if (!controller.visible) return;
    final time = controller.timelinePositionMs;
    canvas.save();
    canvas.clipRect(Offset.zero & size);
    // schedule 按 timeMs 升序（planDanmaku 已排序）：二分定位到
    // 可能还在屏的最早一条，不再每帧全表扫描最多 540 条。
    var lo = 0;
    var hi = schedule.length;
    final earliest = time - _maxLifetimeMs;
    while (lo < hi) {
      final mid = (lo + hi) >> 1;
      if (schedule[mid].item.timeMs <= earliest) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    for (var index = lo; index < schedule.length; index++) {
      final flight = schedule[index];
      final start = flight.item.timeMs;
      if (start > time) break;
      if (time >= start + flight.lifetimeMs) continue;
      final progress = (time - start) / flight.lifetimeMs;
      final x = size.width - (size.width + flight.width) * progress;
      text.paint(canvas, flight.text, Offset(x, 8 + flight.lane * rowHeight));
    }
    canvas.restore();
  }

  @override
  bool shouldRepaint(_DanmakuPainter oldDelegate) =>
      oldDelegate.schedule != schedule ||
      oldDelegate.text != text ||
      oldDelegate.rowHeight != rowHeight ||
      oldDelegate.controller != controller;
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
