import 'dart:io';
import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:window_manager/window_manager.dart';

import 'core_bridge.dart';
import 'app_layout.dart';
import 'app_splash.dart';
import 'app_theme.dart';
import 'back_guard.dart';
import 'home_screen.dart';
import 'local_store.dart';
import 'playback_cache.dart';
import 'profiles_screen.dart';
import 'media_library.dart';
import 'package_smoke.dart';
import 'lan_controller.dart';
import 'tv_splash.dart';
import 'vertical_feed_screen.dart';
import 'windows_chrome.dart';
import 'windows_pip.dart';

/// 构建 widget 树时判断「是不是 Windows 桌面版」。
///
/// 刻意不用 `dart:io` 的 `Platform.isWindows`：`flutter test` 的 VM 就跑在
/// Windows 宿主上，`Platform.isWindows` 照样返回 true，会让所有不传
/// `initialTab` 的 widget 用例误落到「发现」页。`defaultTargetPlatform` 在
/// 测试里默认是 Android，才是 widget 树该用的判据。
///
/// 只有 `main()` 里真实的窗口初始化（`windowManager`）继续用
/// `Platform.isWindows` —— 那里要的确实是宿主操作系统。
bool get windowsDesktopUI =>
    !kIsWeb && defaultTargetPlatform == TargetPlatform.windows;

Future<void> main(List<String> arguments) async {
  WidgetsFlutterBinding.ensureInitialized();
  if (Platform.isAndroid) {
    await SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    SystemChrome.setSystemUIOverlayStyle(AppTheme.systemBars(Brightness.dark));
  }
  if (Platform.isWindows) {
    await windowManager.ensureInitialized();
    // 全局热键 Ctrl+Shift+P 由原生 runner 注册，这里挂上回传通道与应用内
    // Esc 兜底。必须早于 runApp，否则开屏期间按热键没人接。
    unawaited(WindowsPip.instance.initialize());
    // Windows 版改用**自绘标题栏**（`lib/windows_chrome.dart`）：原生标题栏
    // 不跟随主题，还挂着旧品牌名，与下面的界面拼成"两条割裂的顶栏"。
    //
    // `waitUntilReadyToShow` 刻意不 await —— 它要等窗口显示后的 ready 事件，
    // await 在这里会直接把启动卡死（官方示例也是浮空调用）。
    unawaited(
      windowManager.waitUntilReadyToShow(
        WindowOptions(
          size: const Size(1360, 840),
          minimumSize: const Size(980, 620),
          center: true,
          // 窗口标题只在任务栏 / 缩略图里可见，与应用内 appName 保持一致。
          title: appName,
          titleBarStyle: TitleBarStyle.hidden,
          windowButtonVisibility: false,
        ),
        () async {
          await windowManager.show();
          await windowManager.focus();
        },
      ),
    );
  }
  MediaKit.ensureInitialized();
  if (Platform.isWindows && arguments.firstOrNull == '--package-smoke') {
    await runPackageSmoke(arguments);
    return;
  }
  // 0.8.41：**先起界面，再预热开屏图**。
  //
  // 以前这里 `await precacheSplashImage(...)` 之后才 runApp，图片解码（最坏
  // 2 秒超时）整段都落在原生启动窗口上 —— 用户看到的就是"点开先黑几秒"。
  // 现在 Flutter 第一帧立刻画暖白胶片开屏（TvSplashSurface），矢量 Path
  // 在后台预热，首帧不再是空白。
  runApp(const AppBootstrap());
  unawaited(precacheSplashImage());
}

class AppBootstrap extends StatefulWidget {
  const AppBootstrap({super.key});
  @override
  State<AppBootstrap> createState() => _AppBootstrapState();
}

