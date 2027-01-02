import 'dart:async';
import 'dart:math';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'core_bridge.dart';
import 'app_layout.dart';
import 'models.dart';
import 'remote_widgets.dart';

/// 是否有常驻鼠标的桌面平台。
///
/// 判据刻意用 `defaultTargetPlatform` 而不是 `Platform.isWindows`：
/// `flutter test` 的默认目标平台是 Android，因此所有用这个 getter 守住的
/// 桌面专属 UI（Hero 横幅、悬停抬升、画中画浮层）在 widget 测试里都不会
/// 出现，`find.byType(DramaCover)` 这类计数断言不会被新的装饰节点打破。
bool get isDesktopPlatform =>
    !kIsWeb &&
    (defaultTargetPlatform == TargetPlatform.windows ||
        defaultTargetPlatform == TargetPlatform.macOS ||
        defaultTargetPlatform == TargetPlatform.linux);

Future<void> saveUserChange(
  BuildContext context,
  Future<void> Function() action,
) async {
  try {
    await action();
  } catch (_) {
    if (context.mounted) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('未能保存，请检查存储空间和权限后重试。')));
    }
  }
}

class RefreshAction extends StatefulWidget {
  const RefreshAction({
    super.key,
    required this.loading,
    required this.tooltip,
    required this.onPressed,
    this.onBusyTap,
  });
  final bool loading;
  final String tooltip;
  final VoidCallback? onPressed;

  /// 正在加载时点它做什么（可选）。
  ///
  /// 0.8.45：详情页的「更新剧集信息」在红果上可能要等十几秒（服务端概率性
  /// 拒绝 → 换设备重发），这期间按钮是禁用的，用户连点几次毫无反馈，就会
  /// 以为按钮坏了。传了这个回调之后，忙碌时点击至少给一句提示。
  final VoidCallback? onBusyTap;

  @override
  State<RefreshAction> createState() => _RefreshActionState();
}

class _RefreshActionState extends State<RefreshAction>
    with SingleTickerProviderStateMixin {
  late final AnimationController _rotation;

  @override
  void initState() {
    super.initState();
    _rotation = AnimationController(
      vsync: this,
      duration: const Duration(seconds: 1),
    );
    if (widget.loading) _rotation.repeat();
  }

  @override
  void didUpdateWidget(covariant RefreshAction oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.loading == oldWidget.loading) return;
    if (widget.loading) {
      _rotation.repeat();
    } else {
      _rotation.reset();
    }
  }

  @override
  void dispose() {
    _rotation.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Semantics(
    liveRegion: true,
    value: widget.loading ? '正在更新' : null,
    child: IconButton(
      tooltip: widget.loading ? '正在更新' : widget.tooltip,
      onPressed: widget.loading ? widget.onBusyTap : widget.onPressed,
      disabledColor: widget.loading
          ? Theme.of(context).colorScheme.primary
          : null,
      icon: RotationTransition(
        turns: _rotation,
        child: const Icon(Icons.refresh_rounded),
      ),
    ),
  );
}

class DramaCover extends StatelessWidget {
  const DramaCover({
    super.key,
    required this.drama,
    required this.repository,
    this.radius = 14,
    this.showEpisodeBadge = true,
    this.showVipBadge = true,
  });
  final Drama drama;
  final AppRepository repository;
  final double radius;

