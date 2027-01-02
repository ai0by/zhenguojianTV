import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:flutter/material.dart';

import 'about_credit.dart';
import 'app_bottom_navigation.dart';
import 'app_layout.dart';
import 'catalog_browser.dart';
import 'catalog_sort.dart';
import 'core_bridge.dart';
import 'detail_screen.dart';
import 'discover_stage.dart';
import 'downloads_screen.dart';
import 'drama_actions.dart';
import 'favorite_folders.dart';
import 'lan_controller.dart';
import 'lan_screen.dart';
import 'local_store.dart';
import 'models.dart';
import 'ranking_models.dart';
import 'settings_screen.dart';
import 'update_entry.dart';
import 'vertical_feed_screen.dart';
import 'widgets.dart';

/// 手机版首页重设计（0.10.0）：五 bar 外壳 + 首页落盘快照 + 大类聚合。
/// 只在手机端启用；TV / Windows 继续走 HomeScreen 原有路径。

class _SourceSlice {
  const _SourceSlice(this.source, [this.keywords = const []]);
  final String source;
  final List<String> keywords;
}

class _BigCategory {
  const _BigCategory(this.id, this.name, this.slices);
  final String id;
  final String name;
  final List<_SourceSlice> slices;
}

const _shardSources = {
  'senlin',
  'taohua',
  'shayu',
  'zy155',
  'naixx',
  '91md',
  '2048ai',
};

List<_BigCategory> _bigCategories(SourceScope scope) {
  if (scope == SourceScope.normal) {
    return const [
      _BigCategory('short', '短剧', [
        _SourceSlice('hongguo'),
        _SourceSlice('hema'),
        _SourceSlice('changzhang', ['短剧']),
        _SourceSlice('huaguo', ['短剧']),
        _SourceSlice('wangguo', ['短剧']),
        _SourceSlice('faguo', ['短剧']),
        _SourceSlice('wuguo', ['短剧']),
      ]),
      _BigCategory('anime', '动漫', [
        _SourceSlice('ezdmw'),
        _SourceSlice('modu'),
        _SourceSlice('giri'),
        _SourceSlice('mxdm'),
        _SourceSlice('jcydm'),
      ]),
    ];
  }
  return const [
    _BigCategory('short', '短剧', [
      _SourceSlice('huangdou'),
      _SourceSlice('huangju'),
      _SourceSlice('51duanju'),
      _SourceSlice('yeguo'),
      _SourceSlice('jinguo'),
      _SourceSlice('2048ai', ['短剧', '漫剧']),
      _SourceSlice('91dj'),
      _SourceSlice('relang'),
      _SourceSlice('heitao'),
      _SourceSlice('huangguo-video'),
      _SourceSlice('huangguoai'),
      _SourceSlice('cloudfront'),
      _SourceSlice('xigua'),
    ]),
    _BigCategory('anime', '动漫', [
      _SourceSlice('modu-r18'),
      _SourceSlice('huangguoai', ['漫剧']),
      _SourceSlice('xigua', ['漫剧']),
    ]),
    _BigCategory('anchor', '主播', [
      _SourceSlice('2048ai', ['主播', '网红']),
      _SourceSlice('senlin', ['主播', '网红']),
      _SourceSlice('zy155', ['主播', '网红']),
      _SourceSlice('naixx', ['主播', '网红']),
      _SourceSlice('shayu', ['主播', '网红']),
      _SourceSlice('taohua', ['主播', '网红']),
    ]),
    _BigCategory('domestic', '国产', [
      _SourceSlice('2048ai', ['国产', '华语']),
      _SourceSlice('91md'),
      _SourceSlice('senlin', ['国产', '华语']),
      _SourceSlice('zy155', ['国产', '华语']),
      _SourceSlice('naixx', ['国产', '华语']),
      _SourceSlice('shayu', ['国产', '华语']),
      _SourceSlice('taohua', ['国产', '华语']),
    ]),
    _BigCategory('subtitle', '中文字幕', [
      _SourceSlice('2048ai', ['中文字幕', '中文']),
      _SourceSlice('senlin', ['中文字幕', '中文']),
      _SourceSlice('zy155', ['中文字幕', '中文']),
      _SourceSlice('naixx', ['中文字幕', '中文']),
      _SourceSlice('shayu', ['中文字幕', '中文']),
    ]),
    _BigCategory('western', '欧美', [
      _SourceSlice('senlin', ['欧美']),
      _SourceSlice('zy155', ['欧美']),
      _SourceSlice('naixx', ['欧美']),
      _SourceSlice('shayu', ['欧美']),
      _SourceSlice('taohua', ['欧美']),
    ]),
  ];
}

class _PinnedCategory {
  const _PinnedCategory(
    this.source,
    this.categoryId,
    this.categoryName, {
    this.customName = '',
  });
  final String source;
  final String categoryId;
  final String categoryName;
  final String customName;
  String get key => 'pinned:$source|$categoryId';
  String get title => customName.trim().isNotEmpty
      ? customName.trim()
      : '${SourceSite.byId(source).name} · $categoryName';
  _PinnedCategory renamed(String name) =>
      _PinnedCategory(source, categoryId, categoryName, customName: name);
  Map<String, dynamic> toJson() => {
    'source': source,
    'categoryId': categoryId,
    'categoryName': categoryName,
    if (customName.trim().isNotEmpty) 'customName': customName.trim(),
  };
  static _PinnedCategory? fromJson(Object? value) {
    if (value is! Map) return null;
    final source = value['source'] as String? ?? '';
    final categoryId = value['categoryId'] as String? ?? '';
    final categoryName = value['categoryName'] as String? ?? '';
    if (source.isEmpty || categoryName.isEmpty) return null;
    return _PinnedCategory(
      source,
      categoryId,
      categoryName,
      customName: value['customName'] as String? ?? '',
    );
  }
}

class _SectionData {
  const _SectionData({
    this.updatedAt,
    this.items = const [],
    this.alt = const {},
  });
  final DateTime? updatedAt;
  final List<Drama> items;
  final Map<String, int> alt;
}

Drama _lightDrama(Drama drama) => Drama(
  id: drama.id,
  source: drama.source,
  sourceId: drama.sourceId,
  title: drama.title,
  description: drama.description.length > 120
      ? drama.description.substring(0, 120)
      : drama.description,
  cover: drama.cover,
  episodes: drama.episodes,
  category: drama.category,
  vip: drama.vipStatus,
  heat: drama.heat,
  views: drama.views,
  score: drama.score,
  remark: drama.remark,
  onlineDate: drama.onlineDate,
  tags: drama.tags.take(6).toList(),
  releaseStatus: drama.releaseStatus,
);

/// 首页落盘状态：分区采样池、固定分类、固定榜单、榜单缓存。
class _PhoneHomeState {
  _PhoneHomeState(this.store) {
    _load();
  }
  final LocalStore store;
  final sections = <String, Map<String, _SectionData>>{};
  final pinnedCategories = <String, List<_PinnedCategory>>{};
  final pinnedRankings = <String, List<String>>{};
  final rankingCache =
      <String, ({DateTime? updatedAt, List<RankingItem> items})>{};
  List<RankingBoard> boards = const [];

  void _load() {
    try {
      final raw = store.phoneHomeState;
      if (raw.isEmpty) return;
      final json = Map<String, dynamic>.from(jsonDecode(raw) as Map);
      final rawSections = json['sections'];
      if (rawSections is Map) {
        rawSections.forEach((scope, value) {
          if (value is! Map) return;
          final map = <String, _SectionData>{};
          value.forEach((id, row) {
            if (row is! Map) return;
            final items = <Drama>[];
            for (final item in row['items'] as List? ?? const []) {
              if (item is Map) {
                items.add(Drama.fromJson(Map<String, dynamic>.from(item)));
              }
            }
            final alt = <String, int>{};
            final rawAlt = row['alt'];
            if (rawAlt is Map) {
              rawAlt.forEach((key, count) {
                if (count is num) alt['$key'] = count.toInt();
              });
            }
            map['$id'] = _SectionData(
              updatedAt: DateTime.tryParse('${row['updatedAt'] ?? ''}'),
              items: items,
              alt: alt,
            );
          });
          sections['$scope'] = map;
        });
      }
      final rawPinned = json['pinnedCategories'];
      if (rawPinned is Map) {
        rawPinned.forEach((scope, value) {
          if (value is List) {
            pinnedCategories['$scope'] = [
              for (final row in value) ?_PinnedCategory.fromJson(row),
            ];
          }
        });
      }
      final rawRankPins = json['pinnedRankings'];
      if (rawRankPins is Map) {
        rawRankPins.forEach((scope, value) {
          if (value is List) {
            pinnedRankings['$scope'] = value
                .whereType<String>()
                .take(2)
                .toList();
          }
        });
      }
      final rawRankCache = json['rankingCache'];
      if (rawRankCache is Map) {
        rawRankCache.forEach((board, row) {
          if (row is! Map) return;
          final items = <RankingItem>[];
          for (final item in row['items'] as List? ?? const []) {
            if (item is Map) {
              items.add(RankingItem.fromJson(Map<String, dynamic>.from(item)));
            }
          }
          rankingCache['$board'] = (
            updatedAt: DateTime.tryParse('${row['updatedAt'] ?? ''}'),
            items: items,
          );
        });
      }
      final rawBoards = json['boards'];
      if (rawBoards is List) {
        boards = [
          for (final row in rawBoards)
            if (row is Map)
              RankingBoard.fromJson(Map<String, dynamic>.from(row)),
        ];
      }
    } catch (_) {}
  }

  Future<void> save() async {
    final keepBoards = <String>{
      for (final pins in pinnedRankings.values) ...pins,
      ...rankingCache.keys.take(6),
    };
    final json = <String, dynamic>{
      'sections': {
        for (final scope in sections.entries)
          scope.key: {
            for (final section in scope.value.entries)
              section.key: {
                'updatedAt': section.value.updatedAt?.toIso8601String(),
                'items': [
                  for (final drama in section.value.items.take(30))
                    _lightDrama(drama).toJson(),
                ],
                'alt': section.value.alt,
              },
          },
      },
      'pinnedCategories': {
        for (final entry in pinnedCategories.entries)
          entry.key: [for (final pin in entry.value) pin.toJson()],
      },
      'pinnedRankings': pinnedRankings,
      'rankingCache': {
        for (final entry in rankingCache.entries)
          if (keepBoards.contains(entry.key))
            entry.key: {
              'updatedAt': entry.value.updatedAt?.toIso8601String(),
              'items': [
                for (final item in entry.value.items.take(30))
                  {
                    'rank': item.rank,
                    'metric': item.metric,
                    'drama': _lightDrama(item.drama).toJson(),
                  },
              ],
            },
      },
      'boards': [
        for (final board in boards)
          {
            'id': board.id,
            'name': board.name,
            'description': board.description,
          },
      ],
    };
    await store.setPhoneHomeState(jsonEncode(json));
  }

  _SectionData section(SourceScope scope, String id) =>
      sections[scope.id]?[id] ?? const _SectionData();

  void putSection(SourceScope scope, String id, _SectionData data) {
    (sections[scope.id] ??= {})[id] = data;
  }
}

class PhoneHomeScreen extends StatefulWidget {
  const PhoneHomeScreen({
    super.key,
    required this.repository,
    required this.store,
    this.onReady,
  });
  final AppRepository repository;
  final LocalStore store;
  final VoidCallback? onReady;

  @override
  State<PhoneHomeScreen> createState() => _PhoneHomeScreenState();
}

class _PhoneHomeScreenState extends State<PhoneHomeScreen> {
  int _tab = 0;
  final _visitedTabs = <int>{0};

  void _selectTab(int index) {
    _visitedTabs.add(index);
    _tab = index;
  }

  late final _PhoneHomeState _state = _PhoneHomeState(widget.store);
  SourceScope? _lastScope;
  int _generation = 0;
  int _filterPreset = 0;
  int _heroOffset = 0;
  String? _filterBigCategory;
  List<String>? _filterSources;
  bool _readyNotified = false;

  // 首页刷新会话：同一栏目重复点挂现有会话；下拉刷可见栏目逐个进行。
  final _refreshing = <String, Future<void>>{};
  Future<void> _shardBackgroundChain = Future<void>.value();
  final _shardBackgroundRunning = <String>{};
  final _refreshProgress = <String, String>{};
  final _refreshFailures = <String, List<String>>{};
  String _pullStatus = '';
  final _random = Random();
  final _menuCache = <String, List<CatalogCategory>>{};
  final _menuInFlight = <String, Future<List<CatalogCategory>>>{};
  List<String> _homeRankBoards = const [];
  bool _followChecking = false;
  final _timers = <Timer>{};

  void _later(Duration delay, VoidCallback action) {
    late final Timer timer;
    timer = Timer(delay, () {
      _timers.remove(timer);
      action();
    });
    _timers.add(timer);
  }

  LocalStore get store => widget.store;
  AppRepository get repository => widget.repository;
  SourceScope get scope => store.sourceScope;

