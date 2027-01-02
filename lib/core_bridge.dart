import 'dart:async';
import 'dart:convert';
import 'dart:ffi';
import 'dart:io';
import 'dart:isolate';

import 'package:ffi/ffi.dart';
import 'package:flutter/foundation.dart' show debugPrint;
import 'package:path/path.dart' as path;
import 'package:path_provider/path_provider.dart';

import 'models.dart';
import 'playback_cache.dart';
import 'danmaku_models.dart';
import 'background_downloads.dart';
import 'local_store.dart';
import 'app_build.dart';
import 'source_status.dart';
import 'ranking_models.dart';
import 'cover_decoder.dart';
import 'catalog_updates.dart';
import 'download_collections.dart';
import 'resource_settings.dart';
import 'signing_config.dart';

typedef _NativeRequest = Pointer<Utf8> Function(Pointer<Utf8>);
typedef _DartRequest = Pointer<Utf8> Function(Pointer<Utf8>);
typedef _NativeFree = Void Function(Pointer<Utf8>);
typedef _DartFree = void Function(Pointer<Utf8>);

String _nativeRequest(String body) {
  final DynamicLibrary library;
  if (Platform.isAndroid) {
    library = DynamicLibrary.open('libduanju_core.so');
  } else if (Platform.isWindows) {
    library = DynamicLibrary.open(
      path.join(path.dirname(Platform.resolvedExecutable), 'duanju_core.dll'),
    );
  } else if (Platform.isIOS) {
    library = DynamicLibrary.process();
  } else {
    throw UnsupportedError('当前首版支持 Android 手机和 Windows 电脑');
  }
  final request = library.lookupFunction<_NativeRequest, _DartRequest>(
    'DuanjuRequest',
  );
  final free = library.lookupFunction<_NativeFree, _DartFree>('DuanjuFree');
  final input = body.toNativeUtf8();
  Pointer<Utf8> output = nullptr;
  try {
    output = request(input);
    if (output == nullptr) {
      throw StateError('本地核心没有返回结果');
    }
    return output.toDartString();
  } finally {
    malloc.free(input);
    if (output != nullptr) {
      free(output);
    }
  }
}

class AppFailure implements Exception {
  AppFailure(this.message, {this.code = ''});
  final String message;
  final String code;
  @override
  String toString() => message;
}

/// 详情缓存条目：记录内容与写入时间，用于判断是否过期。
///
/// 同时保留原始 JSON（`raw`），以便落盘到本地持久化缓存，
/// 下次冷启动也能直接命中，不必重新抓取整页 HTML。
class _DetailCacheEntry {
  _DetailCacheEntry(this.detail, {this.raw}) : storedAt = DateTime.now();

  /// 从本地磁盘缓存恢复（raw 为当时保存的原始响应体）。
  _DetailCacheEntry.fromDisk(this.detail, DateTime storedTime, this.raw)
    : storedAt = storedTime;

  final DramaDetail detail;
  final DateTime storedAt;
  final Map<String, dynamic>? raw;

  Map<String, dynamic> toDiskJson() => {
    'storedAt': storedAt.millisecondsSinceEpoch,
    'raw': raw ?? const <String, dynamic>{},
  };
}

/// 「清除该站源本机数据」的结果（0.8.36）。
///
/// 数字只用于给用户的反馈文案，不参与业务判断：清完就重新拉目录，
/// 即使某项为 0 也不代表失败。
class SourceLocalDataClearResult {
  const SourceLocalDataClearResult({
    required this.source,
    this.catalogKeys = 0,
    this.categoryKeys = 0,
    this.snapshot = false,
    this.mediaFiles = 0,
    this.mediaBytes = 0,
    this.coverFiles = 0,
    this.coverBytes = 0,
    this.sourceJobs = 0,
    this.detailKeys = 0,
  });

  factory SourceLocalDataClearResult.fromJson(Map<String, dynamic> json) =>
      SourceLocalDataClearResult(
        source: json['source'] as String? ?? '',
        catalogKeys: intValue(json['catalogKeys']),
        categoryKeys: intValue(json['categoryKeys']),
        snapshot: json['snapshot'] as bool? ?? false,
        mediaFiles: intValue(json['mediaFiles']),
        mediaBytes: intValue(json['mediaBytes']),
        coverFiles: intValue(json['coverFiles']),
        coverBytes: intValue(json['coverBytes']),
        sourceJobs: intValue(json['sourceJobs']),
      );

  final String source;
  final int catalogKeys;
  final int categoryKeys;
  final bool snapshot;
  final int mediaFiles;
  final int mediaBytes;
  final int coverFiles;
  final int coverBytes;
  final int sourceJobs;
  final int detailKeys;

  String get summary {
    final parts = <String>[
      '剧库 $catalogKeys 项',
      '详情 $detailKeys 项',
      '预缓存 $mediaFiles 个文件',
      '封面 $coverFiles 张',
    ];
    if (sourceJobs > 0) parts.add('任务记录 $sourceJobs 项');
    if (snapshot) parts.add('远端快照标记');
    return parts.join(' · ');
  }
}

abstract class AppRepository {
  Future<Map<String, dynamic>> lan(
    String command,
    Map<String, dynamic> payload,
  ) async => throw AppFailure('当前环境不支持设备互联');
  Future<PlaybackPlan?> prepareHandoff(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) => preload(drama, episode, quality: quality);
  Future<void> cancelHandoff() async {}
  Future<ResourceSettings> resourceSettings() async => const ResourceSettings();
  Future<ResourceSettings> saveResourceSettings(
    ResourceSettings settings,
  ) async => throw AppFailure('当前环境不支持资源设置');
  final catalogUpdates = CatalogUpdates();
  Future<void> cancelPreload() async {}

  /// 弹幕（0.8.11）：按播放会话 + 时间窗拉取，只有红果支持。
  ///
  /// [PlaybackPlan.danmakuId] 为空表示本集没有弹幕，调用方应该先看
  /// [PlaybackPlan.supportsDanmaku]，不要拿异常当"不支持"来判断。
  Future<DanmakuPage> danmaku(
    PlaybackPlan plan, {
    required int startMs,
    required int durationMs,
  }) async => throw AppFailure('当前环境不支持弹幕');
  Future<void> cancelDanmaku() async {}
  Future<PlaybackPlan?> preload(
    Drama drama,
    Episode episode, {
    int quality = 0,
    bool online = false,
  }) async => null;

  /// 预缓存（0.8.12）：把这一集的**全部分片**落到磁盘。
  ///
  /// 与 [preload] 的分工：`preload` 只解析地址、预热开头几 MB 到内存，
  /// 切集就没了；`precache` 写磁盘、跨会话复用，切过去整集都不用等。
  ///
  /// [session] / [entry] 传上一集 `preload` 拿到的会话与播放地址，
  /// 可以省掉一次重复解析；会话失效时原生侧会自己重新解析。
  /// 返回本次实际写入的字节数（已缓存过的分片会跳过）。
  Future<int> precache(
    Drama drama,
    Episode episode, {
    int quality = 0,
    String session = '',
    String entry = '',
    int budget = 0,
  }) async => 0;
  Future<void> cancelPrecache() async {}

  /// 磁盘缓存用量（预缓存占用 / 条目数 / 上限）。
  Future<PlaybackCacheUsage> mediaCacheUsage() async =>
      const PlaybackCacheUsage();

  /// 清空预缓存。
  Future<PlaybackCacheUsage> clearMediaCache() async =>
      const PlaybackCacheUsage();

  /// 调整预缓存容量上限（字节）。
  Future<PlaybackCacheUsage> setMediaCacheLimit(int bytes) async =>
      const PlaybackCacheUsage();