class _AppBootstrapState extends State<AppBootstrap>
    with WidgetsBindingObserver {
  final repository = NativeRepository();
  final navigator = GlobalKey<NavigatorState>();

  /// 首页是否已拿到第一批可播放视频（控制开屏页淡出）。
  final _feedReady = ValueNotifier<bool>(false);

  /// 应用外壳是否就绪（本地存储 + 原生核心初始化完成，或已确定失败）。
  ///
  /// 0.8.41：开屏从「初始化完成后才挂上」改成「第一帧就在」，由这个信号
  /// 决定何时淡出。之前 `store == null` 期间只画纯色底，用户看到的是
  /// "点开黑几秒，然后才出现加载动画"。
  final _shellReady = ValueNotifier<bool>(false);

  LocalStore? store;
  Object? error;
  AppDevice device = const AppDevice();

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _feedReady.dispose();
    _shellReady.dispose();
    LanController.current?.dispose();
    LanController.current = null;
    MediaLibrary.current?.dispose();
    MediaLibrary.current = null;
    store?.dispose();
    super.dispose();
  }

  @override
  void initState() {
    super.initState();
    // 新建实例从干净的窗口开始，避免上一次的 180ms 去重窗口吞掉首次返回。
    entryBackGuard.reset();
    WidgetsBinding.instance.addObserver(this);
    _initialize();
  }

  /// 系统返回（`popRoute`）。与遥控器返回键的键盘事件去重：
  /// 部分盒子一次按键会同时发出两条，不去重就会"按一次退两级"。
  @override
  Future<bool> didPopRoute() async => !entryBackGuard.claim();

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (!Platform.isIOS) return;
    final library = MediaLibrary.current;
    if (state == AppLifecycleState.paused ||
        state == AppLifecycleState.detached) {
      if (library != null) {
        library.suspended = true;
        unawaited(library.cancel());
      }
      unawaited(
        NativeRepository(
          background: true,
        ).controlDownloads('pauseAll').catchError((Object _) {}),
      );
    } else if (state == AppLifecycleState.resumed) {
      if (library != null) library.suspended = false;
    }
  }

  Future<void> _initialize() async {
    setState(() {
      error = null;
    });
    try {
      // 三路互不依赖，并行等：串行 await 时开屏时长是三者之和，
      // 并行后只取决于最慢的一路（通常是原生核心初始化）。
      final (preferences, detected, _) = await (
        SharedPreferences.getInstance(),
        AppDevice.detect(),
        repository.initialize(),
      ).wait;
      device = detected;
      if (mounted) {
        setState(() {
          store = LocalStore(preferences);
          repository.access = store;
          MediaLibrary.attach(repository, store!);
          // 0.8.12：把用户设置的预缓存上限推给原生侧。
          // 原生不持久化这个值（设置是 Dart 侧的事），启动时对齐一次即可。
          unawaited(
            repository
                .setMediaCacheLimit(store!.playbackCachePreferences.limitMB << 20)
                .catchError((Object _) => const PlaybackCacheUsage()),
          );
          LanController.current?.dispose();
          final link = LanController(
            repository,
            store!,
            kind: device.television
                ? 'tv'
                : windowsDesktopUI
                ? 'computer'
                : 'phone',
          );
          LanController.current = link;
          link.openPlayback = (request) async {
            final epoch = request.profileEpoch;
            if (request.cancelled ||
                !mounted ||
                store!.locked ||
                !link.receiving ||
                store!.profileEpoch != epoch ||
                !store!.allowsSource(request.detail.drama.source)) {
              throw StateError('当前用户不能接收播放');
            }
            await link.playbackHost?.stop();
            if (request.cancelled ||
                !mounted ||
                store!.locked ||
                store!.profileEpoch != epoch ||
                !link.receiving) {
              throw StateError('播放接收已取消');
            }
            final navigation = navigator.currentState;
            if (navigation == null) throw StateError('接收设备界面尚未就绪');
            unawaited(
              navigation.pushAndRemoveUntil<void>(
                MaterialPageRoute<void>(
                  // 0.6.4：局域网推送接收播放改用**新播放器**（竖滑播放器）。
                  //
                  // 迁移原因：老播放器 `player_screen.dart` 即将删除（XF-0003），
                  // 它最后的独有能力就是这条接收链路。
                  // 用 `singleDrama` 走"单剧模式"：上滑下一集、下滑上一集，
                  // 到边界只提示，与老播放器"这是一部剧"的语义一致；
                  // `initialEpisodeIndex` / `initialPosition` 承接发送端的续播点。
                  builder: (_) => VerticalFeedScreen(
                    repository: repository,
                    store: store!,
                    singleDrama: request.detail.drama,
                    initialEpisodeIndex: request.index,
                    initialPosition: request.position,
                    handoff: request,
                  ),
                ),
                (route) => route.isFirst,
              ),
            );
          };
        });
      }
    } catch (failure) {
      if (mounted) {
        setState(() {
          error = failure;
        });
      }
    } finally {
      // 成功或失败都要放行：失败时开屏淡出，露出「初始化失败 + 重新打开」。
      _shellReady.value = true;
    }
  }

  @override
  Widget build(BuildContext context) => DuanjuApp(
    repository: repository,
    store: store,
    bootstrapError: error?.toString(),
    onRetry: _initialize,
    television: device.television,
    version: device.version,
    navigatorKey: navigator,
    feedReady: _feedReady,
    shellReady: _shellReady,
  );
}