  @override
  void initState() {
    super.initState();
    _lastScope = scope;
    store.addListener(_storeChanged);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _notifyReady();
      unawaited(_ensureHome());
      unawaited(_checkFollowUpdates());
    });
  }

  @override
  void dispose() {
    store.removeListener(_storeChanged);
    _generation++;
    for (final timer in _timers) {
      timer.cancel();
    }
    _timers.clear();
    super.dispose();
  }

  void _notifyReady() {
    if (_readyNotified) return;
    _readyNotified = true;
    widget.onReady?.call();
  }

  void _setState(VoidCallback fn) => setState(fn);

  void _storeChanged() {
    if (!mounted) return;
    if (_lastScope != scope) {
      _lastScope = scope;
      _generation++;
      _homeRankBoards = const [];
      _refreshProgress.clear();
      _pullStatus = '';
      setState(() {
        _visitedTabs
          ..clear()
          ..add(0);
        _tab = 0;
      });
      unawaited(_ensureHome());
      unawaited(_checkFollowUpdates());
      return;
    }
    setState(() {});
  }

  void _openDrama(Drama drama, {bool resume = false}) {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => DetailScreen(
          drama: drama,
          repository: repository,
          store: store,
          resumeOnOpen: resume,
        ),
      ),
    );
  }

  void _startFeed() {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => VerticalFeedScreen(
          repository: repository,
          store: store,
          sources: store.sources,
        ),
      ),
    );
  }

  List<_BigCategory> get _categories => _bigCategories(scope);

  List<_PinnedCategory> get _pins =>
      _state.pinnedCategories[scope.id] ?? const [];

  List<String> get _sectionIds => [
    for (final category in _categories) category.id,
    for (final pin in _pins) pin.key,
  ];

  Future<void> _ensureHome() async {
    final generation = _generation;
    await _ensureBoards(generation);
    final missing = _sectionIds
        .where((id) => _state.section(scope, id).items.isEmpty)
        .toList();
    await Future.wait([
      for (final id in missing)
        _refreshSection(id, generation: generation, force: false),
    ]);
    if (!mounted || generation != _generation) return;
    await _ensureHomeRankings(generation);
  }

  Future<void> _ensureBoards(int generation) async {
    try {
      final boards = await repository.rankingBoards();
      if (!mounted || generation != _generation || boards.isEmpty) return;
      _state.boards = boards;
      await _state.save();
      if (mounted) setState(() {});
    } catch (_) {}
  }

  List<RankingBoard> get _scopeBoards {
    final visible = store.sources.map((site) => site.id).toSet();
    return _state.boards
        .where((board) => visible.contains(board.source))
        .toList();
  }

  Future<void> _ensureHomeRankings(int generation) async {
    final boards = _scopeBoards;
    if (boards.isEmpty) return;
    if (_homeRankBoards.isEmpty) {
      final pinned = (_state.pinnedRankings[scope.id] ?? const [])
          .where((id) => boards.any((board) => board.id == id))
          .toList();
      if (pinned.isNotEmpty) {
        _homeRankBoards = pinned.take(2).toList();
      } else {
        final shuffled = [...boards]..shuffle(_random);
        _homeRankBoards = shuffled.take(2).map((board) => board.id).toList();
      }
      if (mounted) setState(() {});
    }
    for (final id in _homeRankBoards) {
      if (!mounted || generation != _generation) return;
      if ((_state.rankingCache[id]?.items ?? const []).isEmpty) {
        await _refreshRanking(id, generation: generation);
      }
    }
  }

  Future<void> _refreshRanking(String boardId, {int? generation}) {
    final key = 'rank:$boardId';
    final existing = _refreshing[key];
    if (existing != null) return existing;
    final gen = generation ?? _generation;
    final future = () async {
      if (mounted) setState(() => _refreshProgress[key] = '刷新中');
      try {
        final page = await repository.rankings(boardId, force: true);
        if (!mounted || gen != _generation) return;
        _state.rankingCache[boardId] = (
          updatedAt: DateTime.now(),
          items: page.items
              .where((item) => store.visibleInCurrentScope(item.drama.source))
              .toList(),
        );
        await _state.save();
      } catch (_) {
        if (mounted && gen == _generation) {
          setState(() => _refreshProgress[key] = '刷新失败');
        }
      } finally {
        _refreshing.remove(key);
        if (mounted && gen == _generation) {
          setState(() => _refreshProgress.remove(key));
        }
      }
    }();
    _refreshing[key] = future;
    return future;
  }

  Future<List<CatalogCategory>> _menu(String source) {
    final cached = _menuCache[source];
    if (cached != null) return Future.value(cached);
    return _menuInFlight[source] ??= () async {
      try {
        final menu = await repository
            .categories(source)
            .timeout(const Duration(seconds: 8));
        _menuCache[source] = menu;
        return menu;
      } catch (_) {
        return const <CatalogCategory>[];
      } finally {
        _menuInFlight.remove(source);
      }
    }();
  }

  Future<String?> _resolveCategory(_SourceSlice slice) async {
    if (slice.keywords.isEmpty) return '';
    final menu = await _menu(slice.source);
    for (final keyword in slice.keywords) {
      for (final category in menu) {
        if (category.id.isEmpty) continue;
        if (category.name.contains(keyword)) return category.id;
      }
    }
    return null;
  }

  Future<
    ({
      List<Drama> items,
      int failures,
      List<String> details,
      Map<String, int> alt,
    })
  >
  _sampleSlices(
    List<_SourceSlice> slices, {
    required int generation,
    bool force = true,
    void Function(int done, int total)? onProgress,
  }) async {
    final visible = store.sources.map((site) => site.id).toSet();
    final active = slices
        .where((slice) => visible.contains(slice.source))
        .toList();
    final perSource = <String, List<Drama>>{};
    var failures = 0;
    final details = <String>[];
    var done = 0;
    final shardSlices = active
        .where((slice) => _shardSources.contains(slice.source))
        .toList();
    final otherSlices = active
        .where((slice) => !_shardSources.contains(slice.source))
        .toList();
    Future<void> worker(List<_SourceSlice> queue, int Function() next) async {
      while (true) {
        final index = next();
        if (index >= queue.length) return;
        final slice = queue[index];
        try {
          final category = await _resolveCategory(slice);
          if (category == null) {
            failures++;
            details.add('${SourceSite.byId(slice.source).name}：分类菜单为空或未找到对应分类');
          } else {
            final isShard = _shardSources.contains(slice.source);
            final page = await repository
                .catalog(
                  slice.source,
                  category: category,
                  force: isShard ? false : force,
                )
                .timeout(Duration(seconds: isShard ? 30 : 10));
            if (generation != _generation) return;
            final items =
                page.items
                    .where((drama) => drama.source == slice.source)
                    .toList()
                  ..shuffle(_random);
            perSource[slice.source] = items.take(6).toList();
            if (page.warning.isNotEmpty && items.isEmpty) {
              failures++;
              details.add(
                '${SourceSite.byId(slice.source).name}：${page.warning}',
              );
            }
          }
        } catch (error) {
          failures++;
          details.add('${SourceSite.byId(slice.source).name}：$error');
        }
        done++;
        onProgress?.call(done, active.length);
      }
    }

    var shardIndex = 0;
    var otherIndex = 0;
    await Future.wait([
      if (shardSlices.isNotEmpty) worker(shardSlices, () => shardIndex++),
      for (var i = 0; i < min(3, otherSlices.length); i++)
        worker(otherSlices, () => otherIndex++),
    ]);
    // 多源交错 + 同名折叠标 N 源可播。
    final folded = <String, Drama>{};
    final alt = <String, int>{};
    final rows = [
      for (final slice in active) perSource[slice.source] ?? const <Drama>[],
    ];
    final maxLength = rows.fold<int>(0, (value, row) => max(value, row.length));
    for (var i = 0; i < maxLength; i++) {
      for (final row in rows) {
        if (i >= row.length) continue;
        final drama = row[i];
        final titleKey = normalizedSearchText(drama.title);
        if (folded.containsKey(titleKey)) {
          alt[folded[titleKey]!.id] = (alt[folded[titleKey]!.id] ?? 1) + 1;
        } else {
          folded[titleKey] = drama;
        }
      }
    }
    final items = folded.values.take(30).toList();
    return (items: items, failures: failures, details: details, alt: alt);
  }

  Future<void> _refreshSection(
    String id, {
    int? generation,
    bool force = true,
  }) {
    final key = '${scope.id}:$id';
    final existing = _refreshing[key];
    if (existing != null) return existing;
    final gen = generation ?? _generation;
    final sectionScope = scope;
    final future = () async {
      if (mounted) setState(() => _refreshProgress[key] = '刷新中');
      try {
        final slices = _slicesFor(id);
        final result = await _sampleSlices(
          slices,
          generation: gen,
          force: force,
          onProgress: (done, total) {
            if (mounted && gen == _generation) {
              setState(() => _refreshProgress[key] = '刷新中 $done/$total 源');
            }
          },
        );
        if (!mounted || gen != _generation) return;
        if (result.items.isNotEmpty) {
          _state.putSection(
            sectionScope,
            id,
            _SectionData(
              updatedAt: DateTime.now(),
              items: result.items,
              alt: result.alt,
            ),
          );
          await _state.save();
          unawaited(_prefetchCovers(result.items));
        }
        if (mounted) {
          setState(() {
            _refreshFailures[key] = result.details;
            _refreshProgress[key] = result.failures > 0
                ? '完成 · ${result.failures} 源失败 · 点看原因'
                : '已更新';
          });
          if (result.failures == 0) {
            _later(const Duration(seconds: 3), () {
              if (mounted) setState(() => _refreshProgress.remove(key));
            });
          }
        }
        if (force && mounted && gen == _generation) {
          _backgroundRefreshShards(
            id,
            slices,
            sectionScope: sectionScope,
            generation: gen,
          );
        }
      } finally {
        _refreshing.remove(key);
      }
    }();
    _refreshing[key] = future;
    return future;
  }

  void _backgroundRefreshShards(
    String id,
    List<_SourceSlice> slices, {
    required SourceScope sectionScope,
    required int generation,
  }) {
    final key = '${sectionScope.id}:$id';
    final visible = store.sources.map((site) => site.id).toSet();
    final shardSlices = <_SourceSlice>[];
    final seen = <String>{};
    for (final slice in slices) {
      if (!_shardSources.contains(slice.source)) continue;
      if (!visible.contains(slice.source)) continue;
      if (!seen.add(slice.source)) continue;
      shardSlices.add(slice);
    }
    if (shardSlices.isEmpty) return;
    if (!_shardBackgroundRunning.add(key)) return;
    _shardBackgroundChain = _shardBackgroundChain.then((_) async {
      try {
        var anyNonEmpty = false;
        for (final slice in shardSlices) {
          if (!mounted || generation != _generation || scope != sectionScope) {
            return;
          }
          try {
            final category = await _resolveCategory(slice);
            if (category == null) continue;
            final page = await repository
                .catalog(slice.source, category: category, force: true)
                .timeout(const Duration(seconds: 60));
            if (page.items.any((drama) => drama.source == slice.source)) {
              anyNonEmpty = true;
            }
          } catch (_) {}
        }
        if (!anyNonEmpty) return;
        if (!mounted ||
            generation != _generation ||
            scope != sectionScope ||
            !_sectionIds.contains(id)) {
          return;
        }
        final result = await _sampleSlices(
          slices,
          generation: generation,
          force: false,
        );
        if (result.items.isEmpty) return;
        if (!mounted ||
            generation != _generation ||
            scope != sectionScope ||
            !_sectionIds.contains(id)) {
          return;
        }
        _state.putSection(
          sectionScope,
          id,
          _SectionData(
            updatedAt: DateTime.now(),
            items: result.items,
            alt: result.alt,
          ),
        );
        try {
          await _state.save();
        } catch (_) {}
        unawaited(_prefetchCovers(result.items));
        if (mounted) setState(() {});
      } catch (_) {
      } finally {
        _shardBackgroundRunning.remove(key);
      }
    });
  }

  /// 栏目刷新后后台串行预取采样池封面进缓存，低优先级不堵前台队列。
  Future<void> _prefetchCovers(List<Drama> items) async {
    for (final drama in items) {
      if (!mounted) return;
      final owner = Object();
      try {
        await repository.coverFor(drama, owner);
      } catch (_) {
      } finally {
        repository.releaseCover(drama, owner);
      }
    }
  }

  List<_SourceSlice> _slicesFor(String id) {
    for (final category in _categories) {
      if (category.id == id) return category.slices;
    }
    for (final pin in _pins) {
      if (pin.key == id) {
        return [
          _SourceSlice(pin.source, [pin.categoryName]),
        ];
      }
    }
    return const [];
  }

  Future<void> _pullRefresh() async {
    final generation = _generation;
    final ids = _sectionIds;
    var failures = 0;
    for (var i = 0; i < ids.length; i++) {
      if (!mounted || generation != _generation) return;
      setState(() => _pullStatus = '正在刷新 ${i + 1}/${ids.length} 栏目');
      await _refreshSection(ids[i], generation: generation);
      if ((_refreshProgress['${scope.id}:${ids[i]}'] ?? '').contains('失败')) {
        failures++;
      }
    }
    await _ensureBoards(generation);
    for (final id in _homeRankBoards) {
      await _refreshRanking(id, generation: generation);
    }
    if (!mounted || generation != _generation) return;
    final now = DateTime.now();
    setState(() {
      _pullStatus =
          '已更新 ${now.hour.toString().padLeft(2, '0')}:${now.minute.toString().padLeft(2, '0')}'
          '${failures > 0 ? ' · $failures 栏目有源失败' : ''}';
    });
    _later(const Duration(seconds: 4), () {
      if (mounted) setState(() => _pullStatus = '');
    });
  }

  Future<void> _checkFollowUpdates() async {
    if (_followChecking) return;
    _followChecking = true;
    final generation = _generation;
    try {
      final targets = store.followDramas
          .where((drama) {
            final state = store.followingDrama(drama.id);
            return state != null &&
                state.status.name != 'watched' &&
                drama.releaseStatus != 'finished' &&
                drama.releaseStatus != '已完结';
          })
          .take(20)
          .toList();
      var index = 0;
      Future<void> worker() async {
        while (index < targets.length) {
          final drama = targets[index++];
          if (!mounted || generation != _generation) return;
          try {
            final detail = await repository.detail(drama);
            if (!mounted || generation != _generation) return;
            final episodes = detail.episodes.length;
            if (episodes > 0) {
              await store.observeFollow(
                Drama(
                  id: drama.id,
                  source: drama.source,
                  sourceId: drama.sourceId,
                  title: drama.title,
                  description: drama.description,
                  cover: drama.cover,
                  episodes: episodes,
                  category: drama.category,
                  vip: drama.vipStatus,
                  heat: drama.heat,
                  views: drama.views,
                  score: drama.score,
                  remark: drama.remark,
                  onlineDate: drama.onlineDate,
                  tags: drama.tags,
                  releaseStatus: drama.releaseStatus,
                ),
              );
            }
          } catch (_) {}
        }
      }

      await Future.wait(
        List.generate(min(2, max(1, targets.length)), (_) => worker()),
      );
    } finally {
      _followChecking = false;
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: IndexedStack(
        index: _tab,
        children: [
          _homePage(),
          _visitedTabs.contains(1)
              ? _PhoneFilterPage(
                  key: ValueKey('phone-filter-${scope.id}-$_filterPreset'),
                  repository: repository,
                  store: store,
                  initialBigCategory: _filterBigCategory,
                  initialSources: _filterSources,
                  onOpen: _openDrama,
                )
              : const SizedBox.shrink(),
          _visitedTabs.contains(2)
              ? _PhoneRankingsPage(
                  key: ValueKey('phone-rankings-${scope.id}'),
                  repository: repository,
                  store: store,
                  state: _state,
                  onOpen: _openDrama,
                  onPinChanged: () {
                    _homeRankBoards = const [];
                    unawaited(_ensureHomeRankings(_generation));
                  },
                )
              : const SizedBox.shrink(),
          _visitedTabs.contains(3)
              ? _PhoneSearchPage(
                  key: ValueKey('phone-search-${scope.id}'),
                  repository: repository,
                  store: store,
                  onOpen: _openDrama,
                )
              : const SizedBox.shrink(),
          _visitedTabs.contains(4)
              ? _PhoneMinePage(
                  repository: repository,
                  store: store,
                  onOpen: _openDrama,
                  onResume: (drama) => _openDrama(drama, resume: true),
                )
              : const SizedBox.shrink(),
        ],
      ),
      bottomNavigationBar: AppBottomNavigation(
        selectedIndex: _tab,
        onDestinationSelected: (index) => setState(() => _selectTab(index)),
        destinations: const [
          NavigationDestination(
            icon: Icon(Icons.home_outlined),
            selectedIcon: Icon(Icons.home_rounded),
            label: '首页',
          ),
          NavigationDestination(
            icon: Icon(Icons.tune_outlined),
            selectedIcon: Icon(Icons.tune_rounded),
            label: '筛选',
          ),
          NavigationDestination(
            icon: Icon(Icons.leaderboard_outlined),
            selectedIcon: Icon(Icons.leaderboard_rounded),
            label: '排行榜',
          ),
          NavigationDestination(
            icon: Icon(Icons.search_rounded),
            selectedIcon: Icon(Icons.search_rounded),
            label: '搜索',
          ),
          NavigationDestination(
            icon: Icon(Icons.person_outline_rounded),
            selectedIcon: Icon(Icons.person_rounded),
            label: '我的',
          ),
        ],
      ),
    );
  }

  void _goFilter({String? bigCategory, List<String>? sources}) {
    setState(() {
      _filterBigCategory = bigCategory;
      _filterSources = sources;
      _filterPreset++;
      _selectTab(1);
    });
  }
}