  /// 封面左下「共 N 集」角标。手机端卡片封面外已有集数文字行，
  /// 再压角标会和站源 chip 打架，传 false 只留封面本身。
  final bool showEpisodeBadge;
  final bool showVipBadge;
  static const imagesDisabled = bool.fromEnvironment('DISABLE_REMOTE_IMAGES');

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final placeholder = Container(
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: [colors.surfaceContainerHighest, colors.surfaceContainer],
        ),
      ),
      child: Center(
        child: Icon(
          Icons.movie_creation_outlined,
          size: 40,
          color: colors.onSurfaceVariant,
        ),
      ),
    );
    return ClipRRect(
      borderRadius: BorderRadius.circular(radius),
      child: Stack(
        fit: StackFit.expand,
        children: [
          placeholder,
          if (!imagesDisabled && drama.id.isNotEmpty)
            CachedCoverImage(
              key: ValueKey('${drama.id}\u0000${drama.cover}'),
              drama: drama,
              repository: repository,
              placeholder: placeholder,
            ),
          Positioned.fill(
            child: IgnorePointer(
              child: DecoratedBox(
                decoration: BoxDecoration(
                  // 0.8.28：渐变只压下半张海报，上半张保留原本的画面亮度。
                  // 从整张图的中心就开始压黑会让海报墙发灰，媒体库类应用
                  // 都是「海报自己发光 + 底部一小段渐变托字」。
                  gradient: LinearGradient(
                    begin: const Alignment(0, .18),
                    end: Alignment.bottomCenter,
                    colors: [
                      Colors.transparent,
                      Colors.black.withValues(alpha: .72),
                    ],
                  ),
                ),
              ),
            ),
          ),
          if (showEpisodeBadge && drama.episodes > 0)
            Positioned(
              left: 9,
              bottom: 9,
              child: Text(
                '共 ${drama.episodes} 集',
                style: const TextStyle(color: Colors.white, fontSize: 12),
              ),
            ),
          if (showVipBadge && drama.vip)
            Positioned(
              left: 8,
              top: 8,
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
                decoration: BoxDecoration(
                  color: const Color(0xFFF6C86B),
                  borderRadius: BorderRadius.circular(6),
                ),
                child: const Text(
                  'VIP',
                  style: TextStyle(
                    color: Color(0xFF40300D),
                    fontSize: 11,
                    fontWeight: FontWeight.w800,
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class CachedCoverImage extends StatefulWidget {
  const CachedCoverImage({
    super.key,
    required this.drama,
    required this.repository,
    required this.placeholder,
  });
  final Drama drama;
  final AppRepository repository;
  final Widget placeholder;
  @override
  State<CachedCoverImage> createState() => _CachedCoverImageState();
}

class _CachedCoverImageState extends State<CachedCoverImage> {
  late Future<String> _file;
  int _coverRevision = 0;
  bool _coverFailed = false;
  bool _retryOnFailure = false;
  bool _retryQueued = false;
  String _coverErrorCode = '';
  String _coverErrorMessage = '';
  String? _failedPath;

  /// 当前在 repository 侧登记等待名额的那张封面（按实际请求的 drama 记，
  /// 自动重试可能换成元数据刷新后的新地址）。销毁/换片时按它精确释放。
  Drama? _waiterDrama;

  /// 0.9.4：失败后自动重试（1.5s / 3s / 6s，最多 3 次）。
  ///
  /// 以前失败就一直停在重试图标上，只有重启 App 才会再请求一次——用户看到
  /// 的就是「切站源后有几张图不加载，重启就正常」。瞬时网络失败现在会自己
  /// 恢复；三次都失败才把重试按钮留给用户。
  Timer? _autoRetryTimer;
  int _autoRetries = 0;
  bool _retrying = false;
  static const _maxAutoRetries = 3;

  /// 用户点过刷新按钮后接管：取消待执行的自动重试，自动结果迟到不覆盖
  /// 手动状态，手动失败后也不再排自动重试（含元数据触发的）。
  /// 成功或换片后解除。
  bool _manualTakenOver = false;

  /// 当前 `_file` 请求在途。失败后重试期间失败态常驻（按钮可点、长按看
  /// 原因），只在按钮右下加小转圈，不切回无按钮 placeholder。
  bool _requestPending = false;

  /// 上次实际解码宽度（重试时按同一宽度 evict 图片缓存）。
  int _decodeWidth = 440;

  @override
  void initState() {
    super.initState();
    _coverRevision = widget.repository.catalogUpdates.coverRevision(
      widget.drama.id,
    );
    widget.repository.catalogUpdates.addListener(_metadataChanged);
    _file = _requestCover();
  }

  @override
  void didUpdateWidget(covariant CachedCoverImage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.repository != widget.repository) {
      oldWidget.repository.catalogUpdates.removeListener(_metadataChanged);
      widget.repository.catalogUpdates.addListener(_metadataChanged);
    }
    if (oldWidget.repository != widget.repository ||
        oldWidget.drama.id != widget.drama.id ||
        oldWidget.drama.cover != widget.drama.cover ||
        oldWidget.drama.source != widget.drama.source) {
      final previous = _waiterDrama;
      _waiterDrama = null;
      if (previous != null) {
        oldWidget.repository.releaseCover(previous, this);
      }
      _autoRetryTimer?.cancel();
      _autoRetryTimer = null;
      _autoRetries = 0;
      _manualTakenOver = false;
      _coverFailed = _retryOnFailure = false;
      _coverErrorCode = '';
      _coverErrorMessage = '';
      _failedPath = null;
      _coverRevision = widget.repository.catalogUpdates.coverRevision(
        widget.drama.id,
      );
      _file = _requestCover();
    }
  }

  /// 请求封面。站源未返回海报时会抛错，这里统一转成失败的 Future，
  /// 交给 FutureBuilder 走重试界面，避免未捕获异常。
  Future<String> _requestCover({bool force = false, bool manual = false}) {
    final drama = force
        ? widget.repository.catalogUpdates.current(widget.drama)
        : widget.drama;
    late final Future<String> request;
    try {
      final previous = _waiterDrama;
      if (previous != null &&
          (previous.id != drama.id ||
              previous.cover != drama.cover ||
              previous.source != drama.source)) {
        // 元数据刷新后封面地址变了：旧地址的等待名额先还掉，再登记新地址。
        _waiterDrama = null;
        widget.repository.releaseCover(previous, this);
      }
      _waiterDrama = drama;
      request = widget.repository.coverFor(
        drama,
        this,
        force: force,
        manual: manual,
      );
    } catch (_) {
      request = Future<String>.error(AppFailure('海报暂不可用'));
    }
    _requestPending = true;
    // 在交给 FutureBuilder 之前先挂处理器，避免 Future 先完成时报错被判定
    // 为未处理异常；FutureBuilder 仍可正常读到同一个结果。回调按 Future
    // identity 校验：手动接管后自动请求迟到的成功/失败不覆盖手动状态。
    unawaited(
      request.then<void>(
        (_) => _onCoverSuccess(request),
        onError: (Object error) => _onCoverFailure(request, error),
      ),
    );
    return request;
  }

  void _onCoverSuccess(Future<String> request) {
    if (!mounted || !identical(_file, request)) return;
    _autoRetryTimer?.cancel();
    _autoRetryTimer = null;
    setState(() {
      _requestPending = false;
      _coverFailed = false;
      _manualTakenOver = false;
      _coverErrorCode = '';
      _coverErrorMessage = '';
      _failedPath = null;
    });
  }

  void _onCoverFailure(Future<String> request, Object error) {
    if (!mounted || !identical(_file, request)) return;
    setState(() {
      _requestPending = false;
      _recordFailure(null, error);
    });
    _afterFailure();
  }

  void _recordFailure(String? path, Object? error) {
    _coverFailed = true;
    _failedPath = path;
    _coverErrorCode = error is AppFailure ? error.code : '';
    _coverErrorMessage = error?.toString() ?? '';
  }

  /// 失败后的自动恢复排期。手动接管后一律不排：用户点了刷新，后台自动
  /// 加载就没必要再跑，手动失败停在失败态等用户再点。
  void _afterFailure() {
    if (_manualTakenOver) return;
    if (_retryOnFailure) _queueRetry();
    if (_coverErrorCode == 'cover_queue_timeout') {
      // 排队超时只是没轮到下载槽，封面本身没失败：按普通请求（非 force、
      // 不抢优先级）稍后重排，否则整屏封面里排在后面的那几张会一直停在
      // 重试图标上，只能手动点（0.9.5 恢复自动重试并修正等待计数泄漏）。
      _scheduleAutoRetry(force: false);
    } else if (_coverErrorCode != 'cover_stale' &&
        _coverErrorCode != 'cover_negative') {
      _scheduleAutoRetry();
    }
  }

  void _metadataChanged() {
    final revision = widget.repository.catalogUpdates.coverRevision(
      widget.drama.id,
    );
    if (revision == _coverRevision) return;
    _coverRevision = revision;
    // 手动接管后元数据刷新也不触发重试，用户点了刷新就以手动结果为准。
    if (_manualTakenOver) return;
    _retryOnFailure = true;
    _autoRetries = 0;
    if (_coverFailed && !_requestPending) _queueRetry();
  }

  void _queueRetry() {
    if (_retryQueued || !_retryOnFailure || _manualTakenOver) return;
    _retryQueued = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _retryQueued = false;
      if (!mounted || !_retryOnFailure || _manualTakenOver) return;
      // 请求在途时先不发，失败回调会凭 _retryOnFailure 重新排期。
      if (_requestPending) return;
      _retryOnFailure = false;
      _retry(_failedPath);
    });
    WidgetsBinding.instance.ensureVisualUpdate();
  }

  @override
  void dispose() {
    _autoRetryTimer?.cancel();
    final waiter = _waiterDrama;
    _waiterDrama = null;
    if (waiter != null) {
      widget.repository.releaseCover(waiter, this);
    } else {
      widget.repository.cancelCover(widget.drama);
    }
    widget.repository.catalogUpdates.removeListener(_metadataChanged);
    super.dispose();
  }

  Future<void> _retry(
    String? path, {
    bool force = true,
    bool manual = false,
  }) async {
    if (manual) {
      // 点击刷新即接管：先取消待执行的自动重试，后台自动加载不再跑；
      // 在途的自动请求结果迟到时按 Future identity 被忽略。
      _manualTakenOver = true;
    }
    _autoRetryTimer?.cancel();
    _autoRetryTimer = null;
    _retrying = true;
    try {
      if (path != null) {
        await ResizeImage.resizeIfNeeded(
          _decodeWidth,
          null,
          FileImage(File(path)),
        ).evict();
      }
      // 先安全地取得 Future 再更新状态：站源未返回海报时会同步抛错，
      // 若直接写进 setState 会成为未捕获异常。
      final next = _requestCover(force: force, manual: manual);
      if (!mounted) return;
      setState(() {
        // 失败态常驻：重试在途/等待期间按钮与长按原因都保留，
        // 成功回调才清掉失败态，不切回无按钮 placeholder。
        _retryOnFailure = false;
        _requestPending = true;
        _file = next;
      });
    } finally {
      _retrying = false;
    }
  }

  void _scheduleAutoRetry({bool force = true}) {
    if (_retrying ||
        _manualTakenOver ||
        _requestPending ||
        _autoRetryTimer != null ||
        _autoRetries >= _maxAutoRetries) {
      return;
    }
    final delay = Duration(
      milliseconds: 1500 * (1 << _autoRetries) + Random().nextInt(1200),
    );
    _autoRetryTimer = Timer(delay, () {
      _autoRetryTimer = null;
      if (!mounted || !_coverFailed || _manualTakenOver || _requestPending) {
        return;
      }
      _autoRetries++;
      // 失败已写入 45s 负缓存，force=false 的重试会被负缓存直接吞掉
      // 并以 cover_negative 收尾、不再排期（桃花/鲨鱼/厂长「有的封面
      // 不刷新」）。自动重试必须 force 绕过负缓存；排队超时未写负
      // 缓存，用普通请求即可，避免整屏同时 force 冲击队列。
      unawaited(_retry(_failedPath, force: force));
    });
  }

  /// 失败态常驻视图：自动重试等待/在途、手动重试在途期间都保持，
  /// 刷新按钮始终可点、长按看原因始终可用；请求在途时按钮右下加小转圈。
  Widget _failedView(String? path) {
    return Center(
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          IconButton(
            tooltip: '重试海报',
            onPressed: () => _retry(path, manual: true),
            // 长按挂在 IconButton 自身：外层 GestureDetector 的长按会被
            // tooltip 的长按手势抢走，原因弹窗出不来。
            onLongPress: _showCoverError,
            icon: Icon(
              Icons.refresh_rounded,
              color: Theme.of(context).colorScheme.onSurfaceVariant,
            ),
          ),
          if (_requestPending)
            Positioned(
              right: 2,
              bottom: 2,
              child: IgnorePointer(
                child: SizedBox(
                  width: 12,
                  height: 12,
                  child: CircularProgressIndicator(
                    strokeWidth: 2,
                    color: Theme.of(context).colorScheme.onSurfaceVariant,
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }

  void _showCoverError() {
    final message = _coverErrorMessage.trim().isEmpty
        ? '封面加载失败，未返回具体原因。'
        : _coverErrorMessage.trim();
    showDialog<void>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('封面加载失败原因'),
        content: SingleChildScrollView(child: SelectableText(message)),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialogContext),
            child: const Text('关闭'),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) => LayoutBuilder(
    builder: (context, constraints) {
      // 按实际显示宽度 × 像素比解码：手机三列格子约 112dp，
      // 固定 440px 解码是所需像素量的两倍多，首屏一墙封面
      // 同时解码就是一帧卡顿。无界约束时退回 440。
      final width = constraints.maxWidth;
      _decodeWidth = width.isFinite && width > 0
          ? (width * MediaQuery.devicePixelRatioOf(context)).round().clamp(
              160,
              720,
            )
          : 440;
      return FutureBuilder<String>(
        future: _file,
        builder: (context, snapshot) {
          if (snapshot.connectionState == ConnectionState.done &&
              snapshot.hasData &&
              !snapshot.hasError &&
              !_coverFailed) {
            return Image.file(
              File(snapshot.data!),
              fit: BoxFit.cover,
              cacheWidth: _decodeWidth,
              gaplessPlayback: true,
              excludeFromSemantics: true,
              errorBuilder: (_, error, stack) {
                _recordFailure(snapshot.data, error);
                _afterFailure();
                return _failedView(snapshot.data);
              },
            );
          }
          // 失败后重试在途/等待定时器期间保持失败态，不切回 placeholder；
          // 只有从未失败过的首轮加载才显示 placeholder。
          if (_coverFailed || snapshot.hasError) {
            return _failedView(_failedPath);
          }
          return widget.placeholder;
        },
      );
    },
  );
}

class DramaTile extends StatelessWidget {
  const DramaTile({
    super.key,
    required this.drama,
    required this.repository,
    required this.onTap,
    this.subtitle,
    this.focusNode,
    this.onFocus,
    this.actions,
    this.badge,
    this.selected,
    this.onMore,
    this.onLongPress,
  });
  final Drama drama;
  final AppRepository repository;
  final VoidCallback onTap;
  final String? subtitle;
  final FocusNode? focusNode;
  final VoidCallback? onFocus;
  final Widget? actions;
  final String? badge;
  final bool? selected;
  final VoidCallback? onMore;
  final VoidCallback? onLongPress;

  static double titleHeight(BuildContext context) =>
      MediaQuery.textScalerOf(context).scale(14) * 2.6;

  static double subtitleHeight(BuildContext context) =>
      MediaQuery.textScalerOf(context).scale(12) * 1.3;

  static double extentFor(BuildContext context, double width) {
    // 0.8.9：焦点装饰不再占用额外空间（`RemoteTarget.chrome` 为 0），
    // 格子高度 = 封面 2:3 + 间距 + 两行文字，不再预留焦点环的 8px。
    final chrome = AppLayout.isTelevision(context) ? RemoteTarget.chrome : 0.0;
    return ((width - chrome) * 1.5 +
            13 +
            titleHeight(context) +
            subtitleHeight(context) +
            chrome)
        .ceilToDouble();
  }

  /// 桌面悬停时只装饰海报：圆角裁剪 + 柔和投影 + 品牌橙细描边。
  ///
  /// 刻意不用 `AnimatedContainer.clipBehavior`：那个裁剪会连 boxShadow 一起
  /// 裁掉，投影就看不见了。改成用 `ClipRRect` 只裁海报本身。
  static Widget desktopCover(BuildContext context, bool hovered, Widget stack) {
    const radius = BorderRadius.all(Radius.circular(10));
    return AnimatedScale(
      scale: hovered ? 1.02 : 1,
      duration: const Duration(milliseconds: 140),
      curve: Curves.easeOut,
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 140),
        curve: Curves.easeOut,
        decoration: BoxDecoration(
          borderRadius: radius,
          boxShadow: hovered
              ? [
                  BoxShadow(
                    color: Colors.black.withValues(alpha: .24),
                    blurRadius: 18,
                    offset: const Offset(0, 7),
                  ),
                ]
              : null,
        ),
        foregroundDecoration: hovered
            ? BoxDecoration(
                borderRadius: radius,
                border: Border.all(
                  color: Theme.of(
                    context,
                  ).colorScheme.primary.withValues(alpha: .8),
                  width: 2,
                ),
              )
            : null,
        child: ClipRRect(
          borderRadius: radius,
          child: AspectRatio(aspectRatio: 2 / 3, child: stack),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final television = AppLayout.isTelevision(context);
    // 角标优先用调用方给的（追剧状态等），没有时用集数状态
    // （更新至X集 / 全X集），追番不用点进详情就知道更到哪。
    final effectiveBadge = (badge != null && badge!.isNotEmpty)
        ? badge!
        : drama.episodeBadge;
    final coverStack = Stack(
      fit: StackFit.expand,
      children: [
        DramaCover(drama: drama, repository: repository),
        if (effectiveBadge.isNotEmpty)
          Positioned(
            left: 6,
            right: 6,
            bottom: 6,
            child: DecoratedBox(
              decoration: BoxDecoration(
                color: Colors.black.withValues(alpha: .72),
                borderRadius: BorderRadius.circular(6),
              ),
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
                child: Text(
                  effectiveBadge,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(color: Colors.white, fontSize: 12),
                ),
              ),
            ),
          ),
        if (actions != null && selected == null)
          Positioned(top: 6, right: 6, child: actions!),
        if (selected != null)
          Positioned(
            top: 6,
            right: 6,
            child: CircleAvatar(
              radius: 16,
              backgroundColor: selected!
                  ? Theme.of(context).colorScheme.primary
                  : Colors.black.withValues(alpha: .64),
              child: Icon(
                selected! ? Icons.check_rounded : Icons.circle_outlined,
                size: 22,
                color: selected!
                    ? Theme.of(context).colorScheme.onPrimary
                    : Colors.white,
              ),
            ),
          ),
      ],
    );
    final cover = AspectRatio(aspectRatio: 2 / 3, child: coverStack);
    Widget buildContent({Widget? poster}) => Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        poster ?? cover,
        const SizedBox(height: 9),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 2),
          child: SizedBox(
            height: titleHeight(context),
            child: Text(
              drama.title,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                fontWeight: FontWeight.w700,
                height: 1.3,
                fontSize: 14,
              ),
            ),
          ),
        ),
        const SizedBox(height: 4),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 2),
          child: SizedBox(
            height: subtitleHeight(context),
            child: Text(
              subtitle ?? drama.category,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 12,
                height: 1.3,
                color: Theme.of(context).colorScheme.onSurfaceVariant,
              ),
            ),
          ),
        ),
      ],
    );
    final content = buildContent();
    if (television) {
      return CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.contextMenu): ?onMore,
        },
        child: RemoteTarget(
          focusNode: focusNode,
          onFocus: onFocus,
          onPressed: onTap,
          selected: selected ?? false,
          // 0.8.9：海报用四角标记（不画整圈边框），焦点样式完全落在
          // 卡片自身范围内，不会被网格视口裁掉。
          focusStyle: RemoteFocusStyle.corners,
          label:
              '${drama.title}${drama.episodes > 0 ? '，${drama.episodes}集' : ''}'
              '${effectiveBadge.isEmpty ? '' : '，$effectiveBadge'}',
          child: content,
        ),
      );
    }
    // 桌面版（鼠标）：悬停反馈只作用在海报本身 —— 抬升、柔和投影、细描边
    // 都限制在封面范围内，标题与分类文字始终留在干净的底色上。
    // 0.8.28 那版把 InkWell 的 hoverColor 与整圈描边铺满整格（含文字区），
    // 会压出一块浅灰圆角底板盖住标题，见 2026-11-12 用户截图。
    Widget body;
    if (!isDesktopPlatform) {
      body = InkWell(
        onTap: onTap,
        onLongPress: onLongPress ?? onMore,
        onSecondaryTap: onMore,
        borderRadius: BorderRadius.circular(14),
        child: content,
      );
    } else {
      body = DesktopHoverLift(
        builder: (context, hovered) => InkWell(
          onTap: onTap,
          onLongPress: onLongPress ?? onMore,
          onSecondaryTap: onMore,
          hoverColor: Colors.transparent,
          borderRadius: BorderRadius.circular(14),
          child: buildContent(
            poster: DramaTile.desktopCover(context, hovered, coverStack),
          ),
        ),
      );
    }
    return Semantics(
      button: true,
      selected: selected,
      label: '${drama.title}${drama.episodes > 0 ? '，${drama.episodes}集' : ''}',
      child: body,
    );
  }
}