class DuanjuApp extends StatelessWidget {
  const DuanjuApp({
    super.key,
    required this.repository,
    this.store,
    this.bootstrapError,
    this.onRetry,
    this.television = false,
    this.version = appVersion,
    this.navigatorKey,
    this.feedPlayerFactory,
    this.feedReady,
    this.shellReady,
    this.initialTab,
  });
  final AppRepository repository;
  final LocalStore? store;
  final String? bootstrapError;
  final VoidCallback? onRetry;
  final bool television;
  final String version;
  final GlobalKey<NavigatorState>? navigatorKey;

  /// 测试用：注入首页假播放器。
  final Player Function()? feedPlayerFactory;

  /// 测试/深链用：直接打开指定主标签；正常启动为空，仍从首页进入。
  final int? initialTab;

  /// 首页是否已就绪（控制开屏页）。为空时不开开屏页（如测试）。
  final ValueNotifier<bool>? feedReady;

  /// 应用外壳是否就绪（本地存储 / 原生核心初始化完成）。
  ///
  /// 0.8.41：有它就说明开屏要在**第一帧**就挂上，等这个信号为真才淡出；
  /// 为空时退回旧行为（只有 [feedReady] 可用时按固定时长播放）。
  final ValueNotifier<bool>? shellReady;

  @override
  Widget build(BuildContext context) => _StoreSettingsBuilder(
    store: store,
    builder: (_) => _application(),
  );