  /// 清除某一个站源的本机数据：剧库 + 详情 + 预缓存 + 封面。
  ///
  /// 不碰已下载视频、历史、收藏与播放进度。不支持的环境返回零值，
  /// 由调用方决定是否提示"当前环境不支持"。
  Future<SourceLocalDataClearResult> clearSourceLocalData(String source) async =>
      SourceLocalDataClearResult(source: source);

  Future<void> cancelCatalog() async {}
  Future<void> cancelSuggestions() async {}
  Future<void> cancelRecommendations() async {}

  /// 剧集快照（0.8.19）：拉仓库 `catalog` 分支的加密剧库给本地打底。
  ///
  /// 每台设备各自按 2 小时去各站源抓目录太浪费，冷启动还得等一轮；
  /// 改成 CI 统一生成一份快照、客户端优先吃它，现场抓取只做兜底。
  ///
  /// [sources] 是用户当前启用的站源 —— 整份快照十几个站源约 42MB，
  /// 只开红果的用户只需要其中 4.4MB，不传就会把全部站源都下下来。
  ///
  /// [parts] 是用户在分片选择框里勾选的分片（`source/partId`），
  /// 透传给原生的 `catalogParts`；**空表示全部**，所以调用方绝不能
  /// 把"一片都没选"传成空列表 —— 那会被原生理解成全量同步。
  ///
  /// 返回 `true` 表示这次真的灌进了新数据，调用方可以据此刷新首页。
  /// 失败时**不要**当成错误 —— 快照只是加速，抓取链路照旧。
  Future<CatalogSnapshotSyncResult> syncCatalogSnapshot({
    List<String> sources = const [],
    bool force = false,
    List<String> parts = const [],
  }) async => const CatalogSnapshotSyncResult();

  /// 读远端剧集快照的索引摘要（0.8.20）。
  ///
  /// 只拉 `index.json`（几 KB），不下载任何站源文件 —— 站源管理页每次打开
  /// 都会读一次，用来显示"远端站源数据同步时间"。不支持的环境返回 null。
  Future<CatalogSnapshotInfo?> catalogSnapshotInfo() async => null;
  Future<CatalogSnapshotProgress> catalogSnapshotProgress() async =>
      const CatalogSnapshotProgress();

  /// 首页视频流专用的目录读取。
  ///
  /// 与「发现」页的 `catalog` 使用彼此独立的读取通道，
  /// 避免两边互相取消对方的请求。
  Future<CatalogPage> feedCatalog(
    String source, {
    int page = 1,
    bool force = false,
  }) => catalog(source, page: page, force: force);
  Future<void> cancelFeedCatalog() async {}
  Future<Drama?> supplementMetadata(Drama drama) async => null;
  Future<CatalogPage> recommendations(
    String genre, {
    bool more = false,
    bool force = false,
  }) async => throw AppFailure('当前环境不支持红果推荐');
  Future<List<RankingBoard>> rankingBoards() async => const [];
  Future<RankingPage> rankings(
    String board, {
    int page = 1,
    bool force = false,
  }) async => throw AppFailure('当前环境不支持榜单');
  Future<List<CatalogCategory>> categories(
    String source, {
    bool force = false,
  }) async => const [CatalogCategory.all];
  bool get supportsSourceManagement => false;

  /// 红果取源签名：手动检查更新。默认实现返回不支持，只有原生仓库覆盖。
  Future<String?> refreshHongguoSigning() async => '当前环境不支持';

  /// 红果取源签名：当前生效档摘要。
  Future<Map<String, dynamic>> hongguoSigningStatus() async => const {};

  Future<SourceStatus> sourceStatus(String source) async =>
      SourceStatus.fromJson({'source': source});
  Future<SourceStatus> startSourceJob(
    String source,
    String operation, {
    Drama? drama,
  }) async => throw AppFailure('当前环境不支持站源管理');
  Future<SourceStatus> cancelSourceJob(String source) async =>
      throw AppFailure('当前环境不支持站源管理');
  Future<List<String>> suggestions(String query) async => const [];
  Future<Map<String, dynamic>> storage() async => {};
  Future<String> downloadDirectory() async =>
      (await storage())['directory'] as String? ?? '';
  Future<void> moveDownloads(String directory) async =>
      throw AppFailure('当前环境不支持迁移');
  Future<int> workLease(String id, String command) async => 0;
  bool get supportsDownloads => false;
  Future<List<DownloadJob>> downloads() async => [];
  Future<int> enqueueDownloads(
    DramaDetail detail,
    List<Episode> episodes, {
    int quality = 0,
  }) async => throw AppFailure('当前环境不支持下载');
  Future<void> controlDownloads(String command, {String id = ''}) async {}
  Future<DownloadBatchResult> controlDownloadBatch(
    String command,
    List<String> ids, {
    Map<String, String> expectedVersions = const {},
  }) async {
    if (expectedVersions.isNotEmpty) throw AppFailure('当前环境不支持校验后清理原分集');
    final completed = <String>[], failures = <String, String>{};
    for (final id in ids.toSet()) {
      try {
        await controlDownloads(command, id: id);
        completed.add(id);
      } catch (error) {
        failures[id] = error.toString();
      }
    }
    return DownloadBatchResult(completed: completed, failures: failures);
  }

  Future<int> updateDownloadCollection(
    DramaDetail detail,
    List<Episode> episodes, {
    int quality = 0,
  }) => enqueueDownloads(detail, episodes, quality: quality);
  Future<PlaybackPlan?> localPlayback(Drama drama, Episode episode) async =>
      null;

  /// 0.8.47：HLS 分片已由 Dart 侧重封装成 `media.mp4` 后，通知原生替换记录
  /// 并清理分片。默认实现不支持（测试夹具 / 本地假仓库无需实现）。
  Future<DownloadJob?> finalizeDownload(
    String id,
    String expectedVersion, {
    bool leaseHeld = false,
  }) async => null;
  Future<PlaybackPlan> resolveOnline(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) => resolve(drama, episode, quality: quality);

  /// 0.8.30：播放**失败重试**专用，绕开进程内的片源缓存重新取一次。
  ///
  /// 普通 [resolve] 命中本页计划缓存 / 预载 / native 短缓存时会原样返回同一份
  /// 播放地址。如果那一份地址恰好坏了，页面内怎么点重试都拿不回新地址，
  /// 只有重启 App 清掉进程内缓存才恢复 —— 红果「看一会儿突然一集不能播、
  /// 重启就好」最贴合的解释。默认实现退回 [resolve]：本地文件与测试夹具
  /// 没有这层缓存，行为保持不变；只有 [NativeRepository] 需要 override。
  Future<PlaybackPlan> resolveFresh(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) => resolve(drama, episode, quality: quality);
  Future<void> initialize();
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  });

  /// 搜索（0.9.5）：[searchMode] 为 'remote'（远程优先，分片大站源远程
  /// 失败时降级本地索引并提示）或 'local'（仅本地缓存，不联网）。
  /// 默认实现退回 [catalog]，不关心搜索方式的假仓库照常工作。
  Future<CatalogPage> search(
    String source, {
    required String query,
    int page = 1,
    String category = '',
    String sort = '',
    String searchMode = '',
    bool force = false,
    bool television = false,
  }) => catalog(
    source,
    page: page,
    query: query,
    category: category,
    sort: sort,
    force: force,
  );
  Future<CatalogPage> cached(
    String source, {
    String category = '',
    String sort = '',
    int page = 1,
  });
  Future<StageData> stage(String source) async => const StageData();
  Future<String> cover(Drama drama, {bool force = false});

  /// 带 owner 的封面请求（0.9.5）：同一个组件对同一张封面的自动重试只占一个
  /// 等待名额，销毁时按 owner 精确释放。以前的计数按 `cover()` 调用次数累加、
  /// 只在 dispose 减一次，重试越多计数越大，既取消不掉已离屏的排队请求，
  /// 又可能误扣别的组件导致封面被当成离屏取消（显示成一直不加载）。
  /// `manual` 表示用户点了封面刷新按钮接管：手动请求不并入自动重试的
  /// 在途请求，单独发给 native 走手动预算（见 NativeRepository 覆盖）。
  Future<String> coverFor(
    Drama drama,
    Object owner, {
    bool force = false,
    bool manual = false,
  }) => cover(drama, force: force);
  void releaseCover(Drama drama, Object owner) => cancelCover(drama);
  void invalidateCovers({Set<String> keepSources = const {}}) {}
  void cancelCover(Drama drama) {}
  Future<DramaDetail> detail(Drama drama);

  /// 详情页点刷新：绕过详情缓存真问站源。默认实现退回 detail，
  /// NativeRepository 覆盖为带 force 的请求。
  Future<DramaDetail> detailForce(Drama drama) => detail(drama);
  Future<PlaybackPlan> resolve(Drama drama, Episode episode, {int quality = 0});
  Future<PlaybackPlan> fallback(PlaybackPlan current);
  Future<void> cancelPlayback();
  Future<void> release(String session);
}