// 占位避免未用字段警告的轻量持有者（筛选页自带 CatalogBrowser）。
class CatalogBrowserPlaceholder {
  const CatalogBrowserPlaceholder();
}

extension _HomePageUi on _PhoneHomeScreenState {
  List<Drama> _randomFive(List<Drama> pool, String seedKey) {
    if (pool.length <= 5) return pool;
    // 种子不带切换代次：同一栏目刷新前展示同一批，封面全命中缓存；
    // 点栏目刷新换新采样池后自然换批。
    final copy = [...pool]..shuffle(Random(seedKey.hashCode));
    return copy.take(5).toList();
  }

  String _timeLabel(DateTime? time) {
    if (time == null) return '';
    final now = DateTime.now();
    final stale = now.difference(time).inHours >= 12;
    final label =
        '${time.month}/${time.day} ${time.hour.toString().padLeft(2, '0')}:${time.minute.toString().padLeft(2, '0')}';
    return stale ? '$label · 已过期' : label;
  }

  void _showRefreshFailures(String key, String title) {
    final details = _refreshFailures[key] ?? const <String>[];
    if (details.isEmpty) return;
    showDialog<void>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('$title刷新失败原因'),
        content: SingleChildScrollView(
          child: SelectableText(details.join('\n\n')),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('关闭'),
          ),
        ],
      ),
    );
  }

  Widget _sectionHeader(
    String title, {
    String? status,
    VoidCallback? onRefresh,
    VoidCallback? onMore,
    VoidCallback? onLongPress,
    VoidCallback? onStatusTap,
  }) {
    final theme = Theme.of(context);
    return GestureDetector(
      onLongPress: onLongPress,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 14, 8, 4),
        child: Row(
          children: [
            Expanded(
              child: Text(
                title,
                style: theme.textTheme.titleMedium?.copyWith(
                  fontSize: 16,
                  fontWeight: FontWeight.w800,
                ),
              ),
            ),
            if (status != null && status.isNotEmpty)
              GestureDetector(
                onTap: onStatusTap,
                child: Text(
                  status,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: onStatusTap == null ? null : theme.colorScheme.error,
                    decoration: onStatusTap == null
                        ? null
                        : TextDecoration.underline,
                  ),
                ),
              ),
            if (onRefresh != null)
              IconButton(
                tooltip: '刷新$title',
                visualDensity: VisualDensity.compact,
                style: IconButton.styleFrom(
                  backgroundColor: theme.colorScheme.primaryContainer
                      .withValues(alpha: .55),
                  foregroundColor: theme.colorScheme.primary,
                  fixedSize: const Size(30, 30),
                  padding: EdgeInsets.zero,
                ),
                onPressed: onRefresh,
                icon: const Icon(Icons.refresh_rounded, size: 17),
              ),
            if (onRefresh != null && onMore != null) const SizedBox(width: 10),
            if (onMore != null)
              OutlinedButton(
                onPressed: onMore,
                style: OutlinedButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 6,
                  ),
                  side: BorderSide(color: theme.colorScheme.outlineVariant),
                  shape: const StadiumBorder(),
                  textStyle: const TextStyle(fontSize: 12.5),
                ),
                child: const Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text('更多'),
                    SizedBox(width: 2),
                    Icon(Icons.chevron_right_rounded, size: 15),
                  ],
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _dramaCard(Drama drama, {int alt = 1}) {
    return InkWell(
      onTap: () => _openDrama(drama),
      onLongPress: () => showDramaActions(
        context,
        drama: drama,
        store: store,
        onContinue: () => _openDrama(drama, resume: true),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          AspectRatio(
            aspectRatio: 2 / 3,
            child: Stack(
              fit: StackFit.expand,
              children: [
                DramaCover(
                  drama: drama,
                  repository: repository,
                  radius: 10,
                  showEpisodeBadge: false,
                ),
                Positioned(
                  left: 5,
                  bottom: 5,
                  child: Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 5,
                      vertical: 2,
                    ),
                    decoration: BoxDecoration(
                      color: Colors.black.withValues(alpha: .65),
                      borderRadius: BorderRadius.circular(4),
                    ),
                    child: Text(
                      alt > 1
                          ? '${SourceSite.byId(drama.source).name} · $alt源可播'
                          : SourceSite.byId(drama.source).name,
                      style: const TextStyle(color: Colors.white, fontSize: 10),
                    ),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(height: 5),
          SizedBox(
            height: 32,
            child: Text(
              drama.title,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontSize: 12.5, height: 1.25),
            ),
          ),
          SizedBox(
            height: 15,
            child: Text(
              drama.episodeBadge.isNotEmpty
                  ? drama.episodeBadge
                  : drama.episodes > 0
                  ? '共${drama.episodes}集'
                  : '',
              maxLines: 1,
              style: TextStyle(
                fontSize: 11,
                color: Theme.of(context).colorScheme.onSurfaceVariant,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _cardRow(List<Drama> items, {Map<String, int> alt = const {}}) {
    if (items.isEmpty) {
      return const Padding(
        padding: EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Text('暂无内容，点刷新试试'),
      );
    }
    return SizedBox(
      height: 196,
      child: ListView.separated(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.symmetric(horizontal: 16),
        itemCount: items.length,
        separatorBuilder: (_, _) => const SizedBox(width: 8),
        itemBuilder: (_, index) => SizedBox(
          width: 94,
          child: _dramaCard(items[index], alt: alt[items[index].id] ?? 1),
        ),
      ),
    );
  }

  Widget _hero(List<Drama> pool) {
    if (pool.isEmpty) return const SizedBox.shrink();
    // 换一批：在池子里轮换 5 部窗口，池子不够 5 部时原样展示。
    final start = pool.length <= 5 ? 0 : _heroOffset % pool.length;
    final items = [
      for (var i = 0; i < min(5, pool.length); i++)
        pool[(start + i) % pool.length],
    ];
    return DiscoverBillboard(
      items: items,
      label: '推荐',
      startRank: 1,
      repository: repository,
      active: true,
      onOpen: (drama) => _openDrama(drama),
      onPlay: (drama) => _openDrama(drama, resume: true),
      onRefresh: () {
        if (pool.length <= 5) return;
        _setState(() => _heroOffset = (_heroOffset + 5) % pool.length);
      },
    );
  }

  Widget _homePage() {
    final categories = _categories;
    final heroPool = <Drama>[];
    for (final boardId in _homeRankBoards) {
      heroPool.addAll(
        (_state.rankingCache[boardId]?.items ?? const [])
            .take(3)
            .map((item) => item.drama),
      );
    }
    if (heroPool.length < 5) {
      heroPool.addAll(_state.section(scope, 'short').items.take(5));
    }
    final history = store.historyInScope.take(5).toList();
    final follows = [...store.followDramas]
      ..sort((a, b) {
        final na = store.followingDrama(a.id)?.newEpisodes ?? 0;
        final nb = store.followingDrama(b.id)?.newEpisodes ?? 0;
        return nb.compareTo(na);
      });
    final collections = _randomFive(store.collectionDramas, 'collections');
    return SafeArea(
      child: RefreshIndicator(
        onRefresh: _pullRefresh,
        child: ListView(
          physics: const AlwaysScrollableScrollPhysics(),
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 2),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      appName,
                      style: Theme.of(context).textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w900,
                        color: Theme.of(context).colorScheme.primary,
                      ),
                    ),
                  ),
                  FilledButton.icon(
                    key: const ValueKey('phone-start-feed'),
                    onPressed: _startFeed,
                    style: FilledButton.styleFrom(
                      visualDensity: VisualDensity.compact,
                      padding: const EdgeInsets.symmetric(
                        horizontal: 12,
                        vertical: 7,
                      ),
                    ),
                    icon: const Icon(Icons.smart_display_rounded, size: 16),
                    label: const Text('刷剧', style: TextStyle(fontSize: 13)),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 6, 16, 8),
              child: InkWell(
                borderRadius: BorderRadius.circular(24),
                onTap: () => _setState(() => _selectTab(3)),
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 16,
                    vertical: 10,
                  ),
                  decoration: BoxDecoration(
                    color: Theme.of(
                      context,
                    ).colorScheme.surfaceContainerHighest,
                    borderRadius: BorderRadius.circular(24),
                  ),
                  child: Row(
                    children: [
                      Icon(
                        Icons.search_rounded,
                        size: 19,
                        color: Theme.of(context).colorScheme.onSurfaceVariant,
                      ),
                      const SizedBox(width: 8),
                      Text(
                        '搜索剧名、演员…',
                        style: TextStyle(
                          color: Theme.of(context).colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
            if (_pullStatus.isNotEmpty)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: Row(
                  children: [
                    const SizedBox(
                      width: 14,
                      height: 14,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    ),
                    const SizedBox(width: 8),
                    Text(_pullStatus),
                  ],
                ),
              ),
            _hero(heroPool),
            if (history.isNotEmpty) ...[
              _sectionHeader('继续观看'),
              SizedBox(
                height: 112,
                child: ListView.separated(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  itemCount: history.length,
                  separatorBuilder: (_, _) => const SizedBox(width: 10),
                  itemBuilder: (_, index) {
                    final entry = history[index];
                    final progress = entry.duration > 0
                        ? (entry.position / entry.duration)
                              .clamp(0, 1)
                              .toDouble()
                        : 0.0;
                    return SizedBox(
                      width: 150,
                      child: InkWell(
                        onTap: () => _openDrama(entry.drama, resume: true),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(
                              child: DramaCover(
                                drama: entry.drama,
                                repository: repository,
                                radius: 10,
                                showEpisodeBadge: false,
                              ),
                            ),
                            const SizedBox(height: 5),
                            Text(
                              entry.drama.title,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(fontSize: 12.5),
                            ),
                            Text(
                              '${SourceSite.byId(entry.drama.source).name} · 第 ${entry.episode} 集',
                              style: Theme.of(context).textTheme.bodySmall,
                            ),
                            const SizedBox(height: 3),
                            LinearProgressIndicator(
                              value: progress,
                              minHeight: 3,
                            ),
                          ],
                        ),
                      ),
                    );
                  },
                ),
              ),
            ],
            if (follows.isNotEmpty) ...[
              _sectionHeader(
                '追剧更新',
                onRefresh: () => unawaited(_checkFollowUpdates()),
                onMore: () => _setState(() => _selectTab(4)),
              ),
              SizedBox(
                height: 168,
                child: ListView.separated(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  itemCount: follows.take(5).length,
                  separatorBuilder: (_, _) => const SizedBox(width: 10),
                  itemBuilder: (context, index) {
                    final drama = follows[index];
                    final newCount =
                        store.followingDrama(drama.id)?.newEpisodes ?? 0;
                    return GestureDetector(
                      onTap: () => _openDrama(drama, resume: true),
                      child: SizedBox(
                        width: 112,
                        child: ClipRRect(
                          borderRadius: BorderRadius.circular(12),
                          child: Stack(
                            fit: StackFit.expand,
                            children: [
                              DramaCover(
                                drama: drama,
                                repository: repository,
                                radius: 12,
                                showEpisodeBadge: false,
                              ),
                              const DecoratedBox(
                                decoration: BoxDecoration(
                                  gradient: LinearGradient(
                                    begin: Alignment.topCenter,
                                    end: Alignment.bottomCenter,
                                    colors: [
                                      Colors.transparent,
                                      Color(0xCC000000),
                                    ],
                                    stops: [0.45, 1],
                                  ),
                                ),
                              ),
                              if (newCount > 0)
                                Positioned(
                                  top: 6,
                                  right: 6,
                                  child: Container(
                                    padding: const EdgeInsets.symmetric(
                                      horizontal: 6,
                                      vertical: 2,
                                    ),
                                    decoration: BoxDecoration(
                                      color: Theme.of(
                                        context,
                                      ).colorScheme.error,
                                      borderRadius: BorderRadius.circular(8),
                                    ),
                                    child: Text(
                                      '+$newCount集新',
                                      style: const TextStyle(
                                        color: Colors.white,
                                        fontSize: 10,
                                        fontWeight: FontWeight.w700,
                                      ),
                                    ),
                                  ),
                                ),
                              Positioned(
                                left: 8,
                                right: 8,
                                bottom: 8,
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    Text(
                                      drama.title,
                                      maxLines: 2,
                                      overflow: TextOverflow.ellipsis,
                                      style: const TextStyle(
                                        color: Colors.white,
                                        fontSize: 13,
                                        fontWeight: FontWeight.w700,
                                        height: 1.25,
                                      ),
                                    ),
                                    const SizedBox(height: 2),
                                    Text(
                                      '${SourceSite.byId(drama.source).name}'
                                      '${drama.episodes > 0 ? ' · 更新到第${drama.episodes}集' : ''}',
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: const TextStyle(
                                        color: Color(0xD9FFFFFF),
                                        fontSize: 10.5,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                    );
                  },
                ),
              ),
            ],
            for (final category in categories) ...[
              _sectionHeader(
                category.name,
                status:
                    _refreshProgress['${scope.id}:${category.id}'] ??
                    _timeLabel(_state.section(scope, category.id).updatedAt),
                onRefresh: () => unawaited(_refreshSection(category.id)),
                onStatusTap:
                    (_refreshFailures['${scope.id}:${category.id}'] ?? const [])
                        .isEmpty
                    ? null
                    : () => _showRefreshFailures(
                        '${scope.id}:${category.id}',
                        category.name,
                      ),
                onMore: () => _goFilter(bigCategory: category.id),
              ),
              _cardRow(
                _randomFive(
                  _state.section(scope, category.id).items,
                  category.id,
                ),
                alt: _state.section(scope, category.id).alt,
              ),
            ],
            _sectionHeader('排行榜', onMore: () => _setState(() => _selectTab(2))),
            _homeRankings(),
            if (collections.isNotEmpty) ...[
              _sectionHeader(
                '我的收藏',
                onMore: () => _setState(() => _selectTab(4)),
              ),
              _cardRow(collections),
            ],
            for (final pin in _pins) ...[
              _sectionHeader(
                pin.title,
                status:
                    _refreshProgress['${scope.id}:${pin.key}'] ??
                    _timeLabel(_state.section(scope, pin.key).updatedAt),
                onRefresh: () => unawaited(_refreshSection(pin.key)),
                onStatusTap:
                    (_refreshFailures['${scope.id}:${pin.key}'] ?? const [])
                        .isEmpty
                    ? null
                    : () => _showRefreshFailures(
                        '${scope.id}:${pin.key}',
                        pin.title,
                      ),
                onMore: () => _goFilter(sources: [pin.source]),
                onLongPress: () => _pinActions(pin),
              ),
              _cardRow(
                _randomFive(_state.section(scope, pin.key).items, pin.key),
                alt: _state.section(scope, pin.key).alt,
              ),
            ],
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 14, 16, 24),
              child: OutlinedButton.icon(
                onPressed: _addPinnedCategory,
                icon: const Icon(Icons.add_rounded),
                label: const Text('添加分类'),
                style: OutlinedButton.styleFrom(
                  minimumSize: const Size.fromHeight(44),
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _homeRankings() {
    final boards = _scopeBoards;
    if (_homeRankBoards.isEmpty || boards.isEmpty) {
      return const Padding(
        padding: EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Text('暂无榜单数据'),
      );
    }
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          for (final boardId in _homeRankBoards) ...[
            Expanded(child: _rankColumn(boardId)),
            if (boardId != _homeRankBoards.last) const SizedBox(width: 12),
          ],
        ],
      ),
    );
  }

  Widget _rankColumn(String boardId) {
    final board = _scopeBoards
        .where((entry) => entry.id == boardId)
        .firstOrNull;
    final cache = _state.rankingCache[boardId];
    final items = (cache?.items ?? const <RankingItem>[]).take(10).toList();
    final pinned = (_state.pinnedRankings[scope.id] ?? const []).contains(
      boardId,
    );
    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: Theme.of(context).colorScheme.surfaceContainerLow,
        borderRadius: BorderRadius.circular(14),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  board == null
                      ? boardId
                      : '${SourceSite.byId(board.source).name} · ${board.name}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontWeight: FontWeight.w700,
                    fontSize: 13,
                  ),
                ),
              ),
              IconButton(
                tooltip: '刷新本榜',
                visualDensity: VisualDensity.compact,
                constraints: const BoxConstraints.tightFor(
                  width: 30,
                  height: 30,
                ),
                padding: EdgeInsets.zero,
                onPressed: () => unawaited(_refreshRanking(boardId)),
                icon: _refreshing.containsKey('rank:$boardId')
                    ? const SizedBox(
                        width: 15,
                        height: 15,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.refresh_rounded, size: 17),
              ),
            ],
          ),
          if (cache?.updatedAt != null)
            Text(
              _timeLabel(cache!.updatedAt),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          if (items.isEmpty)
            const Padding(
              padding: EdgeInsets.symmetric(vertical: 10),
              child: Text('暂无数据'),
            ),
          for (final item in items.take(3))
            InkWell(
              onTap: () => _openDrama(item.drama),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 4),
                child: Row(
                  children: [
                    SizedBox(
                      width: 28,
                      height: 38,
                      child: DramaCover(
                        drama: item.drama,
                        repository: repository,
                        radius: 6,
                        showEpisodeBadge: false,
                        showVipBadge: false,
                      ),
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            item.drama.title,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: const TextStyle(
                              fontSize: 11.5,
                              fontWeight: FontWeight.w700,
                            ),
                          ),
                          if (item.metric.trim().isNotEmpty)
                            Text(
                              item.metric.trim(),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 10.5,
                                color: Theme.of(context).colorScheme.primary,
                              ),
                            ),
                        ],
                      ),
                    ),
                  ],
                ),
              ),
            ),
          if (items.length > 3) const Divider(height: 12),
          for (final item in items.skip(3))
            InkWell(
              onTap: () => _openDrama(item.drama),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Row(
                  children: [
                    SizedBox(
                      width: 18,
                      child: Text(
                        '${item.rank}',
                        style: TextStyle(
                          fontWeight: FontWeight.w900,
                          color: Theme.of(context).colorScheme.primary,
                        ),
                      ),
                    ),
                    Expanded(
                      child: Text(
                        item.drama.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(fontSize: 12.5),
                      ),
                    ),
                  ],
                ),
              ),
            ),
          Align(
            alignment: Alignment.centerRight,
            child: TextButton(
              onPressed: () async {
                final pins = [...?_state.pinnedRankings[scope.id]];
                if (pinned) {
                  pins.remove(boardId);
                } else {
                  pins.remove(boardId);
                  pins.add(boardId);
                  while (pins.length > 2) {
                    pins.removeAt(0);
                  }
                }
                _state.pinnedRankings[scope.id] = pins;
                await _state.save();
                if (mounted) _setState(() {});
              },
              child: Text(pinned ? '取消固定' : '固定'),
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _pinActions(_PinnedCategory pin) async {
    final action = await showModalBottomSheet<String>(
      context: context,
      builder: (sheetContext) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.edit_outlined),
              title: const Text('重命名'),
              onTap: () => Navigator.pop(sheetContext, 'rename'),
            ),
            ListTile(
              leading: const Icon(Icons.arrow_upward_rounded),
              title: const Text('上移'),
              onTap: () => Navigator.pop(sheetContext, 'up'),
            ),
            ListTile(
              leading: const Icon(Icons.arrow_downward_rounded),
              title: const Text('下移'),
              onTap: () => Navigator.pop(sheetContext, 'down'),
            ),
            ListTile(
              leading: const Icon(Icons.delete_outline_rounded),
              title: const Text('移除'),
              onTap: () => Navigator.pop(sheetContext, 'remove'),
            ),
          ],
        ),
      ),
    );
    if (action == null || !mounted) return;
    final pins = [..._pins];
    final index = pins.indexWhere((entry) => entry.key == pin.key);
    if (index < 0) return;
    if (action == 'rename') {
      final name = await _askPinName(pin.title, pin.categoryName);
      if (name == null || !mounted) return;
      pins[index] = pin.renamed(name);
    } else if (action == 'remove') {
      final confirmed = await showDialog<bool>(
        context: context,
        builder: (dialogContext) => AlertDialog(
          title: const Text('删除分类'),
          content: Text('删除「${pin.title}」？栏目数据一并清除。'),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(dialogContext, false),
              child: const Text('取消'),
            ),
            TextButton(
              onPressed: () => Navigator.pop(dialogContext, true),
              child: const Text('删除'),
            ),
          ],
        ),
      );
      if (confirmed != true || !mounted) return;
      pins.removeAt(index);
      _state.sections[scope.id]?.remove(pin.key);
      _refreshFailures.remove('${scope.id}:${pin.key}');
    } else if (action == 'up' && index > 0) {
      pins.insert(index - 1, pins.removeAt(index));
    } else if (action == 'down' && index < pins.length - 1) {
      pins.insert(index + 1, pins.removeAt(index));
    }
    _state.pinnedCategories[scope.id] = pins;
    await _state.save();
    if (mounted) _setState(() {});
  }

  Future<String?> _askPinName(String initial, String categoryName) async {
    final controller = TextEditingController(text: initial);
    final result = await showDialog<String>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('分类名称'),
        content: TextField(
          controller: controller,
          autofocus: true,
          maxLength: 20,
          decoration: InputDecoration(hintText: categoryName),
          onSubmitted: (value) => Navigator.pop(dialogContext, value),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialogContext),
            child: const Text('取消'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(dialogContext, controller.text),
            child: const Text('确定'),
          ),
        ],
      ),
    );
    controller.dispose();
    if (result == null) return null;
    final name = result.trim();
    return name == categoryName ? '' : name;
  }

  Future<void> _addPinnedCategory() async {
    final source = await showModalBottomSheet<SourceSite>(
      context: context,
      isScrollControlled: true,
      builder: (sheetContext) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            const ListTile(title: Text('选择站源')),
            for (final site in store.sources)
              ListTile(
                title: Text(site.name),
                subtitle: Text(site.description),
                onTap: () => Navigator.pop(sheetContext, site),
              ),
          ],
        ),
      ),
    );
    if (source == null || !mounted) return;
    final menu = await _menu(source.id);
    if (!mounted) return;
    final categories = menu
        .where((category) => category.id.isNotEmpty)
        .toList();
    if (categories.isEmpty) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('该站源暂无可选分类')));
      return;
    }
    final category = await showModalBottomSheet<CatalogCategory>(
      context: context,
      isScrollControlled: true,
      builder: (sheetContext) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            ListTile(title: Text('选择分类 · ${source.name}')),
            for (final entry in categories)
              ListTile(
                title: Text(entry.name),
                trailing:
                    _pins.any(
                      (pin) =>
                          pin.source == source.id && pin.categoryId == entry.id,
                    )
                    ? const Icon(Icons.check_rounded)
                    : null,
                onTap: () => Navigator.pop(sheetContext, entry),
              ),
          ],
        ),
      ),
    );
    if (category == null || !mounted) return;
    final customName = await _askPinName(category.name, category.name);
    if (customName == null || !mounted) return;
    final pin = _PinnedCategory(
      source.id,
      category.id,
      category.name,
      customName: customName,
    );
    if (_pins.any((entry) => entry.key == pin.key)) return;
    if (_pins.length >= 12) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('固定分类最多 12 个')));
      return;
    }
    _state.pinnedCategories[scope.id] = [..._pins, pin];
    await _state.save();
    if (!mounted) return;
    _setState(() {});
    unawaited(_refreshSection(pin.key));
  }
}