/// 桌面版鼠标悬停状态：把 `hovered` 交给 builder，由调用方决定装饰落在哪。
///
/// 电视版走 `RemoteTarget` 的焦点环，手机上没有常驻鼠标 —— 调用方
/// （`DramaTile`）用 `isDesktopPlatform` 把这条分支整个挡掉。
class DesktopHoverLift extends StatefulWidget {
  const DesktopHoverLift({super.key, required this.builder});

  final Widget Function(BuildContext context, bool hovered) builder;

  @override
  State<DesktopHoverLift> createState() => _DesktopHoverLiftState();
}

class _DesktopHoverLiftState extends State<DesktopHoverLift> {
  bool _hovered = false;

  @override
  Widget build(BuildContext context) {
    return MouseRegion(
      onEnter: (_) => setState(() => _hovered = true),
      onExit: (_) => setState(() => _hovered = false),
      child: widget.builder(context, _hovered),
    );
  }
}

class StatusPanel extends StatelessWidget {
  const StatusPanel({
    super.key,
    required this.title,
    this.message = '',
    this.onRetry,
    this.icon = Icons.movie_filter_outlined,
    this.action = '重试',
    this.secondaryAction,
  });
  final String title;
  final String message;
  final VoidCallback? onRetry;
  final IconData icon;
  final String action;
  final Widget? secondaryAction;
  @override
  Widget build(BuildContext context) => Center(
    child: SingleChildScrollView(
      padding: const EdgeInsets.all(28),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 56, color: Theme.of(context).colorScheme.primary),
          const SizedBox(height: 20),
          Text(
            title,
            textAlign: TextAlign.center,
            style: Theme.of(context).textTheme.titleLarge,
          ),
          if (message.isNotEmpty) ...[
            const SizedBox(height: 12),
            Text(
              message,
              textAlign: TextAlign.center,
              style: TextStyle(
                color: Theme.of(context).colorScheme.onSurfaceVariant,
              ),
            ),
          ],
          if (onRetry != null) ...[
            const SizedBox(height: 24),
            FilledButton.icon(
              autofocus: AppLayout.isTelevision(context),
              onPressed: onRetry,
              icon: const Icon(Icons.refresh_rounded),
              label: Text(action),
            ),
          ],
          if (secondaryAction != null) ...[
            const SizedBox(height: 8),
            secondaryAction!,
          ],
        ],
      ),
    ),
  );
}