class _CoverQueueEntry {
  _CoverQueueEntry(this.generation, this.key, {this.priority = false});
  final int generation;
  final String key;
  final bool priority;
  bool cancelled = false;
  final completer = Completer<void>();
}

class NativeRepository extends AppRepository {
  static final _coverDecoder = CoverDecoder();
  NativeRepository({this.background = false});
  final bool background;
  LocalStore? access;
  final _readOwner = DateTime.now().microsecondsSinceEpoch.toString();
  int _readSequence = 0;
  final _activeReads = <String, int>{};

  /// 封面请求的并发闸门（0.9.3）。
  ///
  /// 首屏海报墙一次会挂出十几二十张封面，每张都走 `Isolate.run` + 原生单锁：
  /// 全放出去会把原生请求队列塞满，目录 / 分类 / 播放取流全排在后面，表现
  /// 就是「打开 App 很卡、封面一张张慢慢冒」。这里在 Dart 侧限到 8 路并发，
  /// 并合并同一部剧的在途请求，其余排队但不会丢。
  // 0.9.4：原先 4 路并发会把慢图排到十几秒之后，与原生层 12 个下载槽
  // 配合放宽到 8 路，排队超时从 25s 放宽到 45s，缩短整屏封面的收敛时间。
  static const _coverConcurrency = 8;
  static const _coverQueueTimeout = Duration(seconds: 45);
  static const _coverPathCacheLimitPerSource = 800;
  int _coverActive = 0;
  int _coverGeneration = 0;
  final _coverQueue = <_CoverQueueEntry>[];
  final _coverInFlight = <String, Future<String>>{};
  final _coverWaiters = <String, int>{};
  final _coverOwners = <String, Set<Object>>{};
  final _coverPaths = <String, Map<String, String>>{};

  String _coverKey(Drama drama) =>
      '${access?.profileEpoch}|${drama.source}|${drama.id}|${drama.cover}';

  @override
  void invalidateCovers({Set<String> keepSources = const {}}) {
    _coverGeneration++;
    final queued = List<_CoverQueueEntry>.of(_coverQueue);
    _coverQueue.clear();
    for (final entry in queued) {
      if (!entry.completer.isCompleted) {
        entry.completer.completeError(
          AppFailure('海报请求已取消', code: 'cover_stale'),
        );
      }
    }
    unawaited(
      _call({
        'action': 'cancelCovers',
        'catalogSources': keepSources.toList(),
      }).catchError((Object _) => <String, dynamic>{}),
    );
  }

  @override
  void cancelCover(Drama drama) {
    final key = _coverKey(drama);
    final waiters = (_coverWaiters[key] ?? 1) - 1;
    if (waiters > 0) {
      _coverWaiters[key] = waiters;
      return;
    }
    _coverWaiters.remove(key);
    _cancelQueuedCover(key);
  }

  @override
  Future<String> coverFor(
    Drama drama,
    Object owner, {
    bool force = false,
    bool manual = false,
  }) {
    final key = _coverKey(drama);
    final owners = _coverOwners.putIfAbsent(key, () => <Object>{});
    if (owners.add(owner)) {
      _coverWaiters[key] = (_coverWaiters[key] ?? 0) + 1;
    }
    return _coverShared(drama, key, force: force, manual: manual);
  }

  @override
  void releaseCover(Drama drama, Object owner) {
    final key = _coverKey(drama);
    final owners = _coverOwners[key];
    if (owners == null || !owners.remove(owner)) return;
    if (owners.isEmpty) _coverOwners.remove(key);
    final waiters = (_coverWaiters[key] ?? 1) - 1;
    if (waiters > 0) {
      _coverWaiters[key] = waiters;
      return;
    }
    _coverWaiters.remove(key);
    _cancelQueuedCover(key);
  }

  void _cancelQueuedCover(String key) {
    for (final entry in _coverQueue.where((e) => e.key == key)) {
      entry.cancelled = true;
      if (!entry.completer.isCompleted) {
        entry.completer.completeError(
          AppFailure('海报请求已取消', code: 'cover_stale'),
        );
      }
    }
    _coverQueue.removeWhere((e) => e.key == key);
  }

  Future<void> _acquireCoverSlot(int generation, String key, {bool priority = false}) {
    if (generation != _coverGeneration) {
      return Future<void>.error(
        AppFailure('海报请求已取消', code: 'cover_stale'),
      );
    }
    if (_coverActive < _coverConcurrency && _coverQueue.isEmpty) {
      _coverActive++;
      return Future<void>.value();
    }
    final entry = _CoverQueueEntry(generation, key, priority: priority);
    _coverQueue.add(entry);
    return entry.completer.future.timeout(
      _coverQueueTimeout,
      onTimeout: () {
        _coverQueue.remove(entry);
        throw AppFailure('海报正在加载，请稍后重试', code: 'cover_queue_timeout');
      },
    );
  }

  void _releaseCoverSlot() {
    while (_coverQueue.isNotEmpty) {
      // 手动/force（可见区重试）优先，其余 FIFO 防滚动插队饿死。
      var index = _coverQueue.indexWhere((e) => e.priority && !e.cancelled);
      if (index < 0) index = 0;
      final next = _coverQueue.removeAt(index);
      if (next.cancelled) continue;
      if (next.completer.isCompleted) continue;
      if (next.generation != _coverGeneration) {
        next.completer.completeError(
          AppFailure('海报请求已取消', code: 'cover_stale'),
        );
        continue;
      }
      next.completer.complete();
      return;
    }
    _coverActive--;
  }

  String? _rememberedCoverPath(String source, String key) {
    final paths = _coverPaths[source];
    final path = paths?.remove(key);
    if (paths == null || path == null) return null;
    try {
      final file = File(path);
      if (file.existsSync() && file.lengthSync() > 0) {
        paths[key] = path;
        return path;
      }
    } on FileSystemException {
      return null;
    }
    return null;
  }

  void _rememberCoverPath(String source, String key, String path) {
    final paths = _coverPaths.putIfAbsent(source, () => <String, String>{});
    paths.remove(key);
    paths[key] = path;
    while (paths.length > _coverPathCacheLimitPerSource) {
      paths.remove(paths.keys.first);
    }
  }