class _PhoneFilterPage extends StatefulWidget {
  const _PhoneFilterPage({
    super.key,
    required this.repository,
    required this.store,
    required this.onOpen,
    this.initialBigCategory,
    this.initialSources,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;
  final String? initialBigCategory;
  final List<String>? initialSources;

  @override
  State<_PhoneFilterPage> createState() => _PhoneFilterPageState();
}

class _PhoneFilterPageState extends State<_PhoneFilterPage> {
  late final _browser = CatalogBrowser(widget.repository);
  final _scroll = ScrollController();
  late Set<String> _draftSources;
  String _draftCategory = '';
  CatalogSort _draftSort = CatalogSort.source;
  String _draftRelease = '';
  String _draftYear = '';
  Set<String> _draftTags = {};
  List<CatalogCategory> _categories = const [];
  bool _categoriesLoading = false;
  List<Drama> _items = const [];
  bool _loading = false;
  bool _loadingMore = false;
  bool _hasMore = false;
  String _status = '';
  int _loadGeneration = 0;
  int _categoryGeneration = 0;
  bool _applied = false;
  // 筛选模型（本地+远程）：查看结果先瞬间出分片源本地结果，后台自动
  // force 远程、回来替换；点刷新只刷远程。续页跟随当前数据源模式：
  // 远程已应用走远程续页，远程失败保留本地走本地续页。
  bool _remotePending = false;
  bool _remoteApplied = false;

  LocalStore get store => widget.store;

  @override
  void initState() {
    super.initState();
    final visible = store.sources.map((site) => site.id).toSet();
    if (widget.initialSources != null && widget.initialSources!.isNotEmpty) {
      _draftSources = widget.initialSources!.where(visible.contains).toSet();
    } else if (widget.initialBigCategory != null) {
      _draftSources = _sourcesForBig(widget.initialBigCategory!);
    } else {
      _draftSources = visible.isEmpty ? {} : {store.sources.first.id};
    }
    _scroll.addListener(_onScroll);
    unawaited(_loadCategories());
  }

  @override
  void dispose() {
    _loadGeneration++;
    _categoryGeneration++;
    _scroll.dispose();
    super.dispose();
  }

  // 改筛选条件：取消旧的后台远程（及在途加载），旧结果不再回填。
  void _draftChanged() {
    _loadGeneration++;
    if (_remotePending || _loading || _loadingMore) {
      unawaited(widget.repository.cancelCatalog());
    }
    _remotePending = false;
    _loading = false;
    _loadingMore = false;
  }

  Set<String> _sourcesForBig(String id) {
    final visible = store.sources.map((site) => site.id).toSet();
    for (final category in _bigCategories(store.sourceScope)) {
      if (category.id == id) {
        return category.slices
            .map((slice) => slice.source)
            .where(visible.contains)
            .toSet();
      }
    }
    return visible.isEmpty ? {} : {store.sources.first.id};
  }

  SourceGroup get _group => SourceGroup(
    _draftSources.join(','),
    '筛选',
    store.sources.where((site) => _draftSources.contains(site.id)).toList(),
  );

  Future<void> _loadCategories() async {
    final generation = ++_categoryGeneration;
    setState(() => _categoriesLoading = true);
    await _browser.loadCategories(_group);
    if (!mounted || generation != _categoryGeneration) return;
    setState(() {
      _categories = _browser.categories(_group).toList();
      _categoriesLoading = false;
    });
  }

  void _onScroll() {
    if (_scroll.position.pixels > _scroll.position.maxScrollExtent - 600) {
      unawaited(_load(more: true));
    }
  }

  Future<void> _load({bool more = false, bool remoteRefresh = false}) async {
    if (_draftSources.isEmpty || _loading || _loadingMore) return;
    // 后台远程未回时不续页，避免本地页与远程页混排重复/跳条；
    // 远程回来替换后再续页，数据源一致。
    if (more && (!_hasMore || _remotePending)) return;
    final generation = ++_loadGeneration;
    final sources = {..._draftSources};
    final shardSources = sources.where(_shardSources.contains).toSet();
    final hasShard = shardSources.isNotEmpty;
    final capabilities = catalogCapabilitiesFor(sources);
    final category = composeFilterCategory(
      category: _draftCategory,
      year: capabilities.year ? _draftYear : '',
      isend: capabilities.isend
          ? switch (_draftRelease) {
              'finished' => true,
              'ongoing' => false,
              _ => null,
            }
          : null,
    );
    final sort = remoteCatalogSortParam(capabilities, _draftSort);
    final group = SourceGroup(
      sources.join(','),
      '筛选',
      store.sources.where((site) => sources.contains(site.id)).toList(),
    );
    bool alive() => mounted && generation == _loadGeneration;
    String countStatus(String label, CatalogPage page) =>
        '$label · 共 ${_items.length} 部${page.hasMore ? ' · 下拉加载更多' : ''}';

    Future<CatalogPage> phase({
      required bool force,
      required Set<String> localFirst,
      required bool stream,
    }) {
      return _browser.load(
        group,
        category: category,
        sort: sort,
        more: more,
        force: force,
        localFirstSources: localFirst,
        onProgress: stream
            ? (progress) {
                if (!alive()) return;
                setState(() {
                  _items = _visibleItems(progress.items, capabilities);
                  _status = '已返回部分站源…';
                });
              }
            : null,
      );
    }

    if (more) {
      // 续页跟随当前模式：远程已应用 force 远程续页；远程失败保留
      // 本地时分片源本地续页。浏览器会话内按 id 去重追加。
      setState(() => _loadingMore = true);
      try {
        final page = await phase(
          force: _remoteApplied,
          localFirst: _remoteApplied ? const {} : shardSources,
          stream: false,
        );
        if (!alive()) return;
        setState(() {
          _items = _visibleItems(page.items, capabilities);
          _hasMore = page.hasMore;
          _loadingMore = false;
          _status = page.warning.isEmpty
              ? countStatus(_remoteApplied ? '远程已更新' : '本地缓存', page)
              : page.warning;
        });
      } catch (error) {
        if (!alive()) return;
        setState(() {
          _loadingMore = false;
          _status = error.toString();
        });
      }
      return;
    }

    final hadItems = _items.isNotEmpty;
    setState(() {
      _loading = true;
      _applied = true;
      _remotePending = false;
      // 刷新只刷远程：已有结果保留展示，不先出本地、不清空。
      _status = remoteRefresh && hadItems ? '远程刷新中…' : '正在加载…';
    });
    try {
      if (remoteRefresh || !hasShard) {
        // 只刷远程（或无分片源本就远程流式）：不传 onProgress 时
        // 远程回来整表替换，途中不被部分站源快照冲掉已有结果。
        final page = await phase(
          force: true,
          localFirst: const {},
          stream: !remoteRefresh,
        );
        if (!alive()) return;
        setState(() {
          _items = _visibleItems(page.items, capabilities);
          _hasMore = page.hasMore;
          _loading = false;
          _remoteApplied = page.warning.isEmpty;
          _status = page.warning.isEmpty
              ? countStatus(remoteRefresh ? '远程已更新' : '远程', page)
              : hadItems
              ? '远程更新失败，已保留当前结果'
              : page.warning;
        });
        return;
      }
      // 查看结果：分片源本地瞬间出（非分片源远程流式），不等远程。
      final localPage = await phase(
        force: true,
        localFirst: shardSources,
        stream: true,
      );
      if (!alive()) return;
      setState(() {
        _items = _visibleItems(localPage.items, capabilities);
        _hasMore = localPage.hasMore;
        _loading = false;
        _remoteApplied = false;
        _remotePending = true;
        _status = countStatus('本地结果 · 远程加载中', localPage);
      });
      // 后台自动加载远程：整组 force，回来整表替换（浏览器快照已按
      // id 去重、_visibleItems 保持排序语义）；失败源保留其本地条目，
      // 全失败也保留本地结果只提示。
      final remotePage = await phase(
        force: true,
        localFirst: const {},
        stream: false,
      );
      if (!alive()) return;
      setState(() {
        _items = _visibleItems(remotePage.items, capabilities);
        _hasMore = remotePage.hasMore;
        _remotePending = false;
        _remoteApplied = remotePage.warning.isEmpty;
        _status = remotePage.warning.isEmpty
            ? countStatus('远程已更新', remotePage)
            : '远程更新失败，已保留本地结果 · 共 ${_items.length} 部';
      });
    } catch (error) {
      if (!alive()) return;
      setState(() {
        _loading = false;
        _remotePending = false;
        _status = _items.isNotEmpty
            ? '远程更新失败，已保留本地结果 · 共 ${_items.length} 部'
            : error.toString();
      });
    }
  }

  List<Drama> _visibleItems(
    List<Drama> items,
    CatalogCapabilities capabilities,
  ) {
    final view = CatalogView(
      sort: _draftSort,
      release: capabilities.isend ? '' : _draftRelease,
      tags: capabilities.tags ? _draftTags : const {},
    );
    return sortCatalog(
      items.where((drama) => store.visibleInCurrentScope(drama.source)),
      view,
      remoteSorted: remoteCatalogSortParam(capabilities, _draftSort).isNotEmpty,
    );
  }

  Widget _chips<T>(
    List<(T, String)> options,
    T selected,
    ValueChanged<T> onSelected,
  ) {
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (final option in options)
          ChoiceChip(
            label: Text(option.$2),
            selected: option.$1 == selected,
            onSelected: (_) => onSelected(option.$1),
          ),
      ],
    );
  }