SliverGridDelegate dramaGridDelegate(BuildContext context, double width) {
  final columns = width < 600 ? 3 : (width / 180).floor().clamp(4, 9);
  final spacing = width < 600 ? 10.0 : 18.0;
  final tileWidth = (width - (columns - 1) * spacing) / columns;
  return SliverGridDelegateWithFixedCrossAxisCount(
    crossAxisCount: columns,
    mainAxisSpacing: 22,
    crossAxisSpacing: spacing,
    mainAxisExtent: DramaTile.extentFor(context, tileWidth),
  );
}

/// 剧集网格骨架屏。
///
/// 用途：首次加载（尤其是站源较慢时）先渲染与真实卡片同尺寸的灰块，
/// 让用户在等待网络期间看到"界面已就绪、内容马上到"，
/// 而不是一个孤零零的转圈，减少等待焦虑。
///
/// 说明：只做视觉占位，不含任何交互；数据到达后被真实列表替换。
class DramaGridSkeleton extends StatefulWidget {
  const DramaGridSkeleton({super.key, this.count = 9});

  /// 占位卡片数量。默认 9 张，恰好铺满多数手机首屏。
  final int count;

  @override
  State<DramaGridSkeleton> createState() => _DramaGridSkeletonState();
}

class _DramaGridSkeletonState extends State<DramaGridSkeleton>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 1200),
  )..repeat(reverse: true);

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final colorScheme = Theme.of(context).colorScheme;
    // 用主题色派生灰阶，深浅色模式都能看清。
    final base = colorScheme.onSurface.withValues(alpha: .06);
    final highlight = colorScheme.onSurface.withValues(alpha: .12);
    return AnimatedBuilder(
      animation: _controller,
      builder: (context, _) {
        final color = Color.lerp(base, highlight, _controller.value) ?? base;
        return LayoutBuilder(
          builder: (context, constraints) {
            final padding = constraints.maxWidth < 600 ? 16.0 : 24.0;
            final width = constraints.maxWidth - 2 * padding;
            return GridView.builder(
              padding: EdgeInsets.fromLTRB(padding, 0, padding, 16),
              physics: const NeverScrollableScrollPhysics(),
              gridDelegate: dramaGridDelegate(context, width),
              itemCount: widget.count,
              itemBuilder: (context, index) => _SkeletonTile(color: color),
            );
          },
        );
      },
    );
  }
}

