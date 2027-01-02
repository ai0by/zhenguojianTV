import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'local_profiles.dart';
import 'local_snapshot.dart';
import 'models.dart';
import 'playback_preferences.dart';
import 'playback_cache.dart';
import 'download_preferences.dart';
import 'catalog_sort.dart';
import 'favorite_folders.dart';
import 'follow_state.dart';
import 'lan_sync_models.dart';

part 'local_store_sync.dart';

class LocalStore extends ChangeNotifier {
  LocalStore(this.preferences) {
    _initialize();
  }

  final SharedPreferences preferences;
  LocalSnapshot? _snapshot;
  LanDocument? _lanDocumentCache;
  int _lanRevision = 0;
  int _lanUrgentRevision = 0;
  int get lanRevision => _lanRevision;
  int get lanUrgentRevision => _lanUrgentRevision;
  final Map<String, WatchEntry> _history = {};
  final Map<String, Drama> _favorites = {};
  final Map<String, Drama> _followList = {};
  final Map<String, FollowState> _followStates = {};
  List<FavoriteFolder> _favoriteFolders = [];
  final Map<String, String> _favoriteFolderAssignments = {};
  Future<void> _writes = Future<void>.value();
  List<LocalProfile> _profiles = [];
  String _current = 'default';
  bool _locked = false;
  bool _disposed = false;
  String? _configurationError;
  int _epoch = 0;
  int _failures = 0;
  DateTime _retryAfter = DateTime(2000);

  void _initialize() {
    try {
      _snapshot = LocalSnapshot(preferences);
      final raw = _snapshot!.getString('profiles');
      if (raw == null &&
          (_snapshot!.getString('activeProfile') != null ||
              _snapshot!.values.keys.any(
                (key) => key.startsWith('profile.'),
              ))) {
        throw const FormatException('已有用户配置缺失');
      }
      _profiles = raw == null
          ? [const LocalProfile(id: 'default', name: '管理员', admin: true)]
          : _readProfiles(jsonDecode(raw));
      _current = _snapshot!.getString('activeProfile') ?? 'default';
      if (!_profiles.any((profile) => profile.id == _current)) {
        _current = _profiles.firstWhere((profile) => profile.admin).id;
      }
      _configurationError = null;
      _locked = profile.protected;
      _loadLibrary();
    } catch (_) {
      _block('本地用户配置损坏，已锁定访问。原始记录已保留，请重新读取或从备份恢复。');
    }
  }

  static List<LocalProfile> _readProfiles(dynamic records) {
    final profiles = (records as List)
        .map(
          (row) => LocalProfile.fromJson(Map<String, dynamic>.from(row as Map)),
        )
        .toList();
    if (profiles.isEmpty ||
        profiles.length > 20 ||
        profiles.map((profile) => profile.id).toSet().length !=
            profiles.length ||
        profiles.where((profile) => profile.admin).length != 1 ||
        (profiles.length > 1 &&
            !profiles.firstWhere((profile) => profile.admin).protected)) {
      throw const FormatException('用户配置无效');
    }
    return profiles;
  }