  List<MapEntry<String, int>> _sortedTags(Map<String, int> tagCounts) {
    return tagCounts.entries.toList()
      ..sort((a, b) => b.value.compareTo(a.value));
  }

  @override
  Widget build(BuildContext context) {
    final capabilities = catalogCapabilitiesFor(_draftSources);
    final sorts = [
      CatalogSort.source,
      CatalogSort.name,
      ...capabilities.sorts,
    ].toSet().toList();
    final tagCounts = <String, int>{};
    if (capabilities.tags) {
      for (final drama in _items) {
        for (final tag in drama.tags) {
          tagCounts[tag] = (tagCounts[tag] ?? 0) + 1;
        }
      }
    }
    final years = [
      '',
      for (
        var year = DateTime.now().year;
        year >= DateTime.now().year - 8;
        year--
      )
        '$year',
    ];
    return SafeArea(
      child: RefreshIndicator(
        onRefresh: () => _load(remoteRefresh: true),
        child: ListView(
          controller: _scroll,
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
          children: [
            Text(
              '筛选',
              style: Theme.of(
                context,
              ).textTheme.titleLarge?.copyWith(fontWeight: FontWeight.w900),
            ),
            const SizedBox(height: 14),
            const Text('站源', style: TextStyle(fontWeight: FontWeight.w800)),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final site in store.sources)
                  FilterChip(
                    label: Text(site.name),
                    selected: _draftSources.contains(site.id),
                    onSelected: (selected) {
                      _draftChanged();
                      setState(() {
                        if (selected) {
                          _draftSources = {..._draftSources, site.id};
                        } else if (_draftSources.length > 1) {
                          _draftSources = {..._draftSources}..remove(site.id);
                        }
                        _draftCategory = '';
                      });
                      unawaited(_loadCategories());
                    },
                  ),
              ],
            ),
            const SizedBox(height: 16),
            Row(
              children: [
                const Text('分类', style: TextStyle(fontWeight: FontWeight.w800)),
                if (_categoriesLoading) ...[
                  const SizedBox(width: 10),
                  const SizedBox(
                    width: 14,
                    height: 14,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                ],
              ],
            ),
            const SizedBox(height: 8),
            _chips<String>(
              [
                ('', '全部'),
                for (final category in _categories.where(
                  (entry) => entry.id.isNotEmpty,
                ))
                  (category.id, category.name),
              ],
              _draftCategory,
              (value) {
                _draftChanged();
                setState(() => _draftCategory = value);
              },
            ),
            const SizedBox(height: 16),
            const Text('排序', style: TextStyle(fontWeight: FontWeight.w800)),
            const SizedBox(height: 8),
            _chips<CatalogSort>(
              [for (final sort in sorts) (sort, sort.label)],
              _draftSort,
              (value) {
                _draftChanged();
                setState(() => _draftSort = value);
              },
            ),
            if (capabilities.release || capabilities.isend) ...[
              const SizedBox(height: 16),
              const Text('状态', style: TextStyle(fontWeight: FontWeight.w800)),
              const SizedBox(height: 8),
              _chips<String>(
                const [('', '全部'), ('ongoing', '连载中'), ('finished', '已完结')],
                _draftRelease,
                (value) {
                  _draftChanged();
                  setState(() => _draftRelease = value);
                },
              ),
            ],
            if (capabilities.year) ...[
              const SizedBox(height: 16),
              const Text('年份', style: TextStyle(fontWeight: FontWeight.w800)),
              const SizedBox(height: 8),
              _chips<String>(
                [for (final year in years) (year, year.isEmpty ? '全部' : year)],
                _draftYear,
                (value) {
                  _draftChanged();
                  setState(() => _draftYear = value);
                },
              ),
            ],
            if (capabilities.tags && tagCounts.isNotEmpty) ...[
              const SizedBox(height: 16),
              const Text('标签', style: TextStyle(fontWeight: FontWeight.w800)),
              const SizedBox(height: 8),
              SizedBox(
                height: 72,
                child: SingleChildScrollView(
                  scrollDirection: Axis.horizontal,
                  child: Wrap(
                    direction: Axis.vertical,
                    spacing: 6,
                    runSpacing: 6,
                    children: [
                      for (final entry in _sortedTags(tagCounts))
                        FilterChip(
                          visualDensity: VisualDensity.compact,
                          materialTapTargetSize:
                              MaterialTapTargetSize.shrinkWrap,
                          label: Text(entry.key),
                          selected: _draftTags.contains(entry.key),
                          onSelected: (selected) {
                            _draftChanged();
                            setState(() {
                              _draftTags = {..._draftTags};
                              if (selected) {
                                _draftTags.add(entry.key);
                              } else {
                                _draftTags.remove(entry.key);
                              }
                            });
                          },
                        ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 20),
            Row(
              children: [
                Expanded(
                  child: FilledButton(
                    onPressed: _loading ? null : () => unawaited(_load()),
                    child: Text(_loading ? '加载中…' : '查看结果'),
                  ),
                ),
                const SizedBox(width: 8),
                OutlinedButton(
                  onPressed: _loading
                      ? null
                      : () => unawaited(_load(remoteRefresh: true)),
                  child: const Text('远程刷新'),
                ),
              ],
            ),
            if (_status.isNotEmpty) ...[
              const SizedBox(height: 12),
              Text(_status, style: Theme.of(context).textTheme.bodySmall),
              if (_remotePending) ...[
                const SizedBox(height: 6),
                const LinearProgressIndicator(minHeight: 2),
              ],
            ],
            const SizedBox(height: 16),
            if (_applied && _items.isEmpty && !_loading && !_remotePending)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 32),
                child: Center(child: Text('没有符合条件的结果')),
              ),
            GridView.builder(
              shrinkWrap: true,
              physics: const NeverScrollableScrollPhysics(),
              gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                crossAxisCount: 3,
                crossAxisSpacing: 8,
                mainAxisSpacing: 6,
                childAspectRatio: .55,
              ),
              itemCount: _items.length,
              itemBuilder: (_, index) => _PhoneDramaCard(
                drama: _items[index],
                repository: widget.repository,
                onTap: () => widget.onOpen(_items[index]),
              ),
            ),
            if (_loadingMore)
              const Padding(
                padding: EdgeInsets.all(16),
                child: Center(child: CircularProgressIndicator()),
              ),
          ],
        ),
      ),
    );
  }
}