class _SkeletonTile extends StatelessWidget {
  const _SkeletonTile({required this.color});

  final Color color;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          child: ClipRRect(
            borderRadius: BorderRadius.circular(10),
            child: ColoredBox(color: color, child: const SizedBox.expand()),
          ),
        ),
        const SizedBox(height: 8),
        Container(height: 12, width: double.infinity, color: color),
        const SizedBox(height: 6),
        FractionallySizedBox(
          widthFactor: .6,
          alignment: Alignment.centerLeft,
          child: Container(height: 10, color: color),
        ),
      ],
    );
  }
}

String formatPosition(double seconds) {
  final value = seconds.isFinite ? seconds.toInt().clamp(0, 999999) : 0;
  return '${value ~/ 60}:${(value % 60).toString().padLeft(2, '0')}';
}

/// 播放页的加载动效（0.8.16 第三批）。
///
/// 与 [LoadingHint] 的分工：列表 / 首屏那种"不知道在等什么"的场景需要
/// 文字说明；**播放页不需要** —— 用户已经点进来看这一集了，他在等视频
/// 这件事是明摆着的。抖音 / 红果的加载态就是画面正中一个细环在转，
/// 没有一个字。多一行「正在加载视频…」只是噪音，还会把"卡住了"这件事
/// 显得更重。
///
/// [tv] 传 true 时整体放大，10 英尺外也看得清。
class PlaybackLoading extends StatelessWidget {
  const PlaybackLoading({super.key, this.tv = false});