  void _block(String message) {
    _configurationError = message;
    _locked = true;
    _profiles = [
      const LocalProfile(id: 'default', name: '配置待恢复', download: false),
    ];
    _current = 'default';
    _history.clear();
    _favorites.clear();
    _followList.clear();
    _followStates.clear();
    _favoriteFolders = [];
    _favoriteFolderAssignments.clear();
    _epoch++;
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  String? _string(String key) => _snapshot?.getString(key);
  bool? _bool(String key) => _snapshot?.getBool(key);
  String _key(String key, [String? id]) =>
      (id ?? _current) == 'default' ? key : 'profile.${id ?? _current}.$key';
  String? get configurationError => _configurationError;
  List<LocalProfile> get profiles => List.unmodifiable(_profiles);
  LocalProfile get profile =>
      _profiles.firstWhere((profile) => profile.id == _current);
  bool get locked => _locked || _configurationError != null;
  int get profileEpoch => _epoch;
  bool get canDownload => !locked && (profile.admin || profile.download);
  bool allowsSource(String source) =>
      !locked && SourceSite.isAvailable(source) && profile.allows(source);

  /// 站源作用域（0.9.0）：普通 / 黑洞，**互斥**，默认普通。
  ///
  /// 取代 [blackholeEnabled] 布尔开关：打开黑洞时**只**展示黑洞站源，
  /// 切回普通时**只**展示普通站源，两批不再混在同一个列表里。
  /// 只影响"展示"，不影响权限判定（[allowsSource] 保持原样）：
  /// 已经下载好的、历史记录里的黑洞剧集照常能播。
  ///
  /// 0.9.2：老存档里旧的 `blackhole: true` **不再**把首屏带进黑洞作用域
  /// （用户要求首次进入新版本默认停在普通站源的红果），只认 0.9.0 起
  /// 落盘的新键 `sourceScope`；旧布尔仅用于推断「是否已解锁过」。
  SourceScope get sourceScope => locked
      ? SourceScope.normal
      : SourceScope.parse(_string(_key('sourceScope')));

  /// 是否已经用口令解过一次锁（0.9.0）。
  ///
  /// 用户要求「输入过口令后不再反复输入」：这里落一个独立的布尔位，
  /// 和当前作用域分开存 —— 这样切回普通站源时黑洞的解锁状态不丢，
  /// 下次再切进去就不用重新输口令了。
  /// 老存档里没有这个键时，旧的 `blackhole: true` 视为已解锁过。
  bool get scopeUnlocked {
    final stored = _bool(_key('scopeUnlocked'));
    if (stored != null) return stored;
    return _bool(_key('blackhole')) ?? false;
  }

  /// 彩蛋是否已解锁（0.9.3）。
  ///
  /// 只有触发彩蛋（关于页长按作者 3 秒）的用户，站源弹窗里才会出现
  /// 「切换到黑洞站源」入口；入口点进去仍要确认 + 口令（[unlockBlackhole]）。
  /// 与 [scopeUnlocked]（输过口令）分开存；老用户升级前已经输过口令 /
  /// 切过黑洞的（`scopeUnlocked == true`）自动视为已触发彩蛋，入口不消失。
  bool get eggUnlocked {
    final stored = _bool(_key('eggUnlocked'));
    if (stored != null) return stored;
    return scopeUnlocked;
  }

  /// 触发彩蛋（0.9.3）：落一个独立的解锁位，只影响站源弹窗里切换入口的显示。
  Future<void> unlockEgg() {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      if (eggUnlocked) return;
      await _commit({_key('eggUnlocked'): true});
      _notify();
    });
  }

  /// 再次长按作者 3 秒（0.9.3）：重新锁上彩蛋，并自动切回普通站源的红果。
  ///
  /// 同时清掉 [scopeUnlocked]：「已锁定」后下次再触发彩蛋、切进黑洞仍要
  /// 重新输口令。作用域、站源、多选与「全部站源」合并成一次提交、一次
  /// 通知，和弹窗里切作用域走同一条落盘路径。
  Future<void> lockEgg() {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      // 红果是默认普通站源；受限用户没有红果权限时退到其可用的第一个普通源。
      String? target;
      if (allowsSource(SourceSite.hongguo.id)) {
        target = SourceSite.hongguo.id;
      } else {
        for (final site in SourceSite.displayValues) {
          if (!SourceSite.isBlackhole(site.id) && allowsSource(site.id)) {
            target = site.id;
            break;
          }
        }
      }
      await _commit({
        _key('eggUnlocked'): false,
        _key('scopeUnlocked'): false,
        _key('sourceScope'): SourceScope.normal.id,
        _key('source'): ?target,
        _key('multiSources'): '[]',
        _key('catalogView'): jsonEncode(
          catalogView.copyWith(allSources: false).toJson(),
        ),
      });
      _notify();
    });
  }

  /// 已废弃（0.9.0），仅为兼容旧调用方保留：等价 `sourceScope == blackhole`。
  bool get blackholeEnabled => sourceScope == SourceScope.blackhole;

  /// 当前作用域下**全部**站源（含用户在站源管理里设为「不展示」的）。
  ///
  /// 只供站源管理页列出开关使用；展示、目录抓取、自动更新、快照同步
  /// 一律走 [sources]，不能走这里。
  List<SourceSite> get allScopeSources {
    final blackhole = sourceScope == SourceScope.blackhole;
    return SourceSite.displayValues
        .where((site) => allowsSource(site.id))
        .where((site) => SourceSite.isBlackhole(site.id) == blackhole)
        .toList();
  }

  /// 用户在站源管理里逐源设为「不展示」的站源 id（每个用户各自一份）。
  Set<String> get hiddenSources {
    if (locked) return const {};
    try {
      return (jsonDecode(_string(_key('hiddenSources')) ?? '[]') as List)
          .whereType<String>()
          .toSet();
    } catch (_) {
      return const {};
    }
  }

  bool isSourceVisible(String id) => !hiddenSources.contains(id);

  /// 设置某个站源是否展示。不展示的站源不会出现在站源列表 / 首页 /
  /// 搜索里，也不参与自动更新、全部更新与远程快照同步；
  /// [allowsSource] 不动，历史记录 / 收藏 / 已下载剧集照常能播。
  Future<void> setSourceVisible(String id, bool visible) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      if (!allowsSource(id)) throw StateError('当前用户没有此站源权限');
      final hidden = hiddenSources;
      if (visible) {
        hidden.remove(id);
      } else {
        hidden.add(id);
      }
      await _commit({
        _key('hiddenSources'): jsonEncode(hidden.toList()..sort()),
      });
      _notify();
    });
  }

  /// 当前**可展示**的站源：权限放行 + 作用域过滤 + 已隐藏站源过滤。
  ///
  /// 0.8.25：青空（sorani）进了 [SourceSite.hiddenIds]（见
  /// [SourceSite.displayValues]），只是不出现在站源列表 / 首页弹窗 /
  /// 目录抓取里；[allowsSource] 保持原样，老存档里指向它的历史记录与
  /// 已下载剧集照常能播。
  List<SourceSite> get sources =>
      allScopeSources.where((site) => isSourceVisible(site.id)).toList();

  void _loadLibrary() {
    _lanDocumentCache = null;
    _history.clear();
    _favorites.clear();
    _followList.clear();
    _followStates.clear();
    _favoriteFolders = [];
    _favoriteFolderAssignments.clear();
    if (_configurationError != null) return;
    for (final row in readJsonList(_string(_key('history')))) {
      try {
        final entry = WatchEntry.fromJson(row);
        _history[entry.drama.id] = entry;
      } catch (_) {}
    }
    for (final row in readJsonList(_string(_key('favorites')))) {
      try {
        final drama = Drama.fromJson(row);
        _favorites[drama.id] = drama;
      } catch (_) {}
    }
    final folderIds = <String>{};
    for (final row in readJsonList(_string(_key('favoriteFolders')))) {
      try {
        final folder = FavoriteFolder.fromJson(row);
        if (folderIds.add(folder.id) &&
            _favoriteFolders.length < FavoriteFolder.maxFolders) {
          _favoriteFolders.add(folder);
        }
      } catch (_) {}
    }
    _favoriteFolders.sort((a, b) => a.createdAt.compareTo(b.createdAt));
    try {
      final assignments = Map<String, dynamic>.from(
        jsonDecode(_string(_key('favoriteFolderAssignments')) ?? '{}') as Map,
      );
      for (final entry in assignments.entries) {
        if (_favorites.containsKey(entry.key) &&
            entry.value is String &&
            folderIds.contains(entry.value)) {
          _favoriteFolderAssignments[entry.key] = entry.value as String;
        }
      }
    } catch (_) {}
    // 0.10.5：追剧名单与收藏完全拆开。新键不存在 = 老存档：默认夹
    // （无 assignment 或 assignment=default）的收藏迁入追剧名单并从
    // favorites 移除，自定义夹保留为收藏。迁移先在内存生效，落盘由
    // _commit 在首次写入时一并带上（见 _commit 注入），杀进程未落盘
    // 时下次加载按同一规则重迁，结果一致。
    final rawFollow = _string(_key('followDramas'));
    if (rawFollow != null) {
      for (final row in readJsonList(rawFollow)) {
        try {
          final drama = Drama.fromJson(row);
          _followList[drama.id] = drama;
        } catch (_) {}
      }
    } else {
      final migrated = _favorites.values
          .where(
            (drama) =>
                _favoriteFolderAssignments[drama.id] == null ||
                _favoriteFolderAssignments[drama.id] ==
                    FavoriteFolder.defaultId,
          )
          .toList();
      for (final drama in migrated) {
        _followList[drama.id] = drama;
        _favorites.remove(drama.id);
        _favoriteFolderAssignments.remove(drama.id);
      }
    }
    Map<String, dynamic> states = {};
    try {
      states = Map<String, dynamic>.from(
        jsonDecode(_string(_key('followStates')) ?? '{}') as Map,
      );
    } catch (_) {}
    for (final drama in _followList.values) {
      try {
        _followStates[drama.id] = FollowState.fromJson(
          Map<String, dynamic>.from(states[drama.id] as Map),
        );
      } catch (_) {
        _followStates[drama.id] = FollowState.initial(
          drama,
          _history[drama.id],
        );
      }
    }
  }

  List<WatchEntry> get history =>
      _history.values
          .where((entry) => allowsSource(entry.drama.source))
          .toList()
        ..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
  List<Drama> get favorites => _favorites.values
      .where((drama) => allowsSource(drama.source))
      .toList()
      .reversed
      .toList();

  /// 手机版作用域隔离的统一判定（0.10.0）：权限放行且与当前作用域同侧。
  bool visibleInCurrentScope(String source) =>
      allowsSource(source) &&
      SourceSite.isBlackhole(source) == (sourceScope == SourceScope.blackhole);

  List<WatchEntry> get historyInScope => history
      .where((entry) => visibleInCurrentScope(entry.drama.source))
      .toList();

  List<Drama> get favoritesInScope =>
      favorites.where((drama) => visibleInCurrentScope(drama.source)).toList();

  /// 追剧名单（0.10.5 起与收藏完全独立），只列当前作用域。
  List<Drama> get followDramas => _followList.values
      .where((drama) => visibleInCurrentScope(drama.source))
      .toList()
      .reversed
      .toList();

  /// 收藏 = 全部收藏夹（含默认收藏夹），只列当前作用域。
  List<Drama> get collectionDramas => favoritesInScope;

  bool isFollowing(String id) =>
      _followList[id] != null && allowsSource(_followList[id]!.source);

  FollowState? followingDrama(String id) => following(id);

  int favoriteFolderCountInScope(String folderId) => favoritesInScope
      .where((drama) => favoriteFolderId(drama.id) == folderId)
      .length;

  /// 手机首页落盘状态（快照 / 固定分类 / 固定榜单），按用户档隔离。
  String get phoneHomeState => locked ? '' : _string(_key('phoneHomeV8')) ?? '';

  Future<void> setPhoneHomeState(String value) =>
      _setting(_key('phoneHomeV8'), value);

  /// 追剧查更新回写：只认追剧名单，合并最新集数并观察新集。
  Future<void> observeFollow(Drama drama) {
    final epoch = _epoch;
    return _queue(() async {
      if (epoch != _epoch || !_followList.containsKey(drama.id)) {
        return;
      }
      final current = _followList[drama.id]!.merge(drama);
      final entries = Map.of(_followList)..[drama.id] = current;
      final states = Map.of(_followStates);
      states[drama.id] =
          (states[drama.id] ?? FollowState.initial(current, _history[drama.id]))
              .observe(current);
      await _commit({
        _key('followDramas'): jsonEncode(
          entries.values.map((entry) => entry.toJson()).toList(),
        ),
        _key('followStates'): _encodeFollowStates(states),
      });
      _loadLibrary();
      _notify();
    });
  }

  List<FavoriteFolder> get favoriteFolders => [
    FavoriteFolder.defaultFolder,
    ..._favoriteFolders,
  ];

  String favoriteFolderId(String dramaId) =>
      _favoriteFolderAssignments[dramaId] ?? FavoriteFolder.defaultId;

  FavoriteFolder favoriteFolderOf(String dramaId) => favoriteFolders.firstWhere(
    (folder) => folder.id == favoriteFolderId(dramaId),
  );

  List<Drama> favoritesInFolder(String? folderId) => folderId == null
      ? favorites
      : favorites
            .where((drama) => favoriteFolderId(drama.id) == folderId)
            .toList();

  int favoriteFolderCount(String folderId) =>
      favorites.where((drama) => favoriteFolderId(drama.id) == folderId).length;

  WatchEntry? watched(String id) {
    WatchEntry? entry = _history[id];
    if (entry == null && isFavorite(id)) {
      try {
        entry = lanDocument.records[id]?.watch;
      } catch (_) {}
    }
    return entry != null && allowsSource(entry.drama.source) ? entry : null;
  }

  bool isFavorite(String id) =>
      _favorites[id] != null && allowsSource(_favorites[id]!.source);
  FollowState? following(String id) =>
      isFollowing(id) ? _followStates[id] : null;
  bool get hideVip =>
      _configurationError == null ? _bool(_key('hideVip')) ?? true : true;

  /// 界面模式：`auto` 按设备自动识别、`television` 强制电视布局、
  /// `standard` 强制手机/电脑布局。
  ///
  /// 0.8.0 恢复 TV 版：0.2.26 曾在此**统一强制返回 standard**，
  /// 导致电视设备即使被原生层识别为 television，也拿不到遥控布局
  /// （侧边导航、焦点主题、电视网格全部失效）。现在恢复为读取真实配置，
  /// 未配置时默认 `auto`，由 `AppDevice.detect()` 的结果决定是否电视布局。
  String get displayMode {
    final value = _configurationError == null ? _string('displayMode') : null;
    return {'auto', 'television', 'standard'}.contains(value) ? value! : 'auto';
  }

  /// 已存储的「界面模式」原始值（与 [displayMode] 相同，保留旧调用点）。
  String get storedDisplayMode => displayMode;

  String get themeMode {
    final value = _configurationError == null ? _string('themeMode') : null;
    return {'light', 'dark', 'system'}.contains(value) ? value! : 'system';
  }

  bool get autoExport => !locked && (_bool('autoExport') ?? false);
  bool get exportPosters => !locked && (_bool('exportPosters') ?? false);

  /// 剧库自动更新开关（默认开启）。
  ///
  /// 关闭后后台不再定时发起站源更新，用户仍可在「站源管理」里手动更新。
  bool get autoUpdateCatalog => !locked && (_bool('autoUpdateCatalog') ?? true);

  /// 移动网络下是否自动播放（0.7.3，`XQ-0107`）。
  ///
  /// 默认 **false**（用户明确要求：用流量时不自动播放）。
  /// 关闭时首页刷到新剧只加载首帧，需用户点一下才开始播；Wi-Fi / 有线不受影响。
  bool get autoPlayOnMobile => !locked && (_bool('autoPlayOnMobile') ?? false);

  /// 电视兼容模式（0.8.3）：强制走**软件解码**。
  ///
  /// 背景：部分电视盒子 / 投影仪的硬件解码器（MediaCodec）不完整，
  /// libmpv 用 `hwdec=auto-safe` 时会"有声音没画面""绿屏""纯黑"，
  /// 且应用侧拿不到任何错误——`playing` 是 true，只是出不来帧。
  /// 打开后播放器改用 `hwdec=no`（纯 CPU 解码），代价是 4K 会更吃性能，
  /// 1080p 短剧基本无感。
  ///
  /// 默认关闭：正常设备用硬解更省电、更流畅。
  /// 播放页还有一层自动降级（连续两次拿不到首帧时自动切软解），
  /// 这里只是给用户一个"手动强制"的开关。
  bool get tvCompatMode => !locked && (_bool(_key('tvCompatMode')) ?? false);

  /// 弹幕开关（0.8.11）：默认开启。
  ///
  /// 只有红果的剧集有弹幕（播放计划里带 `danmakuId`），其余站源开关无效、
  /// 入口也不显示。关掉后不再发起弹幕请求。
  bool get danmakuEnabled => !locked && (_bool(_key('danmakuEnabled')) ?? true);
  String get source {
    if (locked) return '';
    final value = _string(_key('source')) ?? '';
    return sources.any((site) => site.id == value)
        ? value
        : sources.firstOrNull?.id ?? '';
  }

  DownloadPreferences get downloadPreferences {
    if (locked) return const DownloadPreferences();
    try {
      return DownloadPreferences.fromJson(
        jsonDecode(_string(_key('downloadPreferences')) ?? '{}')
            as Map<String, dynamic>,
      );
    } catch (_) {
      return const DownloadPreferences();
    }
  }

  PlaybackPreferences get playbackPreferences {
    if (locked) return const PlaybackPreferences();
    try {
      return PlaybackPreferences.fromJson(
        jsonDecode(_string(_key('playback')) ?? '{}') as Map<String, dynamic>,
      );
    } catch (_) {
      return const PlaybackPreferences();
    }
  }

  /// 播放预缓存偏好（0.8.12）：预缓存集数与磁盘缓存上限。
  ///
  /// 与 `playback` 分开存：播放偏好是"每集都用"的即时设置，
  /// 这里是"后台跑"的缓存策略，备份 / 迁移时也更方便单独处理。
  PlaybackCachePreferences get playbackCachePreferences {
    if (locked) return const PlaybackCachePreferences();
    try {
      return PlaybackCachePreferences.fromJson(
        jsonDecode(_string(_key('precache')) ?? '{}') as Map<String, dynamic>,
      );
    } catch (_) {
      return const PlaybackCachePreferences();
    }
  }

  CatalogView get catalogView {
    if (locked) return const CatalogView();
    try {
      return CatalogView.fromJson(
        Map<String, dynamic>.from(
          jsonDecode(_string(_key('catalogView')) ?? '{}') as Map,
        ),
      );
    } catch (_) {
      return const CatalogView();
    }
  }

  /// 发现页顶部「分类分栏」要展示哪些分类（0.8.38）。
  ///
  /// 存的是**分类展示名**（如「真人剧」「都市」），不是上游 id：同一个名字
  /// 在不同站源下 id 不一样，而首页分栏本来就是按名字跨源聚合的。
  /// 空列表 = 用户没配过，交给界面自动随机挑几个。
  List<String> get discoverSections {
    if (locked) return const [];
    try {
      return (jsonDecode(_string(_key('discoverSections')) ?? '[]') as List)
          .whereType<String>()
          .map((name) => name.trim())
          .where((name) => name.isNotEmpty)
          .toSet()
          .take(12)
          .toList();
    } catch (_) {
      return const [];
    }
  }

  Future<void> setDiscoverSections(List<String> value) => _setting(
    _key('discoverSections'),
    jsonEncode(
      value
          .map((name) => name.trim())
          .where((n) => n.isNotEmpty)
          .toSet()
          .toList(),
    ),
  );

  String get _recentSearchesKey => _key('recentSearches.${sourceScope.id}');

  List<String> get recentSearches {
    if (locked) return const [];
    try {
      final scoped = _string(_recentSearchesKey);
      // 老存档的合并历史只归普通作用域，黑洞不继承，避免串话。
      final raw =
          scoped ??
          (sourceScope == SourceScope.normal
              ? _string(_key('recentSearches'))
              : null);
      return (jsonDecode(raw ?? '[]') as List)
          .whereType<String>()
          .take(20)
          .toList();
    } catch (_) {
      return const [];
    }
  }

  Future<void> setCatalogView(CatalogView value) =>
      _setting(_key('catalogView'), jsonEncode(value.toJson()));

  Future<void> setCatalogSource(String source, {required bool allSources}) {
    final epoch = _epoch;
    return _queue(() async {
      if (!allowsSource(source) || epoch != _epoch) {
        throw StateError('当前用户没有此站源权限');
      }
      final view = catalogView;
      // 值没变就不写盘、不通知（0.9.2）：切站源时会连带调到这里，
      // 重复写整份快照只会白白拖慢界面。
      if (this.source == source && view.allSources == allSources) return;
      await _commit({
        _key('source'): source,
        _key('catalogView'): jsonEncode(
          view.copyWith(allSources: allSources).toJson(),
        ),
      });
      _notify();
    });
  }

  /// 多选站源列表（启用多选模式时生效）。
  ///
  /// 返回空列表表示未启用多选（按单一 `source` 浏览）。
  List<String> get multiSources {
    if (locked) return const [];
    try {
      return (jsonDecode(_string(_key('multiSources')) ?? '[]') as List)
          .whereType<String>()
          .where(allowsSource)
          .where(isSourceVisible)
          .toList();
    } catch (_) {
      return const [];
    }
  }

  /// 保存多选站源；传空列表表示关闭多选（回到单一站源）。
  Future<void> setMultiSources(List<String> sources) {
    final epoch = _epoch;
    final selected = sources
        .where(allowsSource)
        .where(isSourceVisible)
        .toSet()
        .toList();
    final current = multiSources;
    // 没变化就不写（0.9.2）：切换作用域/站源时会连续调好几次，
    // 每次都重写整份快照是切换卡顿的主要来源之一。
    if (selected.length == current.length &&
        selected.toSet().containsAll(current)) {
      return Future.value();
    }
    return _queue(() async {
      if (epoch != _epoch) throw StateError('当前用户没有此站源权限');
      await _commit({_key('multiSources'): jsonEncode(selected)});
      _notify();
    });
  }

  Future<void> rememberSearch(String text) {
    final query = text.trim();
    if (query.isEmpty || query.runes.length > 80) return Future.value();
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      final entries = [
        query,
        ...recentSearches.where(
          (entry) => normalizedSearchText(entry) != normalizedSearchText(query),
        ),
      ].take(20).toList();
      await _commit({_recentSearchesKey: jsonEncode(entries)});
      _notify();
    });
  }

  Future<void> clearRecentSearches() => _setting(_recentSearchesKey, '[]');

  /// 搜索方式：'local' 仅搜索本地缓存（分片索引/本地剧库）、不联网，
  /// 'remote' 远程优先（分片大站源远程失败时降级本地分片索引并提示）。
  /// 默认本地；已存选择不覆盖（存了 'remote' 的老用户保持远程）。
  String get searchMode {
    if (locked) return 'local';
    return _string(_key('searchMode')) == 'remote' ? 'remote' : 'local';
  }

  Future<void> setSearchMode(String value) =>
      _setting(_key('searchMode'), value == 'local' ? 'local' : 'remote');

  Future<void> _commit(
    Map<String, Object> changes, {
    Iterable<String> remove = const [],
    bool replace = false,
    bool trackSync = true,
    bool syncUrgent = true,
    Set<String> clearSyncProgress = const {},
    Map<String, Drama>? syncFavorites,
    Map<String, FollowState>? syncStates,
    Map<String, WatchEntry>? syncHistory,
  }) async {
    final snapshot = _snapshot;
    if (snapshot == null) throw StateError('请先恢复本地配置');
    final values = replace ? <String, Object>{} : snapshot.values;
    for (final key in remove) {
      values.remove(key);
    }
    values.addAll(changes);
    // 0.10.5 迁移落盘：老存档没有 followDramas 键时，首次写入把内存里
    // 已迁好的追剧名单 + 收藏一并带上，避免下次加载把新进默认夹的
    // 收藏又迁进追剧。replace（备份恢复）由 _installBackup 显式写键。
    if (!replace && !values.containsKey(_key('followDramas'))) {
      values[_key('followDramas')] = jsonEncode(
        _followList.values.map((entry) => entry.toJson()).toList(),
      );
      values.putIfAbsent(
        _key('favorites'),
        () => jsonEncode(
          _favorites.values.map((entry) => entry.toJson()).toList(),
        ),
      );
      values.putIfAbsent(
        _key('favoriteFolderAssignments'),
        () => _encodeFolderAssignments(_favoriteFolderAssignments),
      );
    }
    if (trackSync && !replace) {
      _trackLanChanges(
        values,
        keys: {...changes.keys, ...remove},
        clearProgress: clearSyncProgress,
        knownFavorites: syncFavorites,
        knownStates: syncStates,
        knownHistory: syncHistory,
      );
    }
    values.putIfAbsent(
      'profiles',
      () => jsonEncode(_profiles.map((profile) => profile.toJson()).toList()),
    );
    values.putIfAbsent('activeProfile', () => _current);
    try {
      await snapshot.commit(values);
      if (trackSync &&
          !replace &&
          {...changes.keys, ...remove}.any(
            (key) =>
                key == _key('followDramas') ||
                key == _key('history') ||
                key == _key('followStates'),
          )) {
        _lanRevision++;
        if (syncUrgent) _lanUrgentRevision++;
      }
    } on SnapshotRecoveryRequired catch (error) {
      _block(error.toString());
      _notify();
      rethrow;
    }
  }

  Future<void> _setting(String key, Object value, {bool admin = false}) {
    final epoch = _epoch;
    return _queue(() async {
      if (admin) _requireAdmin();
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      await _commit({key: value});
      _notify();
    });
  }

  Future<void> setExportPosters(bool value) =>
      _setting('exportPosters', value, admin: true);
  Future<void> setAutoExport(bool value) =>
      _setting('autoExport', value, admin: true);
  Future<void> setAutoUpdateCatalog(bool value) =>
      _setting('autoUpdateCatalog', value, admin: true);
  Future<void> setAutoPlayOnMobile(bool value) =>
      _setting('autoPlayOnMobile', value);

  /// 电视兼容模式开关（0.8.3）。
  Future<void> setTvCompatMode(bool value) =>
      _setting(_key('tvCompatMode'), value);

  /// 弹幕开关（0.8.11）。
  Future<void> setDanmakuEnabled(bool value) =>
      _setting(_key('danmakuEnabled'), value);

  /// 切换站源作用域（0.9.0）：普通 ↔ 黑洞，可反复切换。
  ///
  /// 切进黑洞时把 [scopeUnlocked] 一起落盘（口令校验由调用方先做），
  /// 切回普通只改作用域、不动解锁位 —— 下次再切进来就不用重输口令。
  /// 0.9.2：作用域与解锁位合并成**一次**快照提交、一次通知，避免切换卡顿。
  Future<void> setSourceScope(SourceScope scope) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      if (scope == sourceScope &&
          (scope != SourceScope.blackhole || scopeUnlocked)) {
        return;
      }
      await _commit({
        _key('sourceScope'): scope.id,
        if (scope == SourceScope.blackhole) _key('scopeUnlocked'): true,
      });
      _notify();
    });
  }

  /// 一次性落盘作用域 + 站源选择（0.9.2 性能修复）。
  ///
  /// 切换普通 / 黑洞时原来要依次写 `sourceScope`、`scopeUnlocked`、
  /// `multiSources`、`source`、`catalogView` 五份键 —— 每次都整份快照
  /// `jsonEncode` + 走平台通道 + `notifyListeners()`，界面跟着整页重建
  /// 五次，低端机上肉眼可见地卡。这里合并成一次提交、一次通知。
  Future<void> setScopeAndSources({
    required SourceScope scope,
    required String source,
    List<String> multiSources = const [],
    bool allSources = false,
  }) {
    final epoch = _epoch;
    final selected = multiSources.where(allowsSource).toSet().toList();
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户已变更，请重试');
      if (!allowsSource(source)) throw StateError('当前用户没有此站源权限');
      await _commit({
        _key('sourceScope'): scope.id,
        if (scope == SourceScope.blackhole) _key('scopeUnlocked'): true,
        _key('source'): source,
        _key('multiSources'): jsonEncode(selected),
        _key('catalogView'): jsonEncode(
          catalogView.copyWith(allSources: allSources).toJson(),
        ),
      });
      _notify();
    });
  }

  /// 用口令解锁黑洞站源并切过去（0.8.16 / 0.9.0）：口令对了才落盘。
  ///
  /// 只是挡住误触，不是权限判定 —— 和 [allowsSource] 无关，
  /// 所以历史 / 已下载里的黑洞剧集一直都能播。
  /// 返回是否解开（口令错 = false，作用域不动）。
  Future<bool> unlockBlackhole(String password) async {
    if (password.trim() != SourceSite.blackholePassword) return false;
    await setSourceScope(SourceScope.blackhole);
    return true;
  }

  /// 已废弃（0.9.0）：保留给旧调用方，语义是"切到普通 / 黑洞"。
  ///
  /// 注意 `true` = 黑洞**不检查口令**，只供内部迁移与测试使用；
  /// 用户入口必须走 [unlockBlackhole]。
  Future<void> setBlackholeEnabled(bool value) =>
      setSourceScope(value ? SourceScope.blackhole : SourceScope.normal);
  Future<void> setHideVip(bool value) => _setting(_key('hideVip'), value);
  Future<void> setSource(String value) {
    if (!allowsSource(value)) return Future.error(StateError('当前用户没有此站源权限'));
    return _setting(_key('source'), value);
  }

  Future<void> setDisplayMode(String value) =>
      {'auto', 'television', 'standard'}.contains(value)
      ? _setting('displayMode', value)
      : Future.value();
  Future<void> setThemeMode(String value) =>
      {'light', 'dark', 'system'}.contains(value)
      ? _setting('themeMode', value)
      : Future.value();
  Future<void> setPlaybackPreferences(PlaybackPreferences value) {
    PlaybackPreferences.fromJson(value.toJson());
    return _setting(_key('playback'), jsonEncode(value.toJson()));
  }

  /// 播放预缓存偏好（0.8.12）。
  Future<void> setPlaybackCachePreferences(PlaybackCachePreferences value) {
    PlaybackCachePreferences.fromJson(value.toJson());
    return _setting(_key('precache'), jsonEncode(value.toJson()));
  }

  Future<void> setDownloadPreferences(DownloadPreferences value) {
    DownloadPreferences.fromJson(value.toJson());
    return _setting(_key('downloadPreferences'), jsonEncode(value.toJson()));
  }

  String _encodeFavoriteFolders(List<FavoriteFolder> folders) =>
      jsonEncode(folders.map((folder) => folder.toJson()).toList());

  String _encodeFolderAssignments(Map<String, String> assignments) =>
      jsonEncode({
        for (final entry in assignments.entries)
          if (entry.value != FavoriteFolder.defaultId) entry.key: entry.value,
      });

  void _checkFolderName(String name, {String? exceptId}) {
    if (name == FavoriteFolder.defaultFolder.name ||
        _favoriteFolders.any(
          (folder) =>
              folder.id != exceptId &&
              folder.name.toLowerCase() == name.toLowerCase(),
        )) {
      throw StateError('已有同名收藏夹');
    }
  }

  Future<FavoriteFolder> createFavoriteFolder(String name) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) throw StateError('当前用户不可用');
      final valid = FavoriteFolder.validateName(name);
      _checkFolderName(valid);
      if (_favoriteFolders.length >= FavoriteFolder.maxFolders) {
        throw StateError('收藏夹数量已达上限');
      }
      final now = DateTime.now().microsecondsSinceEpoch;
      final folder = FavoriteFolder(
        id: 'folder-$now',
        name: valid,
        createdAt: now,
      );
      await _commit({
        _key('favoriteFolders'): _encodeFavoriteFolders([
          ..._favoriteFolders,
          folder,
        ]),
      });
      _loadLibrary();
      _notify();
      return folder;
    });
  }

  Future<void> renameFavoriteFolder(String id, String name) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      if (id == FavoriteFolder.defaultId) {
        throw StateError('默认收藏不能改名');
      }
      final valid = FavoriteFolder.validateName(name);
      _checkFolderName(valid, exceptId: id);
      final folders = [
        for (final folder in _favoriteFolders)
          if (folder.id == id)
            FavoriteFolder(
              id: folder.id,
              name: valid,
              createdAt: folder.createdAt,
            )
          else
            folder,
      ];
      if (folders.length != _favoriteFolders.length ||
          !_favoriteFolders.any((folder) => folder.id == id)) {
        throw StateError('收藏夹不存在');
      }
      await _commit({_key('favoriteFolders'): _encodeFavoriteFolders(folders)});
      _loadLibrary();
      _notify();
    });
  }

  Future<void> deleteFavoriteFolder(String id) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      if (id == FavoriteFolder.defaultId) {
        throw StateError('默认收藏不能删除');
      }
      if (!_favoriteFolders.any((folder) => folder.id == id)) {
        throw StateError('收藏夹不存在');
      }
      final assignments = Map.of(_favoriteFolderAssignments)
        ..removeWhere((_, folderId) => folderId == id);
      await _commit({
        _key('favoriteFolders'): _encodeFavoriteFolders(
          _favoriteFolders.where((folder) => folder.id != id).toList(),
        ),
        _key('favoriteFolderAssignments'): _encodeFolderAssignments(
          assignments,
        ),
      });
      _loadLibrary();
      _notify();
    });
  }

  Future<void> moveFavorite(String dramaId, String folderId) {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      if (!_favorites.containsKey(dramaId)) throw StateError('该剧不在收藏中');
      if (folderId != FavoriteFolder.defaultId &&
          !_favoriteFolders.any((folder) => folder.id == folderId)) {
        throw StateError('收藏夹不存在');
      }
      final assignments = Map.of(_favoriteFolderAssignments);
      if (folderId == FavoriteFolder.defaultId) {
        assignments.remove(dramaId);
      } else {
        assignments[dramaId] = folderId;
      }
      await _commit({
        _key('favoriteFolderAssignments'): _encodeFolderAssignments(
          assignments,
        ),
      });
      _loadLibrary();
      _notify();
    });
  }

  Future<int> moveFavorites(Iterable<String> dramaIds, String folderId) {
    final epoch = _epoch;
    final ids = dramaIds.toSet();
    return _queue(() async {
      if (locked || epoch != _epoch) return 0;
      if (folderId != FavoriteFolder.defaultId &&
          !_favoriteFolders.any((folder) => folder.id == folderId)) {
        throw StateError('收藏夹不存在');
      }
      final targets = ids.where(_favorites.containsKey).toList();
      if (targets.isEmpty) return 0;
      final assignments = Map.of(_favoriteFolderAssignments);
      for (final id in targets) {
        if (folderId == FavoriteFolder.defaultId) {
          assignments.remove(id);
        } else {
          assignments[id] = folderId;
        }
      }
      await _commit({
        _key('favoriteFolderAssignments'): _encodeFolderAssignments(
          assignments,
        ),
      });
      _loadLibrary();
      _notify();
      return targets.length;
    });
  }

  Future<int> removeFavorites(Iterable<String> dramaIds) {
    final epoch = _epoch;
    final ids = dramaIds.toSet();
    return _queue(() async {
      if (locked || epoch != _epoch) return 0;
      final targets = ids.where(_favorites.containsKey).toList();
      if (targets.isEmpty) return 0;
      final entries = Map.of(_favorites);
      final assignments = Map.of(_favoriteFolderAssignments);
      for (final id in targets) {
        entries.remove(id);
        assignments.remove(id);
      }
      await _commit({
        _key('favorites'): jsonEncode(
          entries.values.map((entry) => entry.toJson()).toList(),
        ),
        _key('favoriteFolderAssignments'): _encodeFolderAssignments(
          assignments,
        ),
      });
      _loadLibrary();
      _notify();
      return targets.length;
    });
  }

  /// 收藏开关（0.10.5 起只管收藏，与追剧互不影响）。
  Future<void> toggleFavorite(Drama drama, {String? folderId}) {
    final epoch = _epoch;
    return _queue(() async {
      if (!allowsSource(drama.source) || epoch != _epoch) return;
      final entries = Map.of(_favorites);
      final assignments = Map.of(_favoriteFolderAssignments);
      if (entries.containsKey(drama.id)) {
        entries.remove(drama.id);
        assignments.remove(drama.id);
      } else {
        if (entries.length >= 20000) throw StateError('收藏数量已达上限，请先整理收藏');
        if (folderId != null &&
            folderId != FavoriteFolder.defaultId &&
            !_favoriteFolders.any((folder) => folder.id == folderId)) {
          throw StateError('收藏夹不存在');
        }
        entries[drama.id] = drama;
        if (folderId != null && folderId != FavoriteFolder.defaultId) {
          assignments[drama.id] = folderId;
        }
      }
      await _commit({
        _key('favorites'): jsonEncode(
          entries.values.map((entry) => entry.toJson()).toList(),
        ),
        _key('favoriteFolderAssignments'): _encodeFolderAssignments(
          assignments,
        ),
      });
      _loadLibrary();
      _notify();
    });
  }

  /// 追剧开关（0.10.5 独立名单）：已收藏的也可以追剧，取消追剧不动收藏。
  Future<void> toggleFollow(Drama drama) {
    final epoch = _epoch;
    return _queue(() async {
      if (!allowsSource(drama.source) || epoch != _epoch) return;
      final entries = Map.of(_followList);
      final states = Map.of(_followStates);
      if (entries.containsKey(drama.id)) {
        entries.remove(drama.id);
        states.remove(drama.id);
      } else {
        if (entries.length >= 20000) throw StateError('追剧数量已达上限，请先整理追剧');
        entries[drama.id] = drama;
        states[drama.id] = FollowState.initial(drama, _history[drama.id]);
      }
      await _commit({
        _key('followDramas'): jsonEncode(
          entries.values.map((entry) => entry.toJson()).toList(),
        ),
        _key('followStates'): _encodeFollowStates(states),
      });
      _loadLibrary();
      _notify();
    });
  }

  String _encodeFollowStates(Map<String, FollowState> states) => jsonEncode({
    for (final entry in states.entries) entry.key: entry.value.toJson(),
  });

  Future<void> setFollowStatus(Drama drama, FollowStatus status) {
    final epoch = _epoch;
    return _queue(() async {
      if (!allowsSource(drama.source) || epoch != _epoch) return;
      if (!_followList.containsKey(drama.id) && _followList.length >= 20000) {
        throw StateError('追剧数量已达上限，请先整理追剧');
      }
      final current = _followList[drama.id]?.merge(drama) ?? drama;
      final entries = Map.of(_followList)..[drama.id] = current;
      final state =
          (_followStates[drama.id] ??
                  FollowState.initial(current, _history[drama.id]))
              .observe(current)
              .withStatus(status);
      final states = Map.of(_followStates)..[drama.id] = state;
      await _commit({
        _key('followDramas'): jsonEncode(
          entries.values.map((entry) => entry.toJson()).toList(),
        ),
        _key('followStates'): _encodeFollowStates(states),
      });
      _loadLibrary();
      _notify();
    });
  }

  Future<void> markUpdatesRead(String id) {
    final epoch = _epoch;
    return _queue(() async {
      if (!isFollowing(id) || epoch != _epoch) return;
      final states = Map.of(_followStates)
        ..[id] = _followStates[id]!.markRead();
      await _commit({_key('followStates'): _encodeFollowStates(states)});
      _loadLibrary();
      _notify();
    });
  }

  Future<void> saveWatch(WatchEntry entry) {
    final epoch = _epoch;
    return _queue(() async {
      if (!allowsSource(entry.drama.source) || epoch != _epoch) return;
      final previousEntry = _history[entry.drama.id];
      final previous = previousEntry?.drama;
      final current = previous == null
          ? entry
          : WatchEntry(
              drama: previous.merge(entry.drama),
              episode: entry.episode,
              position: entry.position,
              duration: entry.duration,
              updatedAt: entry.updatedAt,
            );
      final entries = Map.of(_history)..[entry.drama.id] = current;
      final sorted = entries.values.toList()
        ..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
      final written = {for (final row in sorted.take(300)) row.drama.id: row};
      final following = _followStates[entry.drama.id];
      final states = Map.of(_followStates);
      final favorites = Map.of(_followList);
      if (following != null) {
        states[entry.drama.id] = following.afterPlayback(current);
        favorites[entry.drama.id] = favorites[entry.drama.id]!.merge(
          current.drama,
        );
      }
      await _commit(
        {
          _key('history'): jsonEncode(
            sorted.take(300).map((entry) => entry.toJson()).toList(),
          ),
          if (following != null) ...{
            _key('followStates'): _encodeFollowStates(states),
            _key('followDramas'): jsonEncode(
              favorites.values.map((entry) => entry.toJson()).toList(),
            ),
          },
        },
        syncUrgent: false,
        syncFavorites: favorites,
        syncStates: states,
        syncHistory: written,
      );
      // 0.9.3：直接同步内存态，**不再 `_loadLibrary()` 整库重解析**。
      //
      // 播放时 `vertical_feed_screen` 每 5 秒存一次进度，以前每次都要把
      // 全部历史 / 收藏 / 追剧状态从 JSON 重新解析一遍（收藏上限两万条），
      // 再 `notifyListeners()` 让整个应用重建 —— 用户感知就是"看着看着
      // 卡一下"，切集、弹幕加载撞上这一拍更明显。
      _history
        ..clear()
        ..addAll(written);
      if (following != null) {
        _followStates[entry.drama.id] = states[entry.drama.id]!;
        _followList[entry.drama.id] = favorites[entry.drama.id]!;
      }
      _lanDocumentCache = null;
      // 纯进度更新（每 5 秒一次）不通知界面：最近观看里的进度条在切到该页时
      // 自然会重算。只有新进一条记录、换集、或隔了很久重新开始看（updatedAt
      // 变化会影响「最近观看」的排序）才通知。
      final changed =
          previousEntry == null ||
          previousEntry.episode != current.episode ||
          entry.updatedAt.difference(previousEntry.updatedAt).inSeconds >= 30;
      if (changed) _notify();
    });
  }

  WatchEntry? mediaWatched(String id) {
    if (!canDownload) return null;
    try {
      final data = jsonDecode(_string(_key('mediaHistory')) ?? '{}') as Map;
      final entry = data[id] == null
          ? null
          : WatchEntry.fromJson(Map<String, dynamic>.from(data[id] as Map));
      return entry != null && allowsSource(entry.drama.source) ? entry : null;
    } catch (_) {
      return null;
    }
  }

  Future<void> saveMediaWatch(String id, WatchEntry entry) {
    final epoch = _epoch;
    return _queue(() async {
      if (!canDownload ||
          !allowsSource(entry.drama.source) ||
          epoch != _epoch) {
        return;
      }
      final data = jsonDecode(_string(_key('mediaHistory')) ?? '{}') as Map;
      data.remove(id);
      data[id] = entry.toJson();
      while (data.length > 300) {
        data.remove(data.keys.first);
      }
      await _commit({_key('mediaHistory'): jsonEncode(data)});
    });
  }

  Future<void> clearHistory() {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      await _commit(
        {},
        remove: [_key('history')],
        clearSyncProgress: {..._history.keys, ...lanDocument.records.keys},
      );
      _loadLibrary();
      _notify();
    });
  }

  /// 只清当前作用域（普通 / 黑洞）的观看历史，另一侧保留。
  Future<void> clearHistoryInScope() {
    final epoch = _epoch;
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      final kept =
          _history.values
              .where((entry) => !visibleInCurrentScope(entry.drama.source))
              .toList()
            ..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
      final removedIds = _history.keys
          .where((id) => kept.every((entry) => entry.drama.id != id))
          .toSet();
      if (removedIds.isEmpty) return;
      await _commit({
        _key('history'): jsonEncode(
          kept.map((entry) => entry.toJson()).toList(),
        ),
      }, clearSyncProgress: removedIds);
      _loadLibrary();
      _notify();
    });
  }

  Future<void> removeHistory(String id) {
    final epoch = _epoch;
    return _queue(() async {
      if (watched(id) == null || epoch != _epoch) return;
      final entries = Map.of(_history)..remove(id);
      await _commit(
        {
          _key('history'): jsonEncode(
            entries.values.map((entry) => entry.toJson()).toList(),
          ),
        },
        clearSyncProgress: {id},
      );
      _loadLibrary();
      _notify();
    });
  }

  Future<void> refreshDrama(Drama drama) => refreshDramas([drama]);

  Future<void> refreshDramas(Iterable<Drama> dramas) {
    final epoch = _epoch;
    final updates = dramas.toList();
    return _queue(() async {
      if (locked || epoch != _epoch) return;
      final changes = <String, Object>{};
      final favorites = Map.of(_favorites);
      final follows = Map.of(_followList);
      final history = Map.of(_history);
      final states = Map.of(_followStates);
      for (final drama in updates) {
        if (!allowsSource(drama.source)) continue;
        final favorite = favorites[drama.id];
        if (favorite != null) {
          favorites[drama.id] = favorite.merge(drama);
        }
        final followed = follows[drama.id];
        if (followed != null) {
          follows[drama.id] = followed.merge(drama);
          states[drama.id] = states[drama.id]!.observe(follows[drama.id]!);
        }
        final watched = history[drama.id];
        if (watched != null) {
          history[drama.id] = WatchEntry(
            drama: watched.drama.merge(drama),
            episode: watched.episode,
            position: watched.position,
            duration: watched.duration,
            updatedAt: watched.updatedAt,
          );
        }
      }
      final favoriteJson = jsonEncode(
        favorites.values.map((entry) => entry.toJson()).toList(),
      );
      final historyJson = jsonEncode(
        history.values.map((entry) => entry.toJson()).toList(),
      );
      final statesJson = _encodeFollowStates(states);
      if (favoriteJson !=
          jsonEncode(
            _favorites.values.map((entry) => entry.toJson()).toList(),
          )) {
        changes[_key('favorites')] = favoriteJson;
      }
      final followJson = jsonEncode(
        follows.values.map((entry) => entry.toJson()).toList(),
      );
      if (followJson !=
          jsonEncode(
            _followList.values.map((entry) => entry.toJson()).toList(),
          )) {
        changes[_key('followDramas')] = followJson;
      }
      if (historyJson !=
          jsonEncode(_history.values.map((entry) => entry.toJson()).toList())) {
        changes[_key('history')] = historyJson;
      }
      if (statesJson != _encodeFollowStates(_followStates)) {
        changes[_key('followStates')] = statesJson;
      }
      if (changes.isEmpty) return;
      await _commit(
        changes,
        syncFavorites: follows,
        syncStates: states,
        syncHistory: history,
      );
      // 0.9.3：内存态直接换成刚提交的那几份，不再整库 JSON 重解析。
      _favorites
        ..clear()
        ..addAll(favorites);
      _followList
        ..clear()
        ..addAll(follows);
      _history
        ..clear()
        ..addAll(history);
      _followStates
        ..clear()
        ..addAll(states);
      _lanDocumentCache = null;
      _notify();
    });
  }

  void _requireAdmin() {
    if (locked || !profile.admin) throw StateError('仅管理员可以修改此设置');
  }

  Future<void> _checkPin(LocalProfile target, String pin) async {
    if (DateTime.now().isBefore(_retryAfter)) {
      throw StateError('密码输入过于频繁，请稍后再试');
    }
    if (!await checkProfilePin(target, pin)) {
      _failures++;
      if (_failures >= 3) {
        _retryAfter = DateTime.now().add(
          Duration(seconds: (_failures * 2).clamp(0, 30)),
        );
      }
      throw StateError('密码不正确');
    }
    _failures = 0;
  }

  Future<void> switchProfile(String id, {String pin = ''}) => _queue(() async {
    if (_configurationError != null) throw StateError('本地用户配置损坏，请先恢复');
    final target = _profiles.firstWhere((profile) => profile.id == id);
    await _checkPin(target, pin);
    await _commit({'activeProfile': id});
    _current = id;
    _locked = false;
    _loadLibrary();
    _epoch++;
    _notify();
  });
  void lock() {
    if (!profile.protected) return;
    _locked = true;
    _epoch++;
    _notify();
  }

  Future<void> saveProfile({
    String? id,
    required String name,
    required List<String> sources,
    required bool download,
    String? pin,
  }) => _queue(() async {
    _requireAdmin();
    final old = _profiles.where((profile) => profile.id == id).firstOrNull;
    final targetId = old?.id ?? randomProfileToken();
    final cleanName = name.trim();
    if (cleanName.isEmpty || cleanName.length > 40) {
      throw StateError('用户名需要 1 至 40 个字符');
    }
    if (sources.any(
      (source) => !SourceSite.knownValues.any((site) => site.id == source),
    )) {
      throw StateError('站源无效');
    }
    if (targetId != 'default' &&
        !_profiles.firstWhere((profile) => profile.admin).protected) {
      throw StateError('请先为管理员设置密码，再创建或修改其他用户');
    }
    if (old == null && _profiles.length >= 20) {
      throw StateError('最多支持 20 个本地用户');
    }
    var salt = old?.salt ?? '', hash = old?.pinHash ?? '';
    if (pin != null) {
      if (pin.isEmpty) {
        if (targetId == 'default' && _profiles.length > 1) {
          throw StateError('存在其他用户时不能取消管理员密码');
        }
        salt = '';
        hash = '';
      } else {
        if (pin.length < 6 || pin.length > 128) {
          throw StateError('密码需要 6 至 128 个字符');
        }
        salt = randomProfileToken();
        hash = await hashProfilePin(pin, salt);
      }
    }
    _requireAdmin();
    final updated = LocalProfile(
      id: targetId,
      name: cleanName,
      admin: targetId == 'default',
      sources: sources.toSet().toList(),
      download: download,
      salt: salt,
      pinHash: hash,
    );
    final profiles =
        [
          for (final profile in _profiles)
            if (profile.id != targetId) profile,
          updated,
        ]..sort(
          (a, b) => a.admin
              ? -1
              : b.admin
              ? 1
              : a.name.compareTo(b.name),
        );
    await _commit({
      'profiles': jsonEncode(
        profiles.map((profile) => profile.toJson()).toList(),
      ),
    });
    _profiles = profiles;
    _notify();
  });
  Future<void> deleteProfile(String id) => _queue(() async {
    _requireAdmin();
    if (id == 'default') throw StateError('不能删除管理员');
    final profiles = _profiles.where((profile) => profile.id != id).toList();
    await _commit({
      'profiles': jsonEncode(
        profiles.map((profile) => profile.toJson()).toList(),
      ),
    }, remove: LocalSnapshot.libraryKeys.map((key) => _key(key, id)));
    _profiles = profiles;
    _notify();
  });

  Future<String> exportBackup() async {
    await _writes.catchError((Object _) {});
    _requireAdmin();
    final content = jsonEncode({
      'schema': 1,
      'app': 'zhenguojian',
      'profiles': _profiles.map((profile) => profile.toJson()).toList(),
      'displayMode': displayMode,
      'themeMode': themeMode,
      'autoExport': autoExport,
      'exportPosters': exportPosters,
      'autoUpdateCatalog': autoUpdateCatalog,
      'autoPlayOnMobile': autoPlayOnMobile,
      'libraries': {
        for (final profile in _profiles)
          profile.id: {
            ..._backupFollowSync(profile.id),
            'history': readJsonList(_string(_key('history', profile.id))),
            // 当前用户用内存态：老存档迁移可能还没落盘，原始键仍是旧形态。
            'favorites': profile.id == _current
                ? _favorites.values.map((drama) => drama.toJson()).toList()
                : readJsonList(_string(_key('favorites', profile.id))),
            'followDramas': profile.id == _current
                ? _followList.values.map((drama) => drama.toJson()).toList()
                : readJsonList(_string(_key('followDramas', profile.id))),
            'favoriteFolders': readJsonList(
              _string(_key('favoriteFolders', profile.id)),
            ),
            'favoriteFolderAssignments': jsonDecode(
              _string(_key('favoriteFolderAssignments', profile.id)) ?? '{}',
            ),
            'followStates': jsonDecode(
              _string(_key('followStates', profile.id)) ?? '{}',
            ),
            'mediaHistory': jsonDecode(
              _string(_key('mediaHistory', profile.id)) ?? '{}',
            ),
            'source': _string(_key('source', profile.id)) ?? '',
            'hideVip': _bool(_key('hideVip', profile.id)) ?? true,
            'playback': jsonDecode(
              _string(_key('playback', profile.id)) ?? '{}',
            ),
            'downloadPreferences': jsonDecode(
              _string(_key('downloadPreferences', profile.id)) ?? '{}',
            ),
            'precache': jsonDecode(
              _string(_key('precache', profile.id)) ?? '{}',
            ),
            'catalogView': jsonDecode(
              _string(_key('catalogView', profile.id)) ?? '{}',
            ),
            'recentSearches': jsonDecode(
              _string(_key('recentSearches', profile.id)) ?? '[]',
            ),
            'discoverSections': jsonDecode(
              _string(_key('discoverSections', profile.id)) ?? '[]',
            ),
            // 0.9.0：站源作用域也要备份 —— 否则恢复备份后黑洞解锁状态
            // 和当前作用域会凭空重置，用户得重新输口令。
            // 0.9.2：老存档里只有布尔键 `blackhole`，不再按它推断作用域
            // （老用户升级后首屏默认普通站源），只用来推断已解锁位。
            'sourceScope':
                _string(_key('sourceScope', profile.id)) ??
                SourceScope.normal.id,
            'scopeUnlocked':
                _bool(_key('scopeUnlocked', profile.id)) ??
                (_bool(_key('blackhole', profile.id)) ?? false),
            // 0.9.3：彩蛋解锁位也随备份走；老备份没有这一项时按「输过口令
            // 即已触发」推断，与本地读取保持同一套兼容逻辑。
            'eggUnlocked':
                _bool(_key('eggUnlocked', profile.id)) ??
                _bool(_key('scopeUnlocked', profile.id)) ??
                (_bool(_key('blackhole', profile.id)) ?? false),
          },
      },
    });
    if (utf8.encode(content).length > 8 * 1024 * 1024) {
      throw StateError('备份超过 8 MiB 保存上限，请先整理记录；尚未写出备份文件');
    }
    validateBackup(content);
    return content;
  }

  Map<String, dynamic> validateBackup(String content) {
    if (utf8.encode(content).length > 8 * 1024 * 1024) {
      throw const FormatException('备份文件过大');
    }
    final data = jsonDecode(content) as Map<String, dynamic>;
    if (data['schema'] != 1 || data['app'] != 'zhenguojian') {
      throw const FormatException('不支持的备份格式');
    }
    final profiles = _readProfiles(data['profiles']);
    if (data.containsKey('themeMode') &&
        !{'light', 'dark', 'system'}.contains(data['themeMode'])) {
      throw const FormatException('备份主题设置无效');
    }
    final libraries = data['libraries'] as Map;
    for (final profile in profiles) {
      final library = libraries[profile.id] as Map;
      final history = library['history'] as List,
          favorites = library['favorites'] as List;
      // 老备份没有 followDramas：追剧状态挂在默认夹收藏上，恢复时迁移。
      final followDramas = library['followDramas'] as List? ?? const [];
      final media = library['mediaHistory'] as Map? ?? {};
      if (media.length > 300 ||
          history.length > 300 ||
          favorites.length > 20000 ||
          followDramas.length > 20000) {
        throw const FormatException('备份记录过多');
      }
      for (final row in [...history, ...media.values]) {
        WatchEntry.fromJson(Map<String, dynamic>.from(row as Map));
      }
      for (final row in [...favorites, ...followDramas]) {
        Drama.fromJson(Map<String, dynamic>.from(row as Map));
      }
      final states = library['followStates'] as Map? ?? {};
      final favoriteIds = favorites.map((row) => (row as Map)['id']).toSet();
      final followIds = followDramas.map((row) => (row as Map)['id']).toSet();
      _readBackupFollowSync(library);
      if (states.length > 20000 ||
          states.keys.any(
            (id) =>
                id is! String ||
                !(followIds.contains(id) ||
                    (followDramas.isEmpty && favoriteIds.contains(id))),
          )) {
        throw const FormatException('备份追剧状态无效');
      }
      for (final row in states.values) {
        FollowState.fromJson(Map<String, dynamic>.from(row as Map));
      }
      final folders = library['favoriteFolders'] as List? ?? [];
      if (folders.length > FavoriteFolder.maxFolders) {
        throw const FormatException('备份收藏夹过多');
      }
      final folderIds = <String>{};
      for (final row in folders) {
        final folder = FavoriteFolder.fromJson(
          Map<String, dynamic>.from(row as Map),
        );
        if (!folderIds.add(folder.id)) {
          throw const FormatException('备份收藏夹无效');
        }
      }
      final assignments = library['favoriteFolderAssignments'] as Map? ?? {};
      if (assignments.length > 20000 ||
          assignments.entries.any(
            (entry) =>
                entry.key is! String ||
                !favoriteIds.contains(entry.key) ||
                entry.value is! String ||
                !folderIds.contains(entry.value),
          )) {
        throw const FormatException('备份收藏夹归属无效');
      }
      if (library['hideVip'] is! bool || library['source'] is! String) {
        throw const FormatException('备份设置无效');
      }
      PlaybackPreferences.fromJson(
        Map<String, dynamic>.from(library['playback'] as Map? ?? {}),
      );
      // 0.8.12：预缓存偏好也要过一遍校验，坏值直接拒掉整份备份。
      PlaybackCachePreferences.fromJson(
        Map<String, dynamic>.from(library['precache'] as Map? ?? {}),
      );
      DownloadPreferences.fromJson(
        Map<String, dynamic>.from(library['downloadPreferences'] as Map? ?? {}),
      );
      CatalogView.fromJson(
        Map<String, dynamic>.from(library['catalogView'] as Map? ?? {}),
      );
      final searches = library['recentSearches'] as List? ?? [];
      if (searches.length > 20 ||
          searches.any(
            (value) => value is! String || value.runes.length > 80,
          )) {
        throw const FormatException('备份搜索记录无效');
      }
    }
    return data;
  }

  Future<void> _installBackup(Map<String, dynamic> data) async {
    final profiles = _readProfiles(data['profiles']);
    final values = <String, Object>{
      'profiles': jsonEncode(
        profiles.map((profile) => profile.toJson()).toList(),
      ),
      'activeProfile': profiles.firstWhere((profile) => profile.admin).id,
      'displayMode':
          {'auto', 'television', 'standard'}.contains(data['displayMode'])
          ? data['displayMode'] as String
          : 'auto',
      'themeMode': data['themeMode'] as String? ?? themeMode,
      'autoExport': data['autoExport'] == true,
      'exportPosters': data['exportPosters'] == true,
      'autoUpdateCatalog': data['autoUpdateCatalog'] != false,
      'autoPlayOnMobile': data['autoPlayOnMobile'] == true,
    };
    final libraries = data['libraries'] as Map;
    for (final profile in profiles) {
      final library = libraries[profile.id] as Map;
      final syncRecords = _readBackupFollowSync(library);
      // 老备份无 followDramas：默认夹（无 assignment）收藏迁入追剧名单。
      var backupFavorites = library['favorites'] as List;
      var backupFollows = library['followDramas'] as List?;
      if (backupFollows == null) {
        final assignments = library['favoriteFolderAssignments'] as Map? ?? {};
        backupFollows = backupFavorites
            .where(
              (row) =>
                  assignments[(row as Map)['id']] == null ||
                  assignments[row['id']] == FavoriteFolder.defaultId,
            )
            .toList();
        final followIds = backupFollows
            .map((row) => (row as Map)['id'])
            .toSet();
        backupFavorites = backupFavorites
            .where((row) => !followIds.contains((row as Map)['id']))
            .toList();
      }
      values.addAll({
        if (syncRecords != null)
          _key('lanRecords', profile.id): jsonEncode(
            LanDocument(replica: lanID(), records: syncRecords).toJson(),
          ),
        _key('history', profile.id): jsonEncode(library['history']),
        _key('favorites', profile.id): jsonEncode(backupFavorites),
        _key('followDramas', profile.id): jsonEncode(backupFollows),
        _key('favoriteFolders', profile.id): jsonEncode(
          library['favoriteFolders'] ?? [],
        ),
        _key('favoriteFolderAssignments', profile.id): jsonEncode(
          library['favoriteFolderAssignments'] ?? {},
        ),
        _key('followStates', profile.id): jsonEncode(
          library['followStates'] ?? {},
        ),
        _key('mediaHistory', profile.id): jsonEncode(
          library['mediaHistory'] ?? {},
        ),
        _key('source', profile.id): library['source'] as String,
        _key('hideVip', profile.id): library['hideVip'] as bool,
        _key('playback', profile.id): jsonEncode(library['playback'] ?? {}),
        _key('downloadPreferences', profile.id): jsonEncode(
          library['downloadPreferences'] ?? {},
        ),
        _key('precache', profile.id): jsonEncode(library['precache'] ?? {}),
        _key('catalogView', profile.id): jsonEncode(
          library['catalogView'] ?? {},
        ),
        _key('recentSearches', profile.id): jsonEncode(
          library['recentSearches'] ?? [],
        ),
        _key('discoverSections', profile.id): jsonEncode(
          library['discoverSections'] ?? [],
        ),
        // 0.9.0 站源作用域：老备份里没有这两项，缺省按「普通 + 未解锁」恢复，
        // 和 0.9.0 的默认行为一致。0.9.2 起旧布尔 `blackhole: true` 也不再
        // 把首屏带进黑洞，只视为「以前解锁过」（下次手动切进黑洞免口令）。
        _key('sourceScope', profile.id): SourceScope.parse(
          library['sourceScope'] as String?,
        ).id,
        _key('scopeUnlocked', profile.id):
            library['scopeUnlocked'] == true || library['blackhole'] == true,
        // 0.9.3：彩蛋解锁位；老备份缺这一项时按「已输过口令」兼容。
        _key('eggUnlocked', profile.id):
            library['eggUnlocked'] == true ||
            library['scopeUnlocked'] == true ||
            library['blackhole'] == true,
      });
    }
    await _commit(values, replace: true);
    _profiles = profiles;
    _current = profiles.firstWhere((profile) => profile.admin).id;
    _configurationError = null;
    _locked = profile.protected;
    _loadLibrary();
    _epoch++;
    _notify();
  }

  Future<void> importBackup(String content) => _queue(() async {
    _requireAdmin();
    await _installBackup(validateBackup(content));
  });

  Future<void> recoverBackup(String content, {required String pin}) =>
      _queue(() async {
        if (_configurationError == null) throw StateError('请从设置中恢复备份');
        final data = validateBackup(content);
        LocalProfile? originalAdmin;
        try {
          final raw = preferences.getString(LocalSnapshot.storageKey);
          final values = raw == null
              ? null
              : (jsonDecode(raw) as Map)['values'] as Map;
          final records =
              jsonDecode(
                    (values?['profiles'] as String?) ??
                        preferences.getString('profiles') ??
                        '[]',
                  )
                  as List;
          for (final row in records) {
            if (row is Map && row['admin'] == true) {
              originalAdmin = LocalProfile.fromJson(
                Map<String, dynamic>.from(row),
              );
            }
          }
        } catch (_) {}
        final backupAdmin = _readProfiles(
          data['profiles'],
        ).firstWhere((profile) => profile.admin);
        final verifier = originalAdmin?.protected == true
            ? originalAdmin!
            : backupAdmin;
        if (!verifier.protected) throw StateError('无法验证管理员身份，请使用包含管理员密码的备份恢复');
        await _checkPin(verifier, pin);
        _snapshot ??= LocalSnapshot.empty(preferences);
        await _installBackup(data);
      });

  String exportRecoveryData() {
    if (_configurationError == null) throw StateError('请从设置中导出备份');
    return jsonEncode({
      'app': 'zhenguojian',
      'recovery': true,
      'values': {
        for (final key in preferences.getKeys())
          if (LocalSnapshot.owns(key) || key == LocalSnapshot.storageKey)
            key: preferences.get(key),
      },
    });
  }

  Future<void> reload() => _queue(() async {
    final previousProfiles = _configurationError == null
        ? _string('profiles')
        : null;
    final previousId = _current;
    final previousLocked = locked;
    await preferences.reload();
    _initialize();
    if (_configurationError == null &&
        previousProfiles == _string('profiles') &&
        previousId == _current) {
      _locked = previousLocked;
    } else {
      _epoch++;
    }
    _notify();
  });

  Future<T> _queue<T>(Future<T> Function() action) {
    final result = _writes.catchError((Object _) {}).then((_) => action());
    _writes = result.then<void>((_) {}, onError: (Object _) {});
    return result;
  }

  @override
  void dispose() {
    _disposed = true;
    super.dispose();
  }
}