class _PhoneDramaCard extends StatelessWidget {
  const _PhoneDramaCard({
    required this.drama,
    required this.repository,
    required this.onTap,
  });
  final Drama drama;
  final AppRepository repository;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final score = double.tryParse(drama.score.trim());
    final episodeText = drama.episodeBadge.isNotEmpty
        ? drama.episodeBadge
        : drama.episodes > 0
        ? '共${drama.episodes}集${drama.releaseStatus == 'finished' || drama.releaseStatus == 'completed' ? ' · 已完结' : ''}'
        : '';
    return InkWell(
      onTap: onTap,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Stack(
              fit: StackFit.expand,
              children: [
                DramaCover(
                  drama: drama,
                  repository: repository,
                  radius: 10,
                  showEpisodeBadge: false,
                ),
                Positioned(
                  left: 5,
                  top: 5,
                  child: Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 6,
                      vertical: 2,
                    ),
                    decoration: BoxDecoration(
                      color: Colors.black.withValues(alpha: .65),
                      borderRadius: BorderRadius.circular(4),
                    ),
                    child: Text(
                      SourceSite.byId(drama.source).name,
                      style: const TextStyle(color: Colors.white, fontSize: 10),
                    ),
                  ),
                ),
                if (score != null && score > 0)
                  Positioned(
                    right: 5,
                    top: 5,
                    child: Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 6,
                        vertical: 2,
                      ),
                      decoration: BoxDecoration(
                        color: const Color(0xFFF97316),
                        borderRadius: BorderRadius.circular(4),
                      ),
                      child: Text(
                        score.toStringAsFixed(1),
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 11,
                          fontWeight: FontWeight.w800,
                        ),
                      ),
                    ),
                  ),
                if (episodeText.isNotEmpty)
                  Positioned(
                    left: 0,
                    right: 0,
                    bottom: 0,
                    child: Container(
                      padding: const EdgeInsets.fromLTRB(7, 14, 7, 5),
                      decoration: BoxDecoration(
                        borderRadius: const BorderRadius.vertical(
                          bottom: Radius.circular(10),
                        ),
                        gradient: LinearGradient(
                          begin: Alignment.topCenter,
                          end: Alignment.bottomCenter,
                          colors: [
                            Colors.transparent,
                            Colors.black.withValues(alpha: .72),
                          ],
                        ),
                      ),
                      child: Text(
                        episodeText,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 10.5,
                        ),
                      ),
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(height: 4),
          SizedBox(
            height: 34,
            child: Text(
              drama.title,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                fontSize: 12.5,
                height: 1.35,
                fontWeight: FontWeight.w700,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _PhoneSearchPage extends StatefulWidget {
  const _PhoneSearchPage({
    super.key,
    required this.repository,
    required this.store,
    required this.onOpen,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;

  @override
  State<_PhoneSearchPage> createState() => _PhoneSearchPageState();
}

class _PhoneSearchPageState extends State<_PhoneSearchPage> {
  late final _browser = CatalogBrowser(widget.repository);
  final _controller = TextEditingController();
  final _scroll = ScrollController();
  List<Drama> _items = const [];
  bool _loading = false;
  bool _loadingMore = false;
  bool _hasMore = false;
  String _status = '';
  String _query = '';
  int _generation = 0;

  /// 已选站源 id；null 表示全选（默认）。作用域切换时页面按 scope 重建，
  /// store.sources 本身已按作用域过滤，隔离不变。
  Set<String>? _selectedSources;

  @override
  void dispose() {
    _generation++;
    _controller.dispose();
    _scroll.dispose();
    super.dispose();
  }

  List<SourceSite> get _searchSources {
    final all = widget.store.sources;
    final selected = _selectedSources;
    if (selected == null) return all;
    final picked = all.where((site) => selected.contains(site.id)).toList();
    return picked.isEmpty ? all : picked;
  }

  SourceGroup get _group => SourceGroup(
    _searchSources.map((site) => site.id).join(','),
    '搜索',
    _searchSources,
  );

  void _toggleSource(String id, bool selected) {
    final all = widget.store.sources.map((site) => site.id).toSet();
    final current = {...?_selectedSources ?? all};
    if (selected) {
      current.add(id);
    } else {
      if (current.length <= 1) return;
      current.remove(id);
    }
    setState(
      () => _selectedSources = current.length >= all.length ? null : current,
    );
    if (_query.isNotEmpty) unawaited(_search(_query));
  }

  Future<void> _search(String query, {bool more = false}) async {
    final text = query.trim();
    if (text.isEmpty) return;
    // 新搜索可打断进行中的旧搜索（改站源后重搜），旧结果按 generation 丢弃；
    // 加载更多仍要等当前页完成。
    if (more && (_loading || _loadingMore || !_hasMore)) return;
    final generation = ++_generation;
    setState(() {
      _query = text;
      _loading = !more;
      _loadingMore = more;
      _status = more ? _status : '正在搜索…';
    });
    try {
      final page = await _browser.load(
        _group,
        query: text,
        searchMode: widget.store.searchMode,
        more: more,
        // 本地模式首屏不 force，否则原生跳过分片索引只搜内存剧库。
        force: widget.store.searchMode == 'local' ? false : !more,
        onProgress: (progress) {
          if (!mounted || generation != _generation) return;
          setState(() {
            _items = _visible(progress.items);
            _status = '已返回部分站源…';
          });
        },
      );
      if (!mounted || generation != _generation) return;
      if (!more) unawaited(widget.store.rememberSearch(text));
      setState(() {
        _items = _visible(page.items);
        _hasMore = page.hasMore;
        _loading = false;
        _loadingMore = false;
        _status = page.warning.isEmpty
            ? '共 ${_items.length} 部${page.hasMore ? ' · 下拉加载更多' : ''}'
            : page.warning;
      });
    } catch (error) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _loading = false;
        _loadingMore = false;
        _status = error.toString();
      });
    }
  }

  List<Drama> _visible(List<Drama> items) => items
      .where((drama) => widget.store.visibleInCurrentScope(drama.source))
      .toList();

  @override
  Widget build(BuildContext context) {
    return SafeArea(
      child: NotificationListener<ScrollNotification>(
        onNotification: (notification) {
          if (notification.metrics.pixels >
              notification.metrics.maxScrollExtent - 600) {
            unawaited(_search(_query, more: true));
          }
          return false;
        },
        child: ListView(
          controller: _scroll,
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
          children: [
            Text(
              '搜索',
              style: Theme.of(
                context,
              ).textTheme.titleLarge?.copyWith(fontWeight: FontWeight.w900),
            ),
            const SizedBox(height: 14),
            TextField(
              controller: _controller,
              autofocus: false,
              textInputAction: TextInputAction.search,
              onSubmitted: (value) => unawaited(_search(value)),
              decoration: InputDecoration(
                hintText: '搜索剧名、演员…',
                prefixIcon: const Icon(Icons.search_rounded),
                suffixIcon: IconButton(
                  icon: const Icon(Icons.arrow_forward_rounded),
                  onPressed: () => unawaited(_search(_controller.text)),
                ),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(24),
                ),
              ),
            ),
            const SizedBox(height: 10),
            Row(
              children: [
                Text(
                  '站源 · 已选 ${_searchSources.length} 源',
                  style: const TextStyle(fontWeight: FontWeight.w800),
                ),
                const Spacer(),
                TextButton(
                  onPressed: _selectedSources == null
                      ? null
                      : () {
                          setState(() => _selectedSources = null);
                          if (_query.isNotEmpty) {
                            unawaited(_search(_query));
                          }
                        },
                  child: const Text('全选'),
                ),
              ],
            ),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: [
                for (final site in widget.store.sources)
                  FilterChip(
                    visualDensity: VisualDensity.compact,
                    label: Text(site.name),
                    selected: _searchSources.any(
                      (picked) => picked.id == site.id,
                    ),
                    onSelected: (selected) => _toggleSource(site.id, selected),
                  ),
              ],
            ),
            const SizedBox(height: 10),
            Row(
              children: [
                ChoiceChip(
                  label: const Text('远程搜索'),
                  selected: widget.store.searchMode == 'remote',
                  onSelected: (_) =>
                      unawaited(widget.store.setSearchMode('remote')),
                ),
                const SizedBox(width: 8),
                ChoiceChip(
                  label: const Text('本地缓存'),
                  selected: widget.store.searchMode == 'local',
                  onSelected: (_) =>
                      unawaited(widget.store.setSearchMode('local')),
                ),
              ],
            ),
            if (widget.store.recentSearches.isNotEmpty) ...[
              const SizedBox(height: 16),
              Row(
                children: [
                  const Expanded(
                    child: Text(
                      '最近搜索',
                      style: TextStyle(fontWeight: FontWeight.w800),
                    ),
                  ),
                  TextButton(
                    onPressed: () =>
                        unawaited(widget.store.clearRecentSearches()),
                    child: const Text('清空'),
                  ),
                ],
              ),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final text in widget.store.recentSearches)
                    ActionChip(
                      label: Text(text),
                      onPressed: () {
                        _controller.text = text;
                        unawaited(_search(text));
                      },
                    ),
                ],
              ),
            ],
            if (_status.isNotEmpty) ...[
              const SizedBox(height: 14),
              Text(_status, style: Theme.of(context).textTheme.bodySmall),
            ],
            const SizedBox(height: 16),
            if (_loading && _items.isEmpty)
              const Center(child: CircularProgressIndicator())
            else
              GridView.builder(
                shrinkWrap: true,
                physics: const NeverScrollableScrollPhysics(),
                gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
                  crossAxisCount: 3,
                  crossAxisSpacing: 8,
                  mainAxisSpacing: 6,
                  childAspectRatio: .55,
                ),
                itemCount: _items.length,
                itemBuilder: (_, index) => _PhoneDramaCard(
                  drama: _items[index],
                  repository: widget.repository,
                  onTap: () => widget.onOpen(_items[index]),
                ),
              ),
            if (_loadingMore)
              const Padding(
                padding: EdgeInsets.all(16),
                child: Center(child: CircularProgressIndicator()),
              ),
          ],
        ),
      ),
    );
  }
}

class _PhoneRankingsPage extends StatefulWidget {
  const _PhoneRankingsPage({
    super.key,
    required this.repository,
    required this.store,
    required this.state,
    required this.onOpen,
    required this.onPinChanged,
  });
  final AppRepository repository;
  final LocalStore store;
  final _PhoneHomeState state;
  final ValueChanged<Drama> onOpen;
  final VoidCallback onPinChanged;

  @override
  State<_PhoneRankingsPage> createState() => _PhoneRankingsPageState();
}

class _PhoneRankingsPageState extends State<_PhoneRankingsPage> {
  String? _source;
  String? _boardId;
  List<RankingItem> _items = const [];
  bool _loading = false;
  bool _loadingMore = false;
  bool _hasMore = false;
  int _page = 1;
  String _status = '';
  int _generation = 0;