  /// 详情（分集列表）内存缓存。
  /// 详情抓取 + 解析是首页与播放页的主要耗时点，缓存后重复进入可秒开。
  final _detailCache = <String, _DetailCacheEntry>{};

  /// 详情缓存有效期（内存）。
  /// 只要还在有效期内就直接命中内存，不发任何请求。
  static const _detailCacheTtl = Duration(minutes: 10);

  /// 详情**磁盘**缓存有效期（跨启动）。
  /// 用户要求「不让每次打开都重新等加载」：冷启动后首次进入同一部剧
  /// 也能先用磁盘里的旧数据秒开，再后台静默刷新。
  static const _detailDiskTtl = Duration(hours: 6);

  /// 森林详情里的播放地址是日期式轮换域名，磁盘缓存缩到 1 小时，
  /// 避免拿过期地址播放失败。目录页缓存则在原生层有界保留 6 小时
  /// （每桶/总量上限 + LRU），筛选仍走在线接口。
  static Duration _detailDiskTtlFor(String source) =>
      const {'senlin', 'zy155', 'naixx', 'modu', 'modu-r18', 'taohua', '91md', 'shayu'}
              .contains(source)
          ? const Duration(hours: 1)
          : _detailDiskTtl;

  /// 磁盘缓存目录，首次使用时解析。
  Directory? _detailCacheDir;

  /// 磁盘缓存是否已尝试加载（避免每次失败都重复读盘/建目录）。
  bool _detailDiskLoaded = false;

  @override
  Future<Map<String, dynamic>> lan(
    String command,
    Map<String, dynamic> payload,
  ) => _call({'action': 'lan', 'command': command, 'lan': payload});

