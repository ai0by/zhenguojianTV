import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'tv_splash.dart';

/// 开屏页（启动画面）。
///
/// 解决的问题：进入软件后，首页要等原生核心初始化 + 拉取第一批视频
/// 才显示内容，中间这段时间是空白等待。
///
/// 做法：先用开屏页盖住，等首页真正"有视频可播"再淡出，
/// 用户感知上就是"一点开就有画面"，而不是"进去后干等"。
///
/// 设计约束：
/// - 不阻塞启动：只做视觉遮挡，初始化逻辑仍在后台并行进行。
/// - **最多停留 [timeout]**：首次拉数据可能较慢，不能让用户干等；
///   超时后**无论如何都进入首页**，首页自己显示加载占位或离线提示。
/// - 淡出动画不改变布局，不影响底部导航与顶部标题栏。
///
/// 0.8.10 修复（用户反馈"选了香蕉这种不可用站源，退出再进就一直卡在加载页"）：
/// 原来 [timeout] 只把"最短展示时间"置位，仍然要求 `ready` 为真才淡出。
/// 而 `ready` 只在首页**真的拉到第一批视频**时才置位 —— 站源不可用、
/// 或者断网启动时它永远是 false，于是开屏页永久盖在上面，用户只能杀进程。
/// 现在超时是**硬超时**：时间一到直接放行，剩下的交给首页的
/// 错误态 / 离线态（首页本身有"重试"按钮，所以离线也能进）。
class AppSplash extends StatefulWidget {
  const AppSplash({
    super.key,
    required this.child,
    required this.ready,
    this.minimumDuration = const Duration(milliseconds: 420),
    this.timeout = const Duration(milliseconds: 2200),
    this.waitForReady = true,
  });

  /// 真正的主界面。
  final Widget child;

  /// 主界面是否已经准备好（例如首页已拉到第一批视频）。
  final ValueListenable<bool> ready;

  /// 开屏页最短展示时间，避免"闪一下就没了"。
  final Duration minimumDuration;

  /// 最长等待时间，超过则**强制**放行（不再等 [ready]）。
  final Duration timeout;

  /// 是否等主界面就绪才淡出。
  ///
  /// Windows 桌面版关掉它：桌面开屏是一段固定 1.5 秒的完整动画，落地页是
  /// 「发现」页（不是会回调 `onFeedReady` 的竖滑流），继续等 ready 只会让
  /// 每次启动都白白走满硬超时。
  final bool waitForReady;

  @override
  State<AppSplash> createState() => _AppSplashState();
}

class _AppSplashState extends State<AppSplash> {
  bool _dismissed = false;
  bool _minimumElapsed = false;
  bool _timedOut = false;
  Timer? _minimumTimer;
  Timer? _timeoutTimer;

  /// 淡出期间覆盖层仍在树上（`_dismissed` 已为真），
  /// 等透明度走完 0 才真正摘掉，避免深色开屏硬切到深色主界面。
  bool _visible = true;

  /// 淡出时长。
  ///
  /// 0.8.41 开屏改成白底后，淡出是"白 → 深色主界面"，240ms 太急，观感上是
  /// 一次闪白；拉到 320ms 并改成 easeInOut，是一段能看清的溶解。
  static const _fadeDuration = Duration(milliseconds: 320);

  @override
  void initState() {
    super.initState();
    _minimumTimer = Timer(widget.minimumDuration, () {
      if (!mounted) return;
      _minimumElapsed = true;
      _maybeDismiss();
    });
    _timeoutTimer = Timer(widget.timeout, () {
      if (!mounted) return;
      // 硬超时：置位后 `_maybeDismiss` 不再看 `ready`。
      _timedOut = true;
      _minimumElapsed = true;
      _maybeDismiss();
    });
    widget.ready.addListener(_maybeDismiss);
    _maybeDismiss();
  }

  @override
  void didUpdateWidget(covariant AppSplash oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.ready != widget.ready) {
      oldWidget.ready.removeListener(_maybeDismiss);
      widget.ready.addListener(_maybeDismiss);
    }
  }

  @override
  void dispose() {
    _minimumTimer?.cancel();
    _timeoutTimer?.cancel();
    widget.ready.removeListener(_maybeDismiss);
    super.dispose();
  }

  void _maybeDismiss() {
    if (!mounted || _dismissed) return;
    if (!_minimumElapsed) return;
    if (!_timedOut && widget.waitForReady && !widget.ready.value) return;
    setState(() => _dismissed = true);
  }

  @override
  Widget build(BuildContext context) {
    return Stack(
      fit: StackFit.expand,
      children: [
        widget.child,
        // 用 `IgnorePointer` + 淡出：淡出期间不吞掉首页的点击，
        // 否则刚进首页的前 300ms 遥控器/手指操作会被开屏页吃掉。
        if (_visible)
          IgnorePointer(
            child: AnimatedOpacity(
              opacity: _dismissed ? 0 : 1,
              duration: _fadeDuration,
              curve: Curves.easeInOut,
              onEnd: () {
                if (!_dismissed || !mounted) return;
                setState(() => _visible = false);
              },
              child: const _SplashSurface(),
            ),
          ),
      ],
    );
  }
}

/// 把开屏要用的图标提前解进图片缓存。
///
/// 这是"开屏不闪"的关键一步：图片解码是异步的，不预加载的话 Flutter 首帧
/// 画出来时图标还没就绪，用户看到的是"一层纯白 → 突然出现图标"的硬切。
///
/// 0.8.41 修掉一个隐性失效：这里原来用裸 `AssetImage('assets/logo.jpg')`
/// 预载，而 widget 侧用 `cacheWidth:` 解码 —— 两者的缓存键不一样，预载根本
/// 没命中，图标实际被**解码了两次**。现在两边都走 [splashIconProvider]，
/// 保证是同一个 provider。
///
/// 调用方已改成 `runApp` 之后再 `unawaited(...)`，所以这里即便慢也不再挡首帧。
Future<void> precacheSplashImage() async {
  final completer = Completer<void>();
  void finish() {
    if (!completer.isCompleted) completer.complete();
  }

  final stream = splashIconProvider().resolve(ImageConfiguration.empty);
  stream.addListener(
    ImageStreamListener(
      (image, synchronous) => finish(),
      onError: (error, stack) => finish(),
    ),
  );
  // 资源缺失 / 解码失败时不能卡住启动，最多等 2 秒就放行。
  await completer.future.timeout(const Duration(seconds: 2), onTimeout: () {});
}

/// 开屏页视觉：**三端统一**的白底图标开屏（[TvSplashSurface]）。
///
/// 0.8.41 起 Windows 不再单独走横版动画开屏（`windows_splash.dart` 已删除）：
/// 那版是深墨底 + 橙光晕 + 右侧胶片带 + 横扫流光，每帧一次全屏 `CustomPaint`，
/// 既跟"白底图标"的新视觉打架，也是桌面上肉眼可见的掉帧点。新的白底开屏是
/// 居中的一张圆角图标卡片，任何窗口比例下都不裁元素，没必要再分平台。
///
/// 状态栏图标改成**深色**：白底上再放浅色图标就看不见了。
class _SplashSurface extends StatelessWidget {
  const _SplashSurface();

  @override
  Widget build(BuildContext context) => const AnnotatedRegion<SystemUiOverlayStyle>(
    value: SystemUiOverlayStyle(
      statusBarColor: Colors.transparent,
      statusBarIconBrightness: Brightness.dark,
      statusBarBrightness: Brightness.light,
      systemNavigationBarIconBrightness: Brightness.dark,
    ),
    child: TvSplashSurface(),
  );
}