  List<RankingBoard> get _boards {
    final visible = widget.store.sources.map((site) => site.id).toSet();
    return widget.state.boards
        .where((board) => visible.contains(board.source))
        .toList();
  }

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _initialize());
  }

  @override
  void dispose() {
    _generation++;
    super.dispose();
  }

  Future<void> _initialize() async {
    if (widget.state.boards.isEmpty) {
      try {
        widget.state.boards = await widget.repository.rankingBoards();
        await widget.state.save();
      } catch (_) {}
    }
    if (!mounted) return;
    final boards = _boards;
    if (boards.isEmpty) {
      setState(() => _status = '暂无榜单数据');
      return;
    }
    setState(() {
      _source = boards.first.source;
      _boardId = boards.first.id;
    });
    await _load();
  }

  Future<void> _load({bool more = false}) async {
    final boardId = _boardId;
    if (boardId == null || _loading || _loadingMore) return;
    if (more && !_hasMore) return;
    final generation = ++_generation;
    setState(() {
      _loading = !more;
      _loadingMore = more;
      _status = more ? _status : '正在加载…';
    });
    try {
      final page = await widget.repository.rankings(
        boardId,
        page: more ? _page + 1 : 1,
        force: !more,
      );
      if (!mounted || generation != _generation) return;
      final visibleItems = page.items
          .where(
            (item) => widget.store.visibleInCurrentScope(item.drama.source),
          )
          .toList();
      setState(() {
        _items = more ? [..._items, ...visibleItems] : visibleItems;
        _page = page.page;
        _hasMore = page.hasMore;
        _loading = false;
        _loadingMore = false;
        _status = page.warning.isEmpty
            ? '${page.updatedText}${page.hasMore ? ' · 下拉加载更多' : ''}'
            : page.warning;
      });
      if (!more) {
        widget.state.rankingCache[boardId] = (
          updatedAt: DateTime.now(),
          items: visibleItems,
        );
        await widget.state.save();
      }
    } catch (error) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _loading = false;
        _loadingMore = false;
        _status = error.toString();
      });
    }
  }

  Color _rankBadgeColor(int rank) => switch (rank) {
    1 => const Color(0xFFF97316),
    2 => const Color(0xFF14B8A6),
    3 => const Color(0xFF3B82F6),
    _ => Colors.black.withValues(alpha: .55),
  };

  Widget _rankMetaChip(String text) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
      decoration: BoxDecoration(
        color: const Color(0xFFF5EFE6),
        borderRadius: BorderRadius.circular(5),
      ),
      child: Text(
        text,
        style: const TextStyle(fontSize: 11, color: Color(0xFF6B5D4F)),
      ),
    );
  }

  /// 红果式榜单行：大竖版封面 + 左上角排名角标，右侧标题/指标/分类/简介/chip。
  /// 只展示真字段，没有的指标不凑。
  Widget _rankRow(BuildContext context, RankingItem item) {
    final drama = item.drama;
    final grey = Theme.of(context).colorScheme.onSurfaceVariant;
    final categoryLine = <String>{
      if (drama.category.trim().isNotEmpty) drama.category.trim(),
      ...drama.tags.map((tag) => tag.trim()).where((tag) => tag.isNotEmpty),
    }.take(4).join(' · ');
    final description = drama.description
        .replaceAll(RegExp(r'\s+'), ' ')
        .trim();
    final score = double.tryParse(drama.score.trim());
    final chips = <String>[
      if (score != null && score > 0) '评分${score.toStringAsFixed(1)}',
      if (drama.views.trim().isNotEmpty && drama.views.trim() != '0')
        drama.views.trim(),
      if (drama.heat.trim().isNotEmpty &&
          drama.heat.trim() != '0' &&
          !item.metric.contains(drama.heat.trim()))
        drama.heat.trim(),
      SourceSite.byId(drama.source).name,
      if (drama.episodeBadge.isNotEmpty)
        drama.episodeBadge
      else if (drama.episodes > 0)
        '共${drama.episodes}集',
    ];
    return InkWell(
      onTap: () => widget.onOpen(drama),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 80,
            height: 120,
            child: Stack(
              fit: StackFit.expand,
              children: [
                DramaCover(
                  drama: drama,
                  repository: widget.repository,
                  radius: 8,
                  showEpisodeBadge: false,
                  showVipBadge: drama.source != 'huangdou',
                ),
                Positioned(
                  left: 0,
                  top: 0,
                  child: Container(
                    constraints: const BoxConstraints(minWidth: 24),
                    padding: const EdgeInsets.symmetric(
                      horizontal: 6,
                      vertical: 3,
                    ),
                    decoration: BoxDecoration(
                      color: _rankBadgeColor(item.rank),
                      borderRadius: const BorderRadius.only(
                        topLeft: Radius.circular(8),
                        bottomRight: Radius.circular(8),
                      ),
                    ),
                    child: Text(
                      '${item.rank}',
                      textAlign: TextAlign.center,
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 13,
                        fontWeight: FontWeight.w900,
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: SizedBox(
              height: 120,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(
                        child: Text(
                          drama.title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            fontSize: 16,
                            height: 1.25,
                            fontWeight: FontWeight.w800,
                          ),
                        ),
                      ),
                      if (item.metric.isNotEmpty) ...[
                        const SizedBox(width: 8),
                        const Icon(
                          Icons.local_fire_department_rounded,
                          size: 16,
                          color: Color(0xFFF97316),
                        ),
                        const SizedBox(width: 2),
                        Text(
                          item.metric,
                          maxLines: 1,
                          style: const TextStyle(
                            fontSize: 13,
                            fontWeight: FontWeight.w800,
                            color: Color(0xFFF97316),
                          ),
                        ),
                      ],
                    ],
                  ),
                  if (categoryLine.isNotEmpty) ...[
                    const SizedBox(height: 5),
                    Text(
                      categoryLine,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12.5, color: grey),
                    ),
                  ],
                  if (description.isNotEmpty) ...[
                    const SizedBox(height: 4),
                    Text(
                      description,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12.5, color: grey),
                    ),
                  ],
                  const Spacer(),
                  Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    children: [for (final chip in chips) _rankMetaChip(chip)],
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final boards = _boards;
    final sources = boards.map((board) => board.source).toSet().toList();
    final sourceBoards = boards
        .where((board) => board.source == _source)
        .toList();
    final pinned =
        (widget.state.pinnedRankings[widget.store.sourceScope.id] ?? const [])
            .contains(_boardId);
    return SafeArea(
      child: NotificationListener<ScrollNotification>(
        onNotification: (notification) {
          if (notification.metrics.pixels >
              notification.metrics.maxScrollExtent - 600) {
            unawaited(_load(more: true));
          }
          return false;
        },
        child: ListView(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
          children: [
            Row(
              children: [
                Expanded(
                  child: Text(
                    '排行榜',
                    style: Theme.of(context).textTheme.titleLarge?.copyWith(
                      fontWeight: FontWeight.w900,
                    ),
                  ),
                ),
                IconButton(
                  tooltip: '刷新本榜',
                  onPressed: _loading ? null : () => unawaited(_load()),
                  icon: _loading
                      ? const SizedBox(
                          width: 18,
                          height: 18,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.refresh_rounded),
                ),
              ],
            ),
            const SizedBox(height: 4),
            // 站源列表平铺成一排文字 tab（红果顶部「全部/漫剧」那排的
            // 位置，我们换成选站源），横向滑动，选中加粗带下划线。
            SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Row(
                children: [
                  for (final source in sources)
                    InkWell(
                      onTap: () {
                        final first = boards
                            .where((board) => board.source == source)
                            .firstOrNull;
                        setState(() {
                          _source = source;
                          _boardId = first?.id;
                          _items = const [];
                        });
                        unawaited(_load());
                      },
                      child: Padding(
                        padding: const EdgeInsets.fromLTRB(2, 6, 18, 2),
                        child: Column(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(
                              SourceSite.byId(source).name,
                              style: TextStyle(
                                fontSize: _source == source ? 17 : 15.5,
                                fontWeight: _source == source
                                    ? FontWeight.w900
                                    : FontWeight.w500,
                                color: _source == source
                                    ? Theme.of(context).colorScheme.onSurface
                                    : Theme.of(
                                        context,
                                      ).colorScheme.onSurfaceVariant,
                              ),
                            ),
                            const SizedBox(height: 3),
                            Container(
                              width: 18,
                              height: 3,
                              decoration: BoxDecoration(
                                color: _source == source
                                    ? Theme.of(context).colorScheme.primary
                                    : Colors.transparent,
                                borderRadius: BorderRadius.circular(2),
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                ],
              ),
            ),
            const SizedBox(height: 8),
            // 榜单名一排药丸（红果第二排），横向滑动。
            SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Row(
                children: [
                  for (final board in sourceBoards)
                    Padding(
                      padding: const EdgeInsets.only(right: 8),
                      child: InkWell(
                        borderRadius: BorderRadius.circular(9),
                        onTap: () {
                          setState(() {
                            _boardId = board.id;
                            _items = const [];
                          });
                          unawaited(_load());
                        },
                        child: Container(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 14,
                            vertical: 7,
                          ),
                          decoration: BoxDecoration(
                            color: _boardId == board.id
                                ? const Color(0xFFFFEFE3)
                                : Theme.of(
                                    context,
                                  ).colorScheme.surfaceContainerLow,
                            borderRadius: BorderRadius.circular(9),
                          ),
                          child: Text(
                            board.name,
                            style: TextStyle(
                              fontSize: 14,
                              fontWeight: _boardId == board.id
                                  ? FontWeight.w800
                                  : FontWeight.w500,
                              color: _boardId == board.id
                                  ? const Color(0xFFEA580C)
                                  : Theme.of(
                                      context,
                                    ).colorScheme.onSurfaceVariant,
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ),
            if (_boardId != null)
              Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  style: TextButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 4),
                  ),
                  onPressed: () async {
                    final scopeId = widget.store.sourceScope.id;
                    final pins = [...?widget.state.pinnedRankings[scopeId]];
                    if (pinned) {
                      pins.remove(_boardId);
                    } else {
                      pins.remove(_boardId);
                      pins.add(_boardId!);
                      while (pins.length > 2) {
                        pins.removeAt(0);
                      }
                    }
                    widget.state.pinnedRankings[scopeId] = pins;
                    await widget.state.save();
                    widget.onPinChanged();
                    if (mounted) setState(() {});
                  },
                  icon: Icon(
                    pinned ? Icons.push_pin_rounded : Icons.push_pin_outlined,
                  ),
                  label: Text(pinned ? '取消固定到首页' : '固定到首页双排'),
                ),
              ),
            if (_status.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 2),
                child: Text(
                  _status,
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ),
            const SizedBox(height: 4),
            if (_loading && _items.isEmpty)
              const Center(child: CircularProgressIndicator()),
            for (final item in _items)
              Padding(
                padding: const EdgeInsets.only(bottom: 14),
                child: _rankRow(context, item),
              ),
            if (_loadingMore)
              const Padding(
                padding: EdgeInsets.all(16),
                child: Center(child: CircularProgressIndicator()),
              ),
          ],
        ),
      ),
    );
  }
}

class _PhoneMinePage extends StatelessWidget {
  const _PhoneMinePage({
    required this.repository,
    required this.store,
    required this.onOpen,
    required this.onResume,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onResume;

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: store,
      builder: (context, _) {
        final follows = [...store.followDramas]
          ..sort((a, b) {
            final na = store.followingDrama(a.id)?.newEpisodes ?? 0;
            final nb = store.followingDrama(b.id)?.newEpisodes ?? 0;
            return nb.compareTo(na);
          });
        final updatedCount = follows
            .where(
              (drama) => (store.followingDrama(drama.id)?.newEpisodes ?? 0) > 0,
            )
            .length;
        final collections = store.collectionDramas;
        final history = store.historyInScope;
        void push(Widget page) => Navigator.of(
          context,
        ).push(MaterialPageRoute<void>(builder: (_) => page));
        return SafeArea(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      '我的',
                      style: Theme.of(context).textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w900,
                      ),
                    ),
                  ),
                  IconButton(
                    key: const ValueKey('phone-mine-settings'),
                    tooltip: '设置',
                    onPressed: () => push(
                      SettingsScreen(repository: repository, store: store),
                    ),
                    icon: const Icon(Icons.settings_rounded),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              _LanCard(repository: repository, store: store, onOpen: onOpen),
              const SizedBox(height: 14),
              _entryRow(
                context,
                icon: Icons.notifications_none_rounded,
                title: '追剧',
                subtitle:
                    '${follows.length} 部${updatedCount > 0 ? ' · $updatedCount 部有更新' : ''}',
                onTap: () => push(
                  _PhoneFollowPage(
                    repository: repository,
                    store: store,
                    onOpen: onOpen,
                  ),
                ),
              ),
              _entryRow(
                context,
                icon: Icons.star_outline_rounded,
                title: '我的收藏',
                subtitle:
                    '${collections.length} 部 · ${store.favoriteFolders.length} 个收藏夹',
                onTap: () => push(
                  _PhoneCollectionPage(
                    repository: repository,
                    store: store,
                    onOpen: onOpen,
                  ),
                ),
              ),
              _entryRow(
                context,
                icon: Icons.history_rounded,
                title: '观看历史',
                subtitle: '${history.length} 条',
                onTap: () => push(
                  _PhoneHistoryPage(
                    repository: repository,
                    store: store,
                    onResume: onResume,
                  ),
                ),
              ),
              if (store.canDownload)
                _entryRow(
                  context,
                  icon: Icons.download_outlined,
                  title: '下载管理',
                  subtitle: '',
                  onTap: () => push(
                    DownloadsScreen(repository: repository, store: store),
                  ),
                ),
              _entryRow(
                context,
                icon: Icons.info_outline_rounded,
                title: '关于$appName',
                subtitle: appVersion,
                onTap: () => _showPhoneAbout(context, store),
              ),
              const SizedBox(height: 18),
              Row(
                children: [
                  const Expanded(
                    child: Text(
                      '追剧更新',
                      style: TextStyle(
                        fontSize: 16,
                        fontWeight: FontWeight.w800,
                      ),
                    ),
                  ),
                  TextButton(
                    onPressed: () => push(
                      _PhoneFollowPage(
                        repository: repository,
                        store: store,
                        onOpen: onOpen,
                      ),
                    ),
                    child: const Text('全部'),
                  ),
                ],
              ),
              if (follows.isEmpty)
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 10),
                  child: Text('还没有追剧'),
                ),
              if (follows.isNotEmpty)
                SizedBox(
                  height: 168,
                  child: ListView.separated(
                    scrollDirection: Axis.horizontal,
                    itemCount: follows.take(5).length,
                    separatorBuilder: (_, _) => const SizedBox(width: 10),
                    itemBuilder: (context, index) {
                      final drama = follows[index];
                      final newCount =
                          store.followingDrama(drama.id)?.newEpisodes ?? 0;
                      return GestureDetector(
                        onTap: () => onOpen(drama),
                        child: SizedBox(
                          width: 112,
                          child: ClipRRect(
                            borderRadius: BorderRadius.circular(12),
                            child: Stack(
                              fit: StackFit.expand,
                              children: [
                                DramaCover(
                                  drama: drama,
                                  repository: repository,
                                  radius: 12,
                                  showEpisodeBadge: false,
                                ),
                                const DecoratedBox(
                                  decoration: BoxDecoration(
                                    gradient: LinearGradient(
                                      begin: Alignment.topCenter,
                                      end: Alignment.bottomCenter,
                                      colors: [
                                        Colors.transparent,
                                        Color(0xCC000000),
                                      ],
                                      stops: [0.45, 1],
                                    ),
                                  ),
                                ),
                                if (newCount > 0)
                                  Positioned(
                                    top: 6,
                                    right: 6,
                                    child: Container(
                                      padding: const EdgeInsets.symmetric(
                                        horizontal: 6,
                                        vertical: 2,
                                      ),
                                      decoration: BoxDecoration(
                                        color: Theme.of(
                                          context,
                                        ).colorScheme.error,
                                        borderRadius: BorderRadius.circular(8),
                                      ),
                                      child: Text(
                                        '+$newCount集新',
                                        style: const TextStyle(
                                          color: Colors.white,
                                          fontSize: 10,
                                          fontWeight: FontWeight.w700,
                                        ),
                                      ),
                                    ),
                                  ),
                                Positioned(
                                  left: 8,
                                  right: 8,
                                  bottom: 8,
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    mainAxisSize: MainAxisSize.min,
                                    children: [
                                      Text(
                                        drama.title,
                                        maxLines: 2,
                                        overflow: TextOverflow.ellipsis,
                                        style: const TextStyle(
                                          color: Colors.white,
                                          fontSize: 13,
                                          fontWeight: FontWeight.w700,
                                          height: 1.25,
                                        ),
                                      ),
                                      const SizedBox(height: 2),
                                      Text(
                                        '${SourceSite.byId(drama.source).name}'
                                        '${drama.episodes > 0 ? ' · 更新到第${drama.episodes}集' : ''}',
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: const TextStyle(
                                          color: Color(0xD9FFFFFF),
                                          fontSize: 10.5,
                                        ),
                                      ),
                                    ],
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                      );
                    },
                  ),
                ),
            ],
          ),
        );
      },
    );
  }

  Widget _entryRow(
    BuildContext context, {
    required IconData icon,
    required String title,
    required String subtitle,
    required VoidCallback onTap,
  }) {
    final colors = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Material(
        color: colors.surfaceContainerLow,
        borderRadius: BorderRadius.circular(14),
        child: ListTile(
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(14),
          ),
          leading: Container(
            width: 36,
            height: 36,
            decoration: BoxDecoration(
              color: colors.primaryContainer.withValues(alpha: .55),
              borderRadius: BorderRadius.circular(10),
            ),
            child: Icon(icon, size: 20, color: colors.primary),
          ),
          title: Text(
            title,
            style: const TextStyle(fontWeight: FontWeight.w700),
          ),
          subtitle: subtitle.isEmpty ? null : Text(subtitle),
          trailing: const Icon(Icons.chevron_right_rounded),
          onTap: onTap,
        ),
      ),
    );
  }
}

String _historyTimeLabel(DateTime time) {
  final now = DateTime.now();
  final hhmm =
      '${time.hour.toString().padLeft(2, '0')}:${time.minute.toString().padLeft(2, '0')}';
  if (time.year == now.year && time.month == now.month && time.day == now.day) {
    return '今天 $hhmm';
  }
  final yesterday = now.subtract(const Duration(days: 1));
  if (time.year == yesterday.year &&
      time.month == yesterday.month &&
      time.day == yesterday.day) {
    return '昨天 $hhmm';
  }
  return '${time.month}月${time.day}日';
}

/// 观看历史独立页：只列当前作用域，点条续播，单条删除，右上清空本侧。
class _PhoneHistoryPage extends StatelessWidget {
  const _PhoneHistoryPage({
    required this.repository,
    required this.store,
    required this.onResume,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onResume;

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: store,
      builder: (context, _) {
        final history = store.historyInScope;
        return Scaffold(
          appBar: AppBar(
            title: const Text('观看历史'),
            actions: [
              if (history.isNotEmpty)
                TextButton(
                  onPressed: () async {
                    final accepted = await showDialog<bool>(
                      context: context,
                      builder: (dialogContext) => AlertDialog(
                        title: const Text('清空观看历史？'),
                        content: const Text('只清空当前作用域的记录，另一侧保留。'),
                        actions: [
                          TextButton(
                            onPressed: () =>
                                Navigator.pop(dialogContext, false),
                            child: const Text('取消'),
                          ),
                          FilledButton(
                            onPressed: () => Navigator.pop(dialogContext, true),
                            child: const Text('清空'),
                          ),
                        ],
                      ),
                    );
                    if (accepted == true && context.mounted) {
                      await saveUserChange(
                        context,
                        () => store.clearHistoryInScope(),
                      );
                    }
                  },
                  child: const Text('清空'),
                ),
            ],
          ),
          body: history.isEmpty
              ? const Center(child: Text('还没有观看记录'))
              : ListView.separated(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
                  itemCount: history.length,
                  separatorBuilder: (_, _) => const SizedBox(height: 14),
                  itemBuilder: (context, index) {
                    final entry = history[index];
                    final drama = entry.drama;
                    final progress = entry.duration > 0
                        ? (entry.position / entry.duration).clamp(0.0, 1.0)
                        : 0.0;
                    return InkWell(
                      onTap: () => onResume(drama),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: 62,
                            height: 88,
                            child: DramaCover(
                              drama: drama,
                              repository: repository,
                              radius: 8,
                              showEpisodeBadge: false,
                            ),
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  drama.title,
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis,
                                  style: const TextStyle(
                                    fontSize: 14,
                                    fontWeight: FontWeight.w700,
                                    height: 1.3,
                                  ),
                                ),
                                const SizedBox(height: 4),
                                Text(
                                  entry.finished
                                      ? '已看完'
                                      : '看到第 ${entry.episode} 集',
                                  style: TextStyle(
                                    fontSize: 12,
                                    fontWeight: FontWeight.w700,
                                    color: Theme.of(
                                      context,
                                    ).colorScheme.primary,
                                  ),
                                ),
                                const SizedBox(height: 2),
                                Text(
                                  '${SourceSite.byId(drama.source).name} · ${_historyTimeLabel(entry.updatedAt)}',
                                  style: Theme.of(context).textTheme.bodySmall,
                                ),
                                const SizedBox(height: 8),
                                ClipRRect(
                                  borderRadius: BorderRadius.circular(2),
                                  child: LinearProgressIndicator(
                                    value: progress,
                                    minHeight: 4,
                                  ),
                                ),
                              ],
                            ),
                          ),
                          IconButton(
                            tooltip: '删除这条记录',
                            visualDensity: VisualDensity.compact,
                            onPressed: () => saveUserChange(
                              context,
                              () => store.removeHistory(drama.id),
                            ),
                            icon: const Icon(Icons.close_rounded, size: 18),
                          ),
                        ],
                      ),
                    );
                  },
                ),
        );
      },
    );
  }
}