  /// 是否电视端（放大动效）。
  final bool tv;

  @override
  Widget build(BuildContext context) {
    final size = tv ? 64.0 : 42.0;
    // 画面上一个字都不要，但**读屏要能念出来**：无障碍标签不算文案，
    // TalkBack / 读屏用户同样需要知道"在等视频"。
    return Semantics(
      label: '正在加载视频',
      container: true,
      child: Center(
        child: SizedBox(
          width: size,
          height: size,
          child: CircularProgressIndicator(
            strokeWidth: tv ? 4.5 : 3.2,
            color: Colors.white70,
            // 淡淡的底圈：弱光环境下也能看出"这里有个环在转"，
            // 而不是一截孤零零的弧线在飘。
            backgroundColor: Colors.white12,
          ),
        ),
      ),
    );
  }
}

/// 统一的加载提示：转圈 + 一句说明「正在做什么」。
///
/// 用途：用户明确要求所有等待都要有文字说明，避免"不知道在等什么"。
/// 各页面只需传入一句中文文案即可，样式集中在这里维护，
/// 避免每个页面各写一套造成重复代码。
class LoadingHint extends StatelessWidget {
  const LoadingHint({
    super.key,
    required this.message,
    this.dark = false,
    this.compact = false,
  });

  /// 正在做什么，例如「正在加载首页内容…」。
  final String message;