  @override
  Future<PlaybackPlan?> prepareHandoff(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async {
    final data = await _read('handoff', {
      'action': 'prepareHandoff',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      'force': access != null && !access!.canDownload,
    });
    return PlaybackPlan.fromJson(data);
  }

  @override
  Future<void> cancelHandoff() => _cancelReads('handoff');

  @override
  Future<DanmakuPage> danmaku(
    PlaybackPlan plan, {
    required int startMs,
    required int durationMs,
  }) async {
    _authorize('hongguo');
    if (!plan.supportsDanmaku) {
      throw AppFailure('本集暂不支持弹幕');
    }
    return DanmakuPage.fromJson(
      await _read('danmaku-${plan.danmakuId}-$startMs', {
        'action': 'danmaku',
        'playbackSession': plan.session,
        // 0.8.19：把视频 id 一起带下去。原生侧现在按它查弹幕坐标，
        // 不再依赖播放会话还活着 —— 会话被预载顶掉 / 过期也能取到弹幕。
        'danmakuId': plan.danmakuId,
        'startMs': startMs,
        'durationMs': durationMs,
      }),
      episodeId: plan.danmakuId,
      startMs: startMs,
      durationMs: durationMs,
    );
  }

  @override
  Future<void> cancelDanmaku() => _cancelReads('danmaku');

  void _adminPermission() {
    if (access != null && (access!.locked || !access!.profile.admin)) {
      throw AppFailure('仅管理员可修改本机资源设置');
    }
  }

  @override
  Future<ResourceSettings> resourceSettings() async {
    _adminPermission();
    return ResourceSettings.fromJson(
      await _call({'action': 'resourceSettings'}),
    );
  }

  @override
  Future<ResourceSettings> saveResourceSettings(
    ResourceSettings settings,
  ) async {
    _adminPermission();
    return ResourceSettings.fromJson(
      await _call({
        'action': 'saveResourceSettings',
        'settings': settings.toJson(),
      }),
    );
  }

  Future<Map<String, dynamic>> _read(
    String scope,
    Map<String, dynamic> input,
  ) async {
    final sequence = ++_readSequence;
    _activeReads[scope] = sequence;
    try {
      return await _call({
        ...input,
        'session': '$_readOwner:$scope',
        'sequence': sequence,
      });
    } finally {
      if (_activeReads[scope] == sequence) _activeReads.remove(scope);
    }
  }

  Future<void> _cancelReads(String prefix) async {
    final reads = _activeReads.entries
        .where((entry) => entry.key.startsWith(prefix))
        .toList();
    await Future.wait(
      reads.map((entry) async {
        try {
          await _call({
            'action': 'cancelRead',
            'session': '$_readOwner:${entry.key}',
            'sequence': entry.value,
          });
        } catch (_) {}
      }),
    );
  }

  @override
  Future<void> cancelPreload() => _cancelReads('preload');

  @override
  Future<void> cancelPrecache() => _cancelReads('precache');

  @override
  Future<int> precache(
    Drama drama,
    Episode episode, {
    int quality = 0,
    String session = '',
    String entry = '',
    int budget = 0,
  }) async {
    final result = await _read('precache', {
      'action': 'precache',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      'reuseSession': session,
      'entry': entry,
      'budget': budget,
    });
    return (result['bytes'] as num?)?.toInt() ?? 0;
  }

  @override
  Future<PlaybackCacheUsage> mediaCacheUsage() async =>
      PlaybackCacheUsage.fromJson(
        await _call({'action': 'mediaCacheStats'}),
      );

  @override
  Future<PlaybackCacheUsage> clearMediaCache() async =>
      PlaybackCacheUsage.fromJson(
        await _call({'action': 'clearMediaCache'}),
      );

  @override
  Future<PlaybackCacheUsage> setMediaCacheLimit(int bytes) async =>
      PlaybackCacheUsage.fromJson(
        await _call({'action': 'setMediaCacheLimit', 'limit': bytes}),
      );

  @override
  Future<SourceLocalDataClearResult> clearSourceLocalData(String source) async {
    final native = SourceLocalDataClearResult.fromJson(
      await _call({'action': 'clearSourceLocalData', 'source': source}),
    );
    _coverPaths.remove(source);
    final details = await _clearDetailCacheForSource(source);
    return SourceLocalDataClearResult(
      source: native.source,
      catalogKeys: native.catalogKeys,
      categoryKeys: native.categoryKeys,
      snapshot: native.snapshot,
      mediaFiles: native.mediaFiles,
      mediaBytes: native.mediaBytes,
      coverFiles: native.coverFiles,
      coverBytes: native.coverBytes,
      sourceJobs: native.sourceJobs,
      detailKeys: details,
    );
  }

  @override
  Future<PlaybackPlan?> preload(
    Drama drama,
    Episode episode, {
    int quality = 0,
    bool online = false,
  }) async => PlaybackPlan.fromJson(
    // 0.8.15：读取作用域按**集号**拆开。
    //
    // 原生侧 `beginRead` 是按 session 分组的：同一个 session 再来一个更高的
    // sequence 会**取消上一个请求**。以前只预载"下一集"，共用 `preload`
    // 这个 session 没影响；现在上一集和下一集会同时预载，共用就会互相取消，
    // 表现是"预载看起来在跑，但两边都拿不到结果"。
    //
    // 拆成 `preload-<集号>` 之后两路互不干扰；`cancelPreload()` 走的是
    // 前缀匹配（`_cancelReads('preload')`），照样一次全停。
    await _read('preload-${episode.number}', {
      'action': 'preload',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      'force': online || access?.canDownload == false,
    }),
  );

  @override
  Future<void> cancelCatalog() => _cancelReads('catalog-');
  @override
  Future<void> cancelSuggestions() => _cancelReads('suggestions');
  @override
  Future<void> cancelRecommendations() => _cancelReads('recommendations-');

  @override
  Future<CatalogPage> feedCatalog(
    String source, {
    int page = 1,
    bool force = false,
  }) async => CatalogPage.fromJson(
    await _read('feed-catalog-$source', {
      'action': 'catalog',
      'source': source,
      'page': page,
      'query': '',
      'category': '',
      'force': force,
    }),
  );

  @override
  Future<void> cancelFeedCatalog() => _cancelReads('feed-catalog-');

  @override
  Future<CatalogPage> recommendations(
    String genre, {
    bool more = false,
    bool force = false,
  }) async {
    _authorize('hongguo');
    return CatalogPage.fromJson(
      await _read('recommendations-$genre', {
        'action': 'recommendations',
        'category': genre,
        'command': more ? 'more' : '',
        'force': force,
      }),
    );
  }

  @override
  Future<Drama?> supplementMetadata(Drama drama) async {
    if (!(drama.source == 'hongguo' && drama.onlineDate.isEmpty ||
        drama.source == 'huangdou' &&
            (drama.heat.isEmpty || drama.vipStatus == null))) {
      return null;
    }
    final result = await _read('metadata', {
      'action': 'metadata',
      'drama': drama.toJson(),
    });
    return Drama.fromJson(Map<String, dynamic>.from(result['drama'] as Map));
  }

  @override
  bool get supportsSourceManagement => true;

  @override
  Future<List<RankingBoard>> rankingBoards() async {
    final result = await _call({'action': 'rankingBoards'});
    return [
          for (final row in result['items'] as List? ?? [])
            RankingBoard.fromJson(Map<String, dynamic>.from(row as Map)),
        ]
        .where(
          (board) =>
              SourceSite.isAvailable(board.source) &&
              (access?.allowsSource(board.source) ?? true),
        )
        .toList();
  }

  @override
  Future<RankingPage> rankings(
    String board, {
    int page = 1,
    bool force = false,
  }) async => RankingPage.fromJson(
    await _call({
      'action': 'rankings',
      'board': board,
      'page': page,
      'force': force,
    }),
  );

  @override
  Future<SourceStatus> sourceStatus(String source) async =>
      SourceStatus.fromJson(
        await _call({'action': 'sourceStatus', 'source': source}),
      );

  @override
  Future<SourceStatus> startSourceJob(
    String source,
    String operation, {
    Drama? drama,
  }) async {
    _authorize(source);
    if (drama != null && drama.source != source) throw AppFailure('站源与剧集不匹配');
    final epoch = access?.profileEpoch;
    await BackgroundDownloads.ensureStarted();
    if (epoch != access?.profileEpoch) throw AppFailure('用户已切换，请重新操作');
    return SourceStatus.fromJson(
      await _call({
        'action': 'sourceJob',
        'source': source,
        'command': operation,
        if (drama != null) 'drama': drama.toJson(),
      }),
    );
  }

  @override
  Future<SourceStatus> cancelSourceJob(String source) async =>
      SourceStatus.fromJson(
        await _call({'action': 'cancelSourceJob', 'source': source}),
      );

  void _authorize(String source, {bool download = false}) {
    if (!SourceSite.isAvailable(source)) {
      throw AppFailure('当前版本不包含此站源');
    }
    if (access == null) return;
    if (access!.locked ||
        !access!.allowsSource(source) ||
        download && !access!.canDownload) {
      throw AppFailure('当前用户没有此操作权限');
    }
  }

  void _downloadPermission() {
    if (access != null && (access!.locked || !access!.canDownload)) {
      throw AppFailure('当前用户仅支持在线观看');
    }
  }

  @override
  Future<List<String>> suggestions(String query) async {
    _authorize('hongguo');
    final result = await _read('suggestions', {
      'action': 'suggestions',
      'query': query,
    });
    return (result['items'] as List? ?? []).whereType<String>().toList();
  }

  @override
  Future<String> downloadDirectory() async {
    _downloadPermission();
    return (await _call({'action': 'downloadDirectory'}))['directory']
            as String? ??
        '';
  }

  @override
  Future<Map<String, dynamic>> storage() async {
    _downloadPermission();
    return _call({'action': 'storage'});
  }

  @override
  Future<void> moveDownloads(String directory) async {
    _downloadPermission();
    if (access != null && !access!.profile.admin) {
      throw AppFailure('仅管理员可更改下载目录');
    }
    await BackgroundDownloads.ensureStarted();
    await workLease('storage', 'start');
    try {
      await _call({'action': 'moveDownloads', 'directory': directory});
    } finally {
      await workLease('storage', 'end');
    }
  }

  @override
  Future<int> workLease(String id, String command) async => intValue(
    (await _call({
      'action': 'workLease',
      'jobId': id,
      'command': command,
    }))['count'],
  );
  int _playbackSequence = DateTime.now().microsecondsSinceEpoch;

  /// 手动检查红果取源签名更新（手机 / TV 通用）。
  ///
  /// 依次尝试 jsDelivr / Fastly / gcore / GitHub raw；成功即写入本地缓存并
  /// 立即在原生侧生效，**无需重启、无需发版**。返回 null 表示成功。
  Future<String?> refreshHongguoSigning() async {
    final directory = await getApplicationSupportDirectory();
    return SigningConfig.refresh(
      supportDir: directory.path,
      inject: (profile) => _call({
        'action': 'configureHongguoSigning',
        'signingProfile': profile,
      }),
    );
  }

  /// 当前生效的签名档摘要（档名 / field21 / 路径 / device_level）。
  Future<Map<String, dynamic>> hongguoSigningStatus() =>
      _call({'action': 'hongguoSigningStatus'});

  Future<Map<String, dynamic>> _call(Map<String, dynamic> input) async {
    // 超时诊断用：这两个值必须在 try 外声明，`on TimeoutException` 才看得到。
    final startedAt = DateTime.now();
    var limit = const Duration(seconds: 70);
    try {
      final action = input['action'] as String;
      final unrestricted =
          {
            'initialize',
            'release',
            'cancelPlayback',
            'cancelCovers',
            'cancelRead',
            'updateSystemProxy',
          }.contains(action) ||
          action == 'workLease' && input['command'] == 'end' ||
          action == 'lan' &&
              {
                'stop',
                'respond',
                'cancel',
                'disconnect',
              }.contains(input['command']);
      final epoch = access?.profileEpoch;
      if (!unrestricted && access?.locked == true) throw AppFailure('请先解锁当前用户');
      if (action == 'rankings') {
        _authorize(RankingBoard.sourceForID(input['board'] as String));
      }
      if (action == 'recommendations' ||
          action == 'cachedRecommendations' ||
          action == 'suggestions') {
        _authorize('hongguo');
      }
      if ({
        'catalog',
        'cached',
        'categories',
        'sourceStatus',
        'sourceJob',
        'cancelSourceJob',
      }.contains(action)) {
        _authorize(input['source'] as String);
      }
      if ({
        'cover',
        'prepareCover',
        'detail',
        'metadata',
        'resolve',
        'preload',
        'precache',
        'prepareHandoff',
        'enqueueDownloads',
        'localPlayback',
      }.contains(action)) {
        _authorize(
          (input['drama'] as Map)['source'] as String,
          download: action == 'enqueueDownloads' || action == 'localPlayback',
        );
      }
      if (!unrestricted &&
          {
            'downloads',
            'controlDownloads',
            'controlDownloadBatch',
            'finalizeDownload',
            'storage',
            'downloadDirectory',
            'moveDownloads',
            'workLease',
          }.contains(action)) {
        _downloadPermission();
      }
      if (action == 'resolve' && access != null && !access!.canDownload) {
        input['force'] = true;
      }
      final body = jsonEncode(input);
      // 0.8.38：超时诊断。原生核心是单进程一把锁，慢调用会把后面的调用
      // 一起堵住，所以日志里必须能看出"哪条 action 卡了多久"。
      limit = Duration(
        seconds: action == 'moveDownloads'
            ? 620
            : action == 'precache'
            ? 190
            // 快照要逐个下载十几个站源，原生侧整轮预算是 400 秒。
            : action == 'syncCatalogSnapshot'
            ? 420
            // 只读索引，原生侧给 45 秒（jsDelivr 冷启动偶尔要等十几秒）。
            : action == 'catalogSnapshotInfo'
            ? 55
            : action == 'preload'
            ? 20
            : action == 'cover' || action == 'prepareCover'
            ? 40
            : 70,
      );
      final encoded = await Isolate.run(
        () => _nativeRequest(body),
      ).timeout(limit);
      final response = jsonDecode(encoded) as Map<String, dynamic>;
      if (response['ok'] != true) {
        throw AppFailure(
          response['error'] as String? ?? '读取失败，请重试',
          code: response['code'] as String? ?? '',
        );
      }
      final data = response['data'];
      if (!unrestricted && epoch != access?.profileEpoch) {
        if (data is Map && data['session'] is String) {
          await release(data['session'] as String);
        }
        if (action == 'workLease' && input['command'] == 'start') {
          await workLease(input['jobId'] as String, 'end');
        }
        throw AppFailure('用户已切换，请重新操作');
      }
      return data is Map ? Map<String, dynamic>.from(data) : {};
    } on AppFailure {
      rethrow;
    } on TimeoutException {
      // 0.8.38：把"哪条调用、等了多久"打出来。用户反馈过"刚进 App 就超时"，
      // 没有这条日志只能猜；有了它可以直接看出是不是某个 action 把锁占满。
      final waited = DateTime.now().difference(startedAt).inMilliseconds;
      debugPrint(
        '[core] action=${input['action']} 超时：等待 ${waited}ms，'
        '上限 ${limit.inSeconds}s',
      );
      if (input['session'] is String &&
          input['sequence'] is int &&
          {
            'catalog',
            'categories',
            'suggestions',
            'recommendations',
            'metadata',
            'preload',
            'precache',
            'prepareHandoff',
          }.contains(input['action'])) {
        unawaited(
          _call({
            'action': 'cancelRead',
            'session': input['session'],
            'sequence': input['sequence'],
          }).catchError((Object _) => <String, dynamic>{}),
        );
      }
      throw AppFailure('站源响应超时，请重试');
    } catch (_) {
      throw AppFailure('本地核心加载失败，请使用完整安装包重新安装');
    }
  }

  @override
  Future<void> initialize() async {
    final directory = await getApplicationSupportDirectory();
    final build = await _call({
      'action': 'initialize',
      'directory': directory.path,
    });
    if (build['allSources'] != allSourcesEnabled) {
      throw AppFailure('应用与原生核心的站源版本不一致，请使用完整安装包重新安装');
    }
    if (!background) await BackgroundDownloads.prepare();
    if (!background) {
      // 红果签名档热更新（0.8.35）：先注入缓存、再联网刷新。任何失败都被
      // SigningConfig 吞掉并沿用内置默认档，不影响启动。
      await SigningConfig.bootstrap(
        supportDir: directory.path,
        inject: (profile) => _call({
          'action': 'configureHongguoSigning',
          'signingProfile': profile,
        }),
      );
      SystemProxyMonitor.start((value) async {
        await _call({'action': 'updateSystemProxy', 'systemProxy': value});
      });
    }
  }

  @override
  Future<List<CatalogCategory>> categories(
    String source, {
    bool force = false,
  }) async {
    final result = await _read('categories-$source', {
      'action': 'categories',
      'source': source,
      'force': force,
    });
    return [
      for (final row in result['items'] as List? ?? const [])
        CatalogCategory.fromJson(Map<String, dynamic>.from(row as Map)),
    ];
  }

  @override
  Future<CatalogPage> catalog(
    String source, {
    int page = 1,
    String query = '',
    String category = '',
    String sort = '',
    bool force = false,
  }) async => CatalogPage.fromJson(
    await _read('catalog-$source', {
      'action': 'catalog',
      'source': source,
      'page': page,
      'query': query,
      'category': category,
      'sort': sort,
      'force': force,
    }),
  );

  @override
  Future<CatalogPage> search(
    String source, {
    required String query,
    int page = 1,
    String category = '',
    String sort = '',
    String searchMode = '',
    bool force = false,
    bool television = false,
  }) async => CatalogPage.fromJson(
    await _read('catalog-$source', {
      'action': 'catalog',
      'source': source,
      'page': page,
      'query': query,
      'category': category,
      'sort': sort,
      'force': force,
      if (searchMode.isNotEmpty) 'searchMode': searchMode,
      if (television) 'television': true,
    }),
  );
  @override
  Future<CatalogPage> cached(
    String source, {
    String category = '',
    String sort = '',
    int page = 1,
  }) async => CatalogPage.fromJson(
    await _call({
      'action': 'cached',
      'source': source,
      'category': category,
      'sort': sort,
      'page': page,
    }),
  );

  @override
  Future<StageData> stage(String source) async =>
      StageData.fromJson(await _call({'action': 'stage', 'source': source}));

  @override
  Future<CatalogSnapshotSyncResult> syncCatalogSnapshot({
    List<String> sources = const [],
    bool force = false,
    List<String> parts = const [],
  }) async {
    final data = await _call({
      'action': 'syncCatalogSnapshot',
      if (sources.isNotEmpty) 'catalogSources': sources,
      // 空 = 全部（契约），不发字段与发空列表等价；非空才透传勾选的分片。
      if (parts.isNotEmpty) 'catalogParts': parts,
      if (force) 'force': true,
    });
    final result = CatalogSnapshotSyncResult.fromJson(data);
    final changed = result.changed;
    if (changed) {
      // 快照是新的权威目录，旧详情缓存里的分集 / 页面地址可能已经失效。
      // 只清这次同步的站源，避免用户点开旧详情后继续拿旧地址播放。
      if (sources.isEmpty) {
        await _clearAllDetailCache();
      } else {
        for (final source in sources.toSet()) {
          await _clearDetailCacheForSource(source);
        }
      }
    }
    return result;
  }

  @override
  Future<CatalogSnapshotInfo?> catalogSnapshotInfo() async =>
      CatalogSnapshotInfo.fromJson(
        await _call({'action': 'catalogSnapshotInfo'}),
      );
  @override
  Future<CatalogSnapshotProgress> catalogSnapshotProgress() async =>
      CatalogSnapshotProgress.fromJson(
        await _call({'action': 'catalogSnapshotProgress'}),
      );
  @override
  Future<String> cover(Drama drama, {bool force = false}) {
    final key = _coverKey(drama);
    _coverWaiters[key] = (_coverWaiters[key] ?? 0) + 1;
    return _coverShared(drama, key, force: force);
  }

  Future<String> _coverShared(
    Drama drama,
    String key, {
    required bool force,
    bool manual = false,
  }) {
    final generation = _coverGeneration;
    // 手动请求单独一条 flight：不并入自动重试在途请求（那条只有自动
    // 预算），native 侧等自动请求结束后再按手动预算走一轮。
    final flightKey = manual ? '$generation|$key|manual' : '$generation|$key';
    final pending = _coverInFlight[flightKey];
    if (pending != null) return pending;
    if (!force) {
      _authorize(drama.source);
      final remembered = _rememberedCoverPath(drama.source, key);
      if (remembered != null) return Future<String>.value(remembered);
    }
    final request = _coverRequest(
      drama,
      key: key,
      force: force,
      manual: manual,
      generation: generation,
    );
    _coverInFlight[flightKey] = request;
    unawaited(
      request.then<void>((_) {}, onError: (Object _) {}).whenComplete(() {
        if (identical(_coverInFlight[flightKey], request)) {
          _coverInFlight.remove(flightKey);
        }
      }),
    );
    return request;
  }

  Future<String> _coverRequest(
    Drama drama, {
    required String key,
    required bool force,
    bool manual = false,
    required int generation,
  }) async {
    await _acquireCoverSlot(generation, key, priority: force || manual);
    try {
      if (generation != _coverGeneration) {
        throw AppFailure('海报请求已取消', code: 'cover_stale');
      }
      final epoch = access?.profileEpoch;
      final result = await _call({
        'action': 'cover',
        'drama': drama.toJson(),
        'force': force,
        'manual': manual,
      });
      final file = result['path'] as String? ?? '';
      if (file.isEmpty) throw AppFailure('海报暂不可用');
      if (result['heic'] != true) {
        _rememberCoverPath(drama.source, key, file);
        return file;
      }
      final converted = await _coverDecoder.convert(
        file,
        () => _call({'action': 'prepareCover', 'drama': drama.toJson()}),
        force: force,
      );
      _authorize(drama.source);
      if (epoch != access?.profileEpoch) throw AppFailure('用户已切换，请重新操作');
      _rememberCoverPath(drama.source, key, converted);
      return converted;
    } catch (error) {
      rethrow;
    } finally {
      _releaseCoverSlot();
    }
  }

  @override
  Future<DramaDetail> detail(Drama drama) => _detail(drama, force: false);

  @override
  Future<DramaDetail> detailForce(Drama drama) => _detail(drama, force: true);

  Future<DramaDetail> _detail(Drama drama, {required bool force}) async {
    // 详情（分集列表）在短时间内极少变化，但每次获取都要抓整页 HTML
    // 并解析（黄果页面很大，含热搜榜等无关区块），非常慢。
    // 缓存分三层，逐层兜底，目标是把"打开详情要等"降到接近无感：
    //   1. 内存缓存（10 分钟）：同一会话内反复进出秒开。
    //   2. 磁盘缓存（6 小时）：冷启动/切源回来也能立刻显示，同时后台刷新。
    //   3. 网络：真正去站源抓取，结果回写上面两层。
    final cacheKey = '${drama.source}|${drama.id}';
    final now = DateTime.now();
    final cachedEntry = _detailCache[cacheKey];
    if (!force &&
        cachedEntry != null &&
        now.difference(cachedEntry.storedAt) < _detailCacheTtl) {
      return cachedEntry.detail;
    }
    // 内存未命中 → 尝试磁盘缓存（仅首次调用时加载索引）。
    // force 时仍读磁盘作失败兜底，但不直接返回。
    final diskEntry = await _readDetailFromDisk(cacheKey);
    if (diskEntry != null) {
      _detailCache[cacheKey] = diskEntry;
      if (!force &&
          now.difference(diskEntry.storedAt) < _detailDiskTtlFor(drama.source)) {
        return diskEntry.detail;
      }
    }
    try {
      final raw = await _call({
        'action': 'detail',
        'drama': drama.toJson(),
        'force': force,
      });
      final detail = DramaDetail.fromJson(raw);
      _storeDetail(cacheKey, _DetailCacheEntry(detail, raw: raw));
      return detail;
    } catch (error) {
      // 网络失败时，磁盘里哪怕过期也比直接报错强（静默降级）。
      // force 刷新失败要让用户知道没刷成，而不是看起来按钮没反应。
      if (diskEntry != null) {
        final cached = diskEntry.detail;
        return force
            ? DramaDetail(
                cached.drama,
                cached.episodes,
                warning: '在线刷新失败，已显示本地缓存分集',
              )
            : cached;
      }
      rethrow;
    }
  }

  /// 写入内存缓存 + 落盘。落盘失败不影响功能。
  void _storeDetail(String cacheKey, _DetailCacheEntry entry) {
    _detailCache[cacheKey] = entry;
    // 简单的容量控制，避免长时间使用后无限增长。
    if (_detailCache.length > 60) {
      final oldest = _detailCache.entries.reduce(
        (a, b) => a.value.storedAt.isBefore(b.value.storedAt) ? a : b,
      );
      _detailCache.remove(oldest.key);
    }
    unawaited(_writeDetailToDisk(cacheKey, entry));
  }

  /// 读取磁盘缓存的详情。读不到或格式异常都返回 null，绝不抛错。
  Future<_DetailCacheEntry?> _readDetailFromDisk(String cacheKey) async {
    try {
      final file = await _detailCacheFile();
      if (file == null || !await file.exists()) return null;
      final text = await file.readAsString();
      final decoded = jsonDecode(text);
      if (decoded is! Map) return null;
      final map = Map<String, dynamic>.from(decoded);
      final rows = map['entries'];
      if (rows is! Map) return null;
      final row = rows[cacheKey];
      if (row is! Map) return null;
      final rowMap = Map<String, dynamic>.from(row);
      final storedAt = rowMap['storedAt'];
      final raw = rowMap['raw'];
      if (storedAt is! int || raw is! Map) return null;
      final rawMap = Map<String, dynamic>.from(raw);
      final detail = DramaDetail.fromJson(rawMap);
      return _DetailCacheEntry.fromDisk(
        detail,
        DateTime.fromMillisecondsSinceEpoch(storedAt),
        rawMap,
      );
    } catch (_) {
      return null;
    }
  }

  /// 落盘整份缓存。为简单可靠，每次全量写入（条目数受 60 上限约束）。
  Future<void> _writeDetailToDisk(
    String cacheKey,
    _DetailCacheEntry entry,
  ) async {
    try {
      final file = await _detailCacheFile();
      if (file == null) return;
      // 先合并已有磁盘内容，避免把别部剧的记录覆盖掉。
      final merged = <String, dynamic>{};
      if (await file.exists()) {
        final decoded = jsonDecode(await file.readAsString());
        if (decoded is Map && decoded['entries'] is Map) {
          merged.addAll(Map<String, dynamic>.from(decoded['entries'] as Map));
        }
      }
      merged[cacheKey] = entry.toDiskJson();
      // 清理磁盘上过期条目，避免文件无限增长。
      final cutoff = DateTime.now().subtract(_detailDiskTtl);
      merged.removeWhere((_, value) {
        if (value is! Map) return true;
        final stored = value['storedAt'];
        if (stored is! int) return true;
        return DateTime.fromMillisecondsSinceEpoch(stored).isBefore(cutoff);
      });
      await file.writeAsString(jsonEncode({'entries': merged}));
    } catch (_) {
      // 落盘失败只是失去跨启动加速，不影响功能。
    }
  }

  /// 详情磁盘缓存文件路径。首次调用时创建目录。
  Future<File?> _detailCacheFile() async {
    try {
      var dir = _detailCacheDir;
      if (dir == null) {
        if (_detailDiskLoaded) return null;
        _detailDiskLoaded = true;
        final support = await getApplicationSupportDirectory();
        dir = Directory('${support.path}${Platform.pathSeparator}detail_cache');
        if (!await dir.exists()) await dir.create(recursive: true);
        _detailCacheDir = dir;
      }
      return File('${dir.path}${Platform.pathSeparator}details.json');
    } catch (_) {
      return null;
    }
  }

  /// 清掉某一站的详情缓存（内存 + 磁盘）。
  ///
  /// 键是 `source|剧 id`，剧 id 本身还带 `source:` 前缀，
  /// 所以只按前缀匹配，不做模糊包含，避免误伤别的站。
  Future<int> _clearDetailCacheForSource(String source) async {
    final prefix = '$source|';
    var removed = 0;
    for (final key in _detailCache.keys.toList()) {
      if (key.startsWith(prefix)) {
        _detailCache.remove(key);
        removed++;
      }
    }
    try {
      final file = await _detailCacheFile();
      if (file == null || !await file.exists()) return removed;
      final decoded = jsonDecode(await file.readAsString());
      if (decoded is! Map || decoded['entries'] is! Map) return removed;
      final entries = Map<String, dynamic>.from(decoded['entries'] as Map);
      for (final key in entries.keys.toList()) {
        if (key.startsWith(prefix)) {
          entries.remove(key);
          if (!_detailCache.containsKey(key)) removed++;
        }
      }
      await file.writeAsString(jsonEncode({'entries': entries}));
    } catch (_) {
      // 磁盘缓存清失败不影响内存已清：下次读会按 TTL 正常回源。
    }
    return removed;
  }

  /// 清空全部详情缓存。用于一次同步了多个站源时，避免逐个拼 key。
  Future<void> _clearAllDetailCache() async {
    _detailCache.clear();
    try {
      final file = await _detailCacheFile();
      if (file == null || !await file.exists()) return;
      await file.writeAsString(jsonEncode({'entries': <String, dynamic>{}}));
    } catch (_) {
      // 内存已经清空；磁盘失败时仍会按 TTL 回源。
    }
  }

  @override
  Future<PlaybackPlan> resolve(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async => PlaybackPlan.fromJson(
    await _call({
      'action': 'resolve',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      'sequence': ++_playbackSequence,
    }),
  );
  @override
  Future<PlaybackPlan> resolveFresh(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async => PlaybackPlan.fromJson(
    await _call({
      'action': 'resolve',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      // 与 resolveOnline 的 force 分开：force 只表示「别用已下载的本地
      // 文件」，bypassCache 才是「把这一集的短缓存作废后重新取流」。
      'bypassCache': true,
      'sequence': ++_playbackSequence,
    }),
  );

  @override
  Future<PlaybackPlan> fallback(PlaybackPlan current) async =>
      PlaybackPlan.fromJson(
        await _call({
          'action': 'fallback',
          'session': current.session,
          'sequence': ++_playbackSequence,
        }),
      );
  @override
  Future<void> cancelPlayback() async {
    await _call({'action': 'cancelPlayback', 'sequence': ++_playbackSequence});
  }

  @override
  bool get supportsDownloads => access?.canDownload ?? true;

  @override
  Future<List<DownloadJob>> downloads() async {
    final result = await _call({'action': 'downloads'});
    return (result['jobs'] as List? ?? [])
        .whereType<Map>()
        .map((value) => DownloadJob.fromJson(Map<String, dynamic>.from(value)))
        .where(
          (job) =>
              SourceSite.isAvailable(job.drama.source) &&
              (access == null || access!.allowsSource(job.drama.source)),
        )
        .toList();
  }

  @override
  Future<int> enqueueDownloads(
    DramaDetail detail,
    List<Episode> episodes, {
    int quality = 0,
  }) async {
    _authorize(detail.drama.source, download: true);
    final epoch = access?.profileEpoch;
    await BackgroundDownloads.ensureStarted();
    if (epoch != access?.profileEpoch) throw AppFailure('用户已切换，请重新操作');
    final result = await _call({
      'action': 'enqueueDownloads',
      'drama': detail.drama.toJson(),
      'quality': quality,
      'entries': episodes
          .map((episode) => {'chapter': episode.raw, 'index': episode.number})
          .toList(),
    });
    return intValue(result['added']);
  }

  @override
  Future<int> updateDownloadCollection(
    DramaDetail detail,
    List<Episode> episodes, {
    int quality = 0,
  }) async {
    _authorize(detail.drama.source, download: true);
    final epoch = access?.profileEpoch;
    await BackgroundDownloads.ensureStarted();
    if (epoch != access?.profileEpoch) throw AppFailure('用户已切换，请重新操作');
    final result = await _call({
      'action': 'enqueueDownloads',
      'force': true,
      'drama': detail.drama.toJson(),
      'quality': quality,
      'entries': episodes
          .map((episode) => {'chapter': episode.raw, 'index': episode.number})
          .toList(),
    });
    return intValue(result['added']);
  }

  @override
  Future<DownloadBatchResult> controlDownloadBatch(
    String command,
    List<String> ids, {
    Map<String, String> expectedVersions = const {},
  }) async {
    _downloadPermission();
    final epoch = access?.profileEpoch;
    if (ids.isEmpty || ids.length > 500) throw AppFailure('每批请选择 1 至 500 个任务');
    final visible = (await downloads()).map((job) => job.id).toSet();
    if (ids.any((id) => !visible.contains(id))) {
      throw AppFailure('部分任务已删除或当前用户无权操作，请刷新');
    }
    if (command == 'resume') await BackgroundDownloads.ensureStarted();
    if (epoch != access?.profileEpoch) throw AppFailure('用户已切换，请重新操作');
    return DownloadBatchResult.fromJson(
      await _call({
        'action': 'controlDownloadBatch',
        'command': command,
        'jobIds': ids,
        if (expectedVersions.isNotEmpty) 'expectedVersions': expectedVersions,
      }),
    );
  }

  @override
  Future<void> controlDownloads(String command, {String id = ''}) async {
    _downloadPermission();
    if (command == 'resume' || command == 'resumeAll') {
      await BackgroundDownloads.ensureStarted();
    }
    if (access != null && !access!.profile.admin) {
      final visible = await downloads();
      if (command == 'pauseAll' || command == 'resumeAll') {
        for (final job in visible.where(
          (job) => command == 'pauseAll' ? job.active : job.resumable,
        )) {
          await _call({
            'action': 'controlDownloads',
            'command': command == 'pauseAll' ? 'pause' : 'resume',
            'jobId': job.id,
          });
        }
        return;
      }
      if (!visible.any((job) => job.id == id)) {
        throw AppFailure('当前用户没有此下载任务权限');
      }
    }
    await _call({
      'action': 'controlDownloads',
      'command': command,
      'jobId': id,
    });
  }

  @override
  Future<PlaybackPlan?> localPlayback(Drama drama, Episode episode) async {
    final result = await _call({
      'action': 'localPlayback',
      'drama': drama.toJson(),
      'index': episode.number,
    });
    if ((result['url'] as String? ?? '').isEmpty) return null;
    return PlaybackPlan.fromJson(result);
  }

  @override
  Future<DownloadJob?> finalizeDownload(
    String id,
    String expectedVersion, {
    bool leaseHeld = false,
  }) async {
    _downloadPermission();
    final result = await _call({
      'action': 'finalizeDownload',
      'jobId': id,
      'expectedVersions': {id: expectedVersion},
      'leaseHeld': leaseHeld,
    });
    final job = result['job'];
    return job is Map
        ? DownloadJob.fromJson(Map<String, dynamic>.from(job))
        : null;
  }

  @override
  Future<PlaybackPlan> resolveOnline(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async => PlaybackPlan.fromJson(
    await _call({
      'action': 'resolve',
      'drama': drama.toJson(),
      'chapter': episode.raw,
      'index': episode.number,
      'quality': quality,
      'force': true,
      'sequence': ++_playbackSequence,
    }),
  );

  @override
  Future<void> release(String session) async {
    if (session.isEmpty) {
      return;
    }
    try {
      await _call({'action': 'release', 'session': session});
    } catch (_) {}
  }
}