/// 收藏独立页：收藏夹横滑 tab + 三列网格，只列当前作用域。
class _PhoneCollectionPage extends StatefulWidget {
  const _PhoneCollectionPage({
    required this.repository,
    required this.store,
    required this.onOpen,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;

  @override
  State<_PhoneCollectionPage> createState() => _PhoneCollectionPageState();
}

class _PhoneCollectionPageState extends State<_PhoneCollectionPage> {
  String? _folderId; // null = 全部

  LocalStore get store => widget.store;

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: store,
      builder: (context, _) {
        final folders = store.favoriteFolders;
        final selected = folders.any((folder) => folder.id == _folderId)
            ? _folderId
            : null;
        final items = store.collectionDramas
            .where(
              (drama) =>
                  selected == null ||
                  store.favoriteFolderId(drama.id) == selected,
            )
            .toList();
        return Scaffold(
          appBar: AppBar(
            title: const Text('我的收藏'),
            actions: [
              TextButton.icon(
                onPressed: () async {
                  final name = await promptFavoriteFolderName(context);
                  if (name != null && context.mounted) {
                    await saveUserChange(
                      context,
                      () => store.createFavoriteFolder(name),
                    );
                  }
                },
                icon: const Icon(Icons.add_rounded, size: 18),
                label: const Text('新建夹'),
              ),
            ],
          ),
          body: Column(
            children: [
              SizedBox(
                height: 44,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  children: [
                    _folderTab(context, '全部', selected == null, () {
                      setState(() => _folderId = null);
                    }),
                    for (final folder in folders)
                      _folderTab(
                        context,
                        folder.name,
                        selected == folder.id,
                        () => setState(() => _folderId = folder.id),
                        onLongPress: folder.isDefault
                            ? null
                            : () => _folderActions(folder),
                      ),
                  ],
                ),
              ),
              Expanded(
                child: items.isEmpty
                    ? const Center(child: Text('这个收藏夹还没有剧'))
                    : GridView.builder(
                        padding: const EdgeInsets.fromLTRB(16, 8, 16, 28),
                        gridDelegate:
                            const SliverGridDelegateWithFixedCrossAxisCount(
                              crossAxisCount: 3,
                              crossAxisSpacing: 8,
                              mainAxisSpacing: 10,
                              childAspectRatio: .52,
                            ),
                        itemCount: items.length,
                        itemBuilder: (context, index) {
                          final drama = items[index];
                          return Stack(
                            children: [
                              Positioned.fill(
                                child: _PhoneDramaCard(
                                  drama: drama,
                                  repository: widget.repository,
                                  onTap: () => widget.onOpen(drama),
                                ),
                              ),
                              if (store.isFollowing(drama.id))
                                Positioned(
                                  left: 5,
                                  top: 28,
                                  child: Container(
                                    padding: const EdgeInsets.symmetric(
                                      horizontal: 6,
                                      vertical: 2,
                                    ),
                                    decoration: BoxDecoration(
                                      color: Colors.black.withValues(alpha: .7),
                                      borderRadius: BorderRadius.circular(4),
                                    ),
                                    child: const Text(
                                      '追剧中',
                                      style: TextStyle(
                                        color: Colors.white,
                                        fontSize: 10,
                                        fontWeight: FontWeight.w700,
                                      ),
                                    ),
                                  ),
                                ),
                            ],
                          );
                        },
                      ),
              ),
            ],
          ),
        );
      },
    );
  }

  Widget _folderTab(
    BuildContext context,
    String label,
    bool active,
    VoidCallback onTap, {
    VoidCallback? onLongPress,
  }) {
    final colors = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.only(right: 8, top: 6, bottom: 6),
      child: GestureDetector(
        onLongPress: onLongPress,
        child: ChoiceChip(
          label: Text(label),
          selected: active,
          onSelected: (_) => onTap(),
          selectedColor: colors.primaryContainer,
          labelStyle: TextStyle(
            color: active ? colors.primary : colors.onSurfaceVariant,
            fontWeight: active ? FontWeight.w700 : FontWeight.normal,
          ),
          visualDensity: VisualDensity.compact,
        ),
      ),
    );
  }

  Future<void> _folderActions(FavoriteFolder folder) async {
    final action = await showModalBottomSheet<String>(
      context: context,
      builder: (sheetContext) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.edit_outlined),
              title: const Text('改名'),
              onTap: () => Navigator.pop(sheetContext, 'rename'),
            ),
            ListTile(
              leading: const Icon(Icons.delete_outline_rounded),
              title: const Text('删除收藏夹'),
              subtitle: const Text('夹内剧集移回默认收藏，不会取消收藏'),
              onTap: () => Navigator.pop(sheetContext, 'delete'),
            ),
          ],
        ),
      ),
    );
    if (!mounted || action == null) return;
    if (action == 'rename') {
      final name = await promptFavoriteFolderName(
        context,
        title: '收藏夹改名',
        initial: folder.name,
      );
      if (name != null && mounted) {
        await saveUserChange(
          context,
          () => store.renameFavoriteFolder(folder.id, name),
        );
      }
    } else if (action == 'delete') {
      final accepted = await showDialog<bool>(
        context: context,
        builder: (dialogContext) => AlertDialog(
          title: Text('删除「${folder.name}」？'),
          content: const Text('夹内剧集会移回默认收藏，不会取消收藏，也不会进追剧。'),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(dialogContext, false),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(dialogContext, true),
              child: const Text('删除'),
            ),
          ],
        ),
      );
      if (accepted == true && mounted) {
        await saveUserChange(
          context,
          () => store.deleteFavoriteFolder(folder.id),
        );
        if (mounted && _folderId == folder.id) {
          setState(() => _folderId = null);
        }
      }
    }
  }
}

/// 追剧独立页：有更新在前，只列当前作用域，可取消追剧。
class _PhoneFollowPage extends StatelessWidget {
  const _PhoneFollowPage({
    required this.repository,
    required this.store,
    required this.onOpen,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: store,
      builder: (context, _) {
        final follows = [...store.followDramas]
          ..sort((a, b) {
            final na = store.followingDrama(a.id)?.newEpisodes ?? 0;
            final nb = store.followingDrama(b.id)?.newEpisodes ?? 0;
            return nb.compareTo(na);
          });
        return Scaffold(
          appBar: AppBar(title: const Text('追剧')),
          body: follows.isEmpty
              ? const Center(child: Text('还没有追剧'))
              : ListView.separated(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 28),
                  itemCount: follows.length,
                  separatorBuilder: (_, _) => const SizedBox(height: 14),
                  itemBuilder: (context, index) {
                    final drama = follows[index];
                    final state = store.followingDrama(drama.id);
                    final newCount = state?.newEpisodes ?? 0;
                    return InkWell(
                      onTap: () => onOpen(drama),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          SizedBox(
                            width: 62,
                            height: 88,
                            child: Stack(
                              fit: StackFit.expand,
                              children: [
                                DramaCover(
                                  drama: drama,
                                  repository: repository,
                                  radius: 8,
                                  showEpisodeBadge: false,
                                ),
                                if (newCount > 0)
                                  Positioned(
                                    top: 4,
                                    right: 4,
                                    child: Container(
                                      padding: const EdgeInsets.symmetric(
                                        horizontal: 5,
                                        vertical: 1,
                                      ),
                                      decoration: BoxDecoration(
                                        color: Theme.of(
                                          context,
                                        ).colorScheme.error,
                                        borderRadius: BorderRadius.circular(7),
                                      ),
                                      child: Text(
                                        '+$newCount集',
                                        style: const TextStyle(
                                          color: Colors.white,
                                          fontSize: 10,
                                          fontWeight: FontWeight.w700,
                                        ),
                                      ),
                                    ),
                                  ),
                              ],
                            ),
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  drama.title,
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis,
                                  style: const TextStyle(
                                    fontSize: 14,
                                    fontWeight: FontWeight.w700,
                                    height: 1.3,
                                  ),
                                ),
                                const SizedBox(height: 4),
                                Text(
                                  '${SourceSite.byId(drama.source).name}'
                                  '${drama.episodes > 0 ? ' · 更新到第${drama.episodes}集' : ''}'
                                  '${state != null ? ' · ${state.label}' : ''}',
                                  style: Theme.of(context).textTheme.bodySmall,
                                ),
                                if (newCount > 0)
                                  Padding(
                                    padding: const EdgeInsets.only(top: 4),
                                    child: Text(
                                      '$newCount 集更新',
                                      style: TextStyle(
                                        fontSize: 12,
                                        fontWeight: FontWeight.w700,
                                        color: Theme.of(
                                          context,
                                        ).colorScheme.error,
                                      ),
                                    ),
                                  ),
                              ],
                            ),
                          ),
                          TextButton(
                            onPressed: () => saveUserChange(
                              context,
                              () => store.toggleFollow(drama),
                            ),
                            child: const Text('取消追剧'),
                          ),
                        ],
                      ),
                    );
                  },
                ),
        );
      },
    );
  }
}

class _LanCard extends StatelessWidget {
  const _LanCard({
    required this.repository,
    required this.store,
    required this.onOpen,
  });
  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<Drama> onOpen;

  @override
  Widget build(BuildContext context) {
    final link = LanController.current;
    final latest = store.historyInScope.firstOrNull;
    Widget card(Widget child) => Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: Theme.of(context).colorScheme.surfaceContainerLow,
        borderRadius: BorderRadius.circular(14),
      ),
      child: child,
    );
    if (link == null) {
      return card(
        Row(
          children: [
            const Icon(Icons.devices_rounded),
            const SizedBox(width: 10),
            const Expanded(child: Text('设备同步 · 正在播放')),
            TextButton(
              onPressed: () => openLanSync(context),
              child: const Text('连接设备'),
            ),
          ],
        ),
      );
    }
    return AnimatedBuilder(
      animation: link,
      builder: (context, _) {
        final connected = link.connection != null;
        final hostTitle = link.playbackHost?.title ?? '';
        return card(
          Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  const Icon(Icons.devices_rounded),
                  const SizedBox(width: 10),
                  const Expanded(
                    child: Text(
                      '设备同步 · 正在播放',
                      style: TextStyle(fontWeight: FontWeight.w800),
                    ),
                  ),
                  Text(
                    link.connectionLabel,
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Text(
                hostTitle.isNotEmpty
                    ? '本机正在播放 $hostTitle'
                    : latest == null
                    ? '暂无正在播放的内容'
                    : '最近观看《${latest.drama.title}》第 ${latest.episode} 集',
              ),
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                children: [
                  if (latest != null)
                    FilledButton(
                      onPressed: () => onOpen(latest.drama),
                      child: const Text('同步到本机续播'),
                    ),
                  OutlinedButton(
                    onPressed: () => openLanSync(context),
                    child: Text(connected ? '推送本机播放' : '连接设备'),
                  ),
                ],
              ),
            ],
          ),
        );
      },
    );
  }
}

Future<void> _showPhoneAbout(BuildContext context, LocalStore store) {
  return showDialog<void>(
    context: context,
    builder: (dialogContext) => AboutDialog(
      applicationName: appName,
      applicationVersion: appVersion,
      applicationIcon: Image.asset('assets/logo.jpg', width: 48, height: 48),
      children: [
        const Text('好片随心看，多站源短剧聚合播放器'),
        const SizedBox(height: 12),
        const UpdateEntry(currentVersion: appVersion),
        const SizedBox(height: 12),
        const Divider(height: 1),
        const SizedBox(height: 12),
        AboutCredit(
          label: 'author : ',
          name: 'ai0by',
          url: 'https://github.com/ai0by',
          onEggTrigger: () => unawaited(_phoneEgg(context, store)),
        ),
        const SizedBox(height: 12),
        const AboutCredit(
          label: 'repository : ',
          name: 'ai0by/zhenguojianTV',
          url: 'https://github.com/ai0by/zhenguojianTV',
        ),
        const AboutSourceRepos(
          text: '来源仓库：Topkill/guoapp3 · kuoluoss/zhenguojian',
        ),
      ],
    ),
  );
}

Future<void> _phoneEgg(BuildContext context, LocalStore store) async {
  if (!store.scopeUnlocked) {
    final accepted = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => _BlackholeUnlockDialog(store: store),
    );
    if (accepted == true && context.mounted) {
      await store.unlockEgg();
    }
    return;
  }
  final action = await showDialog<String>(
    context: context,
    builder: (dialogContext) => SimpleDialog(
      title: const Text('黑洞站源'),
      children: [
        if (store.sourceScope == SourceScope.blackhole)
          SimpleDialogOption(
            onPressed: () => Navigator.pop(dialogContext, 'normal'),
            child: const Text('切回普通站源（保留解锁）'),
          )
        else
          SimpleDialogOption(
            onPressed: () => Navigator.pop(dialogContext, 'blackhole'),
            child: const Text('切换到黑洞站源'),
          ),
        SimpleDialogOption(
          onPressed: () => Navigator.pop(dialogContext, 'lock'),
          child: const Text('锁定黑洞入口'),
        ),
      ],
    ),
  );
  if (!context.mounted || action == null) return;
  if (action == 'normal') {
    await store.setSourceScope(SourceScope.normal);
  } else if (action == 'blackhole') {
    await store.setSourceScope(SourceScope.blackhole);
  } else if (action == 'lock') {
    await store.lockEgg();
  }
}

class _BlackholeUnlockDialog extends StatefulWidget {
  const _BlackholeUnlockDialog({required this.store});
  final LocalStore store;

  @override
  State<_BlackholeUnlockDialog> createState() => _BlackholeUnlockDialogState();
}

class _BlackholeUnlockDialogState extends State<_BlackholeUnlockDialog> {
  final _controller = TextEditingController();
  bool _adult = false;
  String? _error;
  bool _checking = false;

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    if (!_adult || _checking) return;
    setState(() {
      _checking = true;
      _error = null;
    });
    var unlocked = false;
    try {
      unlocked = await widget.store.unlockBlackhole(_controller.text);
    } catch (_) {
      if (mounted) {
        setState(() {
          _checking = false;
          _error = '未能保存，请重试';
        });
      }
      return;
    }
    if (!mounted) return;
    if (unlocked) {
      Navigator.pop(context, true);
    } else {
      setState(() {
        _checking = false;
        _error = '口令不正确，请重试';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('切换到黑洞站源'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          CheckboxListTile(
            contentPadding: EdgeInsets.zero,
            value: _adult,
            onChanged: (value) => setState(() => _adult = value ?? false),
            title: const Text('我已满 18 岁'),
          ),
          TextField(
            controller: _controller,
            obscureText: true,
            enabled: !_checking,
            textInputAction: TextInputAction.done,
            onSubmitted: (_) => unawaited(_submit()),
            decoration: InputDecoration(
              labelText: '口令',
              border: const OutlineInputBorder(),
              errorText: _error,
            ),
          ),
        ],
      ),
      actions: [
        TextButton(
          onPressed: _checking ? null : () => Navigator.pop(context, false),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: _adult && !_checking ? () => unawaited(_submit()) : null,
          child: const Text('切换'),
        ),
      ],
    );
  }
}