  /// 是否用于深色背景（播放器、首页竖滑流），为 true 时文字用浅色。
  final bool dark;

  /// 紧凑模式：只显示一行较小的转圈+文字，适合嵌在列表/卡片内部。
  final bool compact;

  @override
  Widget build(BuildContext context) {
    final television = AppLayout.isTelevision(context);
    final color = dark
        ? Colors.white70
        : Theme.of(context).colorScheme.onSurfaceVariant;
    final indicator = SizedBox(
      width: compact ? 16 : (television ? 44 : 34),
      height: compact ? 16 : (television ? 44 : 34),
      child: CircularProgressIndicator(
        strokeWidth: compact ? 2 : 3,
        color: dark ? Colors.white70 : null,
      ),
    );
    final label = Text(
      message,
      textAlign: TextAlign.center,
      style: TextStyle(
        color: color,
        // 0.8.1：电视上提示文字放大，10 英尺外也能读。
        fontSize: compact ? 12 : (television ? 18 : 14),
      ),
    );
    if (compact) {
      return Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          indicator,
          const SizedBox(width: 10),
          Flexible(child: label),
        ],
      );
    }
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [indicator, const SizedBox(height: 18), label],
      ),
    );
  }
}

/// 圆形内嵌的紧凑加载提示（用于按钮/小区域内的等待反馈）。
class InlineLoadingHint extends StatelessWidget {
  const InlineLoadingHint({super.key, this.message});

  final String? message;

  @override
  Widget build(BuildContext context) {
    if (message == null || message!.isEmpty) {
      return const SizedBox(
        width: 18,
        height: 18,
        child: CircularProgressIndicator(strokeWidth: 2),
      );
    }
    return LoadingHint(message: message!, compact: true);
  }
}