  Widget _application() => MaterialApp(
    navigatorKey: navigatorKey,
    title: appName,
    debugShowCheckedModeBanner: false,
    locale: const Locale('zh', 'CN'),
    supportedLocales: const [Locale('zh', 'CN')],
    localizationsDelegates: GlobalMaterialLocalizations.delegates,
    theme: AppTheme.light,
    darkTheme: AppTheme.dark,
    themeMode: AppTheme.mode(store?.themeMode ?? 'system'),
    builder: (context, child) {
      final mode = store?.displayMode ?? 'auto';
      final tv = mode == 'television' || mode == 'auto' && television;
      final theme = Theme.of(context);
      // Windows 桌面版在应用最外层再套一条自绘标题栏；其它平台原样返回。
      return WindowsDesktopFrame(
        child: AnnotatedRegion<SystemUiOverlayStyle>(
          value: AppTheme.systemBars(theme.brightness),
          child: ColoredBox(
            color: theme.scaffoldBackgroundColor,
            child: AppLayout(
              television: tv,
              version: version,
              child: Theme(
                data: tv ? televisionTheme(theme) : theme,
                child: Shortcuts(
                  shortcuts: const {
                    SingleActivator(
                      LogicalKeyboardKey.select,
                      includeRepeats: false,
                    ): ActivateIntent(),
                    SingleActivator(
                      LogicalKeyboardKey.gameButtonA,
                      includeRepeats: false,
                    ): ActivateIntent(),
                  },
                  child: CallbackShortcuts(
                    bindings: {
                      const SingleActivator(LogicalKeyboardKey.goBack): () {
                        if (!entryBackGuard.claim()) return;
                        navigatorKey?.currentState?.maybePop();
                      },
                    },
                    // 0.9.4：恢复电视过扫描安全边距（0.8.6 移除后 TV 侧栏首项、
                    // 播放页底部控件与进度条两端都贴到屏幕边缘，部分电视/投影仪
                    // 3%~5% 的过扫描会把它们裁掉）。
                    child: FocusTraversalGroup(
                      child: Padding(
                        padding: tv ? AppLayout.overscan : EdgeInsets.zero,
                        child: child!,
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
    },
    home: _homeShell(),
  );

  /// 应用根页面 + 开屏。
  ///
  /// 0.8.41：开屏改成**从第一帧就挂上**，而不是等初始化完成后再套一层。
  /// 冷启动序列变成「原生白色窗口 → 白底图标开屏（图标 + 加载条 + 正在准备片库）
  /// → 首页」，中间不再有一段纯黑；开屏动画全程只启动一次，不会重播。
  ///
  /// 判断依据：
  /// - 有 [shellReady]（正式启动）：等它置位（初始化成功或失败）再淡出；
  /// - 只有 [feedReady]（旧调用 / 测试）：沿用固定时长播放；
  /// - 都没有：直接返回内容，不显示开屏。
  Widget _homeShell() {
    final shell = _shellContent();
    final ready = shellReady ?? feedReady;
    if (ready == null) return shell;
    return AppSplash(
      ready: ready,
      // shellReady 一路等到初始化结束（本地库 + 原生核心就绪），
      // feedReady 那条老路径不等，保持 0.8.36 的固定时长行为。
      waitForReady: shellReady != null,
      minimumDuration: const Duration(milliseconds: 1100),
      // 兜底：初始化卡死时也不能永远停在开屏上。
      timeout: const Duration(seconds: 20),
      child: shell,
    );
  }

  Widget _shellContent() {
    final current = store;
    if (current != null) {
      if (current.locked) return ProfilesScreen(store: current, locked: true);
      return HomeScreen(
        key: ValueKey('profile-${current.profile.id}-${current.profileEpoch}'),
        repository: repository,
        store: current,
        // Windows 桌面落地页直接是「发现」（剧库海报墙），不进
        // 手机端那套上来就自动播的竖滑流。测试显式传 initialTab
        // 时以测试为准；判据用 windowsDesktopUI（测试环境恒为
        // false），现有断言不受影响。
        initialTab: initialTab ?? (windowsDesktopUI ? 1 : null),
        feedPlayerFactory: feedPlayerFactory,
        onFeedReady: feedReady == null ? null : () => feedReady!.value = true,
      );
    }
    if (bootstrapError == null) return const _BootstrapBackdrop();
    return Scaffold(
      body: Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                '初始化失败',
                textAlign: TextAlign.center,
                style: const TextStyle(fontSize: 18),
              ),
              const SizedBox(height: 12),
              Text(
                bootstrapError!,
                textAlign: TextAlign.center,
                style: const TextStyle(fontSize: 13, color: Colors.grey),
              ),
              const SizedBox(height: 24),
              FilledButton(
                onPressed: onRetry,
                child: const Text('重新打开'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// 只在外壳相关设置变化时重建 `MaterialApp`（0.9.3）。
///
/// 原来这里直接 `AnimatedBuilder(animation: store)`：`LocalStore` 任何一次
/// `notifyListeners()`（收藏、观看进度、追剧状态、站源状态……）都会把整个
/// `MaterialApp` 连同 `home` 整棵树重建一遍。播放时每 5 秒保存一次进度就
/// 触发一次全应用重建，是「播放中发卡」「打开 App 不流畅」的直接原因之一。
///
/// 外壳真正依赖的只有：主题、界面模式、锁定态、当前用户与用户档代数
/// （后两者决定 `HomeScreen` 的 key，切换用户必须重建）。其余通知一律跳过。
class _StoreSettingsBuilder extends StatefulWidget {
  const _StoreSettingsBuilder({required this.store, required this.builder});
  final LocalStore? store;
  final WidgetBuilder builder;

  @override
  State<_StoreSettingsBuilder> createState() => _StoreSettingsBuilderState();
}

class _StoreSettingsBuilderState extends State<_StoreSettingsBuilder> {
  String _signature = '';

  @override
  void initState() {
    super.initState();
    widget.store?.addListener(_changed);
    _signature = _current();
  }

  @override
  void didUpdateWidget(covariant _StoreSettingsBuilder oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.store != widget.store) {
      oldWidget.store?.removeListener(_changed);
      widget.store?.addListener(_changed);
      _signature = _current();
    }
  }

  @override
  void dispose() {
    widget.store?.removeListener(_changed);
    super.dispose();
  }

  String _current() {
    final store = widget.store;
    if (store == null) return '';
    return [
      store.themeMode,
      store.displayMode,
      store.locked ? '1' : '0',
      store.profile.id,
      store.profileEpoch.toString(),
    ].join('|');
  }

  void _changed() {
    if (!mounted) return;
    final next = _current();
    if (next == _signature) return;
    _signature = next;
    setState(() {});
  }

  @override
  Widget build(BuildContext context) => widget.builder(context);
}

/// 原生核心初始化期间垫在最底层的一块底色（0.8.38，0.8.41 起被开屏盖住）。
///
/// 这里**只画一层纯色**，不放 logo / icon / 转圈。
///
/// 0.8.37 曾在这一层放了一张带橙色光晕的 logo 方图，结果冷启动会连着看到
/// 两个"开屏"：先是这张静态 logo，然后才是 [AppSplash] 的品牌开屏动画——
/// 用户直接开骂"为什么开屏动画有两个，把这图标删了，直接用第二段动画不行吗"。
///
/// 0.8.41 起开屏从第一帧就挂在它上面，所以用户根本看不到这一层；保留它是
/// 为了开屏淡出的那 320ms 里不露出未绘制的黑。
///
/// 0.8.41：开屏换成白底后，这一层必须跟着变白 —— 它要与
/// Android `splash_background`、`splashCanvas` 三处同色，否则淡出时会闪一下。
class _BootstrapBackdrop extends StatelessWidget {
  const _BootstrapBackdrop();

  @override
  Widget build(BuildContext context) => const ColoredBox(color: splashCanvas);
}
