import 'dart:math';

import 'catalog_sort.dart';
import 'core_bridge.dart';
import 'models.dart';

final _whitespace = RegExp(r'\s+');

String categoryName(String name) {
  final compact = name.trim().replaceAll(_whitespace, '');
  // Giri 条目分类是「2026年一月」，分类菜单是「一月番 / 2026年」，
  // 两边对不上会让首页舞台计数全零、分类卡建不出来（无首页）。
  final giri = RegExp(r'^\d{4}年(一月|四月|七月|十月)$').firstMatch(compact);
  if (giri != null) return '${giri[1]}番';
  return switch (compact) {
    'AI成人短剧' || 'AI短剧' => 'AI 短剧',
    'AI成人漫剧' || 'AI漫剧' => 'AI 漫剧',
    'AI换脸' => 'AI 换脸',
    'AI魔改' => 'AI 魔改',
    'AI剧' => 'AI 剧',
    '' => '未分类',
    _ => name.trim(),
  };
}

class _CatalogChoice {
  _CatalogChoice(this.category);
  final CatalogCategory category;
  final requests = <String, String>{};
}

class _CatalogEntry {
  List<Drama> items = [];
  int page = 0;
  int nextPage = 1;
  bool hasMore = true;
  bool fresh = false;
}

class _CatalogSession {
  final entries = <String, _CatalogEntry>{};
  int generation = 0;
}

/// 在线筛选站源：厂长 / 魔都双源 / 91麻豆 / Giri。
/// 这些站有有界本地目录缓存（上限 + LRU，原生层封顶），但筛选不走本地：
/// 分类 / 时间 / 搜索一律走接口参数（t/h/wd）向站方查询，不从本地缓存
/// 拼分类、不把本地条目混进在线结果，缓存只作首屏秒开与断网兜底。
/// 2048 相反：可以本地缓存并用本地缓存筛选分类，在线请求负责补新数据，
/// 所以不在这个集合里（搜索仍走在线）。没有在线搜索能力的站源（黄豆 /
/// 网果 / 黄果剧场 / 黄果旧版）保留离线搜索，本地剧库条目照关键词匹配。
///
/// 森林（senlin）/ 桃花（taohua）/ 鲨鱼（shayu）/ 155（zy155）/ 奶香香（naixx）/
/// 91麻豆（91md）/ 2048AI（2048ai）已移出本集合，改本地优先
/// 筛选：这七站的目录走分片快照缓存（同步时可按片勾选），本机剧库里
/// 有整片数据，分类直接从本地条目生成、本地条目可补充分类结果，筛选
/// 优先吃本地分片数据；新数据由原生层 / auto updater 在后台刷新，
/// 不靠筛选请求顺带拉取。搜索仍走在线（这七站都有在线搜索能力，
/// `snapshot()` 不把本地条目混进关键词结果）。
const onlineFilterSources = {
  'changzhang',
  'modu',
  'modu-r18',
  'giri',
};

/// 大库分片站源（原生 shard-store 单槽驻留索引）。多选加载时这几个源必须
/// 串行：并发请求会让单槽索引互相顶掉、反复从磁盘重建，首屏抖动。
const _shardCacheSources = {
  'senlin',
  'taohua',
  'shayu',
  'zy155',
  'naixx',
  '91md',
  '2048ai',
};

bool _serialSources(Iterable<String> ids) =>
    ids.any(_shardCacheSources.contains);

class CatalogBrowser {
  CatalogBrowser(this.repository);
  final AppRepository repository;
  final _menus = <String, List<CatalogCategory>>{};
  final _library = <String, Map<String, Drama>>{};
  final _sessions = <String, _CatalogSession>{};
  int _generation = 0;

  /// 剧库 / 分类菜单的修订号（0.9.3）：任何会影响分类列表的写入都 ++。
  int _revision = 0;
  StageData? _stage;
  String _stageSource = '';
  bool _stageAttempted = false;

  StageData? stageFor(SourceGroup group) =>
      group.sources.length == 1 && _stageSource == group.sources.first.id
          ? _stage
          : null;
  bool stageAttempted(SourceGroup group) =>
      group.sources.length == 1 &&
      _stageAttempted &&
      _stageSource == group.sources.first.id;

  Future<void> loadStage(SourceGroup group) async {
    if (group.sources.length != 1) return;
    final source = group.sources.first.id;
    try {
      final stage = await repository.stage(source);
      _stage = stage.total > 0 ? stage : null;
    } catch (_) {
      _stage = null;
    }
    _stageSource = source;
    _stageAttempted = true;
    _revision++;
  }

  void invalidateStage() {
    _stageAttempted = false;
    _stage = null;
  }
  int _choiceRevision = -1;
  final _choiceCache = <String, List<_CatalogChoice>>{};

  Future<void> cancel() {
    _generation++;
    for (final session in _sessions.values) {
      session.generation++;
    }
    return repository.cancelCatalog();
  }

  void _remember(String source, Iterable<Drama> items) {
    // 0.9.4：在线筛选站源（155/奶香香/厂长等）的条目同样要进本地剧库。
    //
    // 首页舞台（轮播 / 分类入口 / 图文混排）只读 `_library`，以前这里对
    // 在线筛选源直接 return，切到这几个源后 `_library` 恒空 → 分类计数、
    // 分类卡片、轮播候选池全是空的，舞台永远建不出来。筛选仍然走在线接口：
    // `_buildChoices` 不为这些源生成 `local:` 分类，`snapshot()` 也不把本地
    // 条目混进在线结果，缓存只用于首屏与舞台展示。
    final library = _library.putIfAbsent(source, () => {});
    for (final drama in items) {
      if (drama.source == source) {
        library[drama.id] = library[drama.id]?.merge(drama) ?? drama;
      }
    }
    _revision++;
  }

  void updateDrama(Drama drama) {
    updateDramas([drama]);
  }

  /// 浏览过的全部剧目（按站源去重汇总），0.8.4 新增。
  ///
  /// 给**本地拼音首字母搜索**用：联网搜索返回的永远只是一小撮结果，
  /// 如果用户先搜中文、再敲拼音首字母，只在那一小撮里过滤就会误判成
  /// "搜不到"。这里把已经缓存过的剧目全部拉出来当搜索池。
  ///
  /// 只读快照，调用方随便改不影响内部缓存。
  List<Drama> cachedLibrary(Iterable<String> sourceIds) {
    final seen = <String>{};
    final result = <Drama>[];
    for (final id in sourceIds) {
      for (final drama in _library[id]?.values ?? const <Drama>[]) {
        if (seen.add('${drama.source}/${drama.id}')) result.add(drama);
      }
    }
    return result;
  }

  void updateDramas(Iterable<Drama> dramas) {
    final updates = {for (final drama in dramas) drama.id: drama};
    for (final drama in updates.values) {
      final library = _library[drama.source];
      if (library?.containsKey(drama.id) == true) {
        library![drama.id] = library[drama.id]!.merge(drama);
      }
    }
    for (final session in _sessions.values) {
      for (final entry in session.entries.values) {
        entry.items = [
          for (final item in entry.items)
            updates[item.id] == null ? item : item.merge(updates[item.id]!),
        ];
      }
    }
    if (updates.isNotEmpty) _revision++;
  }

  Future<void> _each<T>(
    List<T> entries,
    Future<void> Function(T) visit, {
    bool serial = false,
  }) async {
    if (entries.isEmpty) return;
    var index = 0;
    Future<void> worker() async {
      while (index < entries.length) {
        final entry = entries[index++];
        await visit(entry);
      }
    }

    final workers = serial ? 1 : min(2, entries.length);
    await Future.wait(List.generate(workers, (_) => worker()));
  }

  Future<String?> loadCategories(
    SourceGroup group, {
    bool force = false,
    bool cacheOnly = false,
    void Function()? onCached,
  }) async {
    final failures = <String>[];
    await _each(
      group.sources,
      (source) async {
        try {
          // 0.9.3：本地剧库已经有这个站源的数据时不再重复 `cached`。
          // 首屏 `_load(useCache: true)` 刚拿过同一份整桶缓存，这里再取一次
          // 等于同样的整桶克隆 + 跨 isolate 调用白做一遍。
          if (_library[source.id]?.isNotEmpty != true) {
            final cached = await repository.cached(source.id);
            _remember(source.id, cached.items);
          }
        } catch (_) {}
        // 缓存先行：整桶缓存进库后立刻通知建舞台，不等菜单网络回来。
        onCached?.call();
        if (cacheOnly) return;
        try {
          final menu = await repository.categories(source.id, force: force);
          _menus[source.id] = menu;
          _revision++;
        } catch (_) {
          // 菜单拉失败但本地剧库有分类可兜底建卡时不报错断首页；
          // _buildChoices 会为该源生成 local: 分类，舞台照常建。
          _revision++;
          final hasLocalFallback =
              (_library[source.id]?.values ?? const <Drama>[]).any(
                (item) =>
                    item.category.trim().isNotEmpty &&
                    item.category.trim() != '未分类',
              );
          if (!hasLocalFallback && _menus[source.id] == null) {
            failures.add(source.groupName);
          }
        }
      },
      serial: _serialSources(group.sources.map((source) => source.id)),
    );
    return failures.isEmpty ? null : '部分分类暂未加载，点击重试';
  }

  /// 分类候选列表（0.9.3 加缓存）。
  ///
  /// 原来每次调用都要把 `_library` 里所有剧目扫一遍算 `categoryName`
  /// （正则 + trim），而 `HomeScreen.build` 里 `_categories` / `_hasCategoryChoice`
  /// / `_choice` 一帧就要调好几次 —— 剧库上千部时每帧白扫几千次。
  /// 结果只跟 `_menus`、`_library` 和站源列表有关，按修订号缓存即可。
  List<_CatalogChoice> _choices(SourceGroup group) {
    if (_choiceRevision != _revision) {
      _choiceRevision = _revision;
      _choiceCache.clear();
    }
    final key = group.sources.map((source) => source.id).join(',');
    final cached = _choiceCache[key];
    if (cached != null) return cached;
    final result = _buildChoices(group);
    _choiceCache[key] = result;
    return result;
  }

  List<_CatalogChoice> _buildChoices(SourceGroup group) {
    final choices = <String, _CatalogChoice>{};
    for (final source in group.sources) {
      for (final category in _menus[source.id] ?? const <CatalogCategory>[]) {
        if (category.id.isEmpty) continue;
        final name = categoryName(category.name);
        // 原生层菜单拉失败时下发的 local:<分类名> 兜底项：只能本地
        // 筛选，按 local 分类建卡，不当站方分类发请求。
        if (category.id.startsWith('local:')) {
          choices.putIfAbsent(
            name,
            () => _CatalogChoice(
              CatalogCategory('local:$name', name, local: true),
            ),
          );
          continue;
        }
        final choice = choices.putIfAbsent(
          name,
          () => _CatalogChoice(CatalogCategory('category:$name', name)),
        );
        choice.requests[source.id] = category.id;
      }
    }
    // 在线筛选源平时不从本地拼分类（筛选走接口）；但菜单缺失/只有
    // 时间分类时（线路差拉不到 class），退回本地剧库分类建卡，
    // 否则首页舞台永远建不出来。菜单恢复后自动切回站方分类。
    bool menuMissing(String sourceId) {
      final menu = _menus[sourceId];
      if (menu == null) return true;
      return !menu.any(
        (category) =>
            category.id.isNotEmpty &&
            !category.id.startsWith('h:') &&
            !category.id.startsWith('local:'),
      );
    }

    final names = {
      for (final source in group.sources)
        if (!onlineFilterSources.contains(source.id) || menuMissing(source.id))
          for (final item in _library[source.id]?.values ?? const <Drama>[])
            categoryName(item.category),
    }.toList()..sort();
    for (final name in names) {
      choices.putIfAbsent(
        name,
        () => _CatalogChoice(CatalogCategory('local:$name', name, local: true)),
      );
    }
    return choices.values.toList();
  }

  List<CatalogCategory> categories(SourceGroup group) => [
    CatalogCategory.all,
    for (final choice in _choices(group)) choice.category,
  ];

  _CatalogChoice? _choice(SourceGroup group, String category) => _choices(
    group,
  ).where((choice) => choice.category.id == category).firstOrNull;

  /// 某个分类实际覆盖组内几个站源（多选聚合时面板标注「仅 X 源」）。
  int categorySourceCount(SourceGroup group, String category) {
    final choice = _choice(group, category);
    if (choice == null) return 0;
    if (choice.category.local) return group.sources.length;
    return choice.requests.length;
  }

  ({String kind, String segment})? categorySegment(
    SourceGroup group,
    String category,
  ) {
    final choice = _choice(group, category);
    if (choice == null || choice.category.local) return null;
    final raw = choice.requests.values.toSet();
    if (raw.isEmpty) return null;
    String? kind;
    for (final value in raw) {
      final match = RegExp(r'^([hsy]):\d+$').firstMatch(value);
      if (match == null) return null;
      if (kind != null && kind != match[1]) return null;
      kind = match[1];
    }
    return (
      kind: kind!,
      segment: raw.length == 1 ? raw.first : '',
    );
  }

  /// 发现页舞台用：从**已缓存的剧库**里挑某个分类的一批剧目（0.8.38）。
  ///
  /// 刻意**不联网**。分类入口只是首页上的一张卡，为它多打几条目录请求，在
  /// 单锁的原生核心上会把首屏拖慢，也正是"刚进 App 就超时"最容易复现的路径。
  /// 剧库缓存（远端快照 + 浏览过的页面）本来就整库落盘，够撑起舞台上的分类
  /// 卡片和图文混排，断网时也照样好看。
  List<Drama> sectionItems(
    SourceGroup group,
    String name, {
    int limit = 20,
    bool Function(Drama)? where,
  }) {
    final stage = stageFor(group);
    if (stage != null && stage.sections.containsKey(name)) {
      return [
        for (final item in stage.sections[name]!)
          if (where == null || where(item)) item,
      ].take(limit).toList();
    }
    final seen = <String>{};
    final items = <Drama>[];
    for (final source in group.sources) {
      for (final item in _library[source.id]?.values ?? const <Drama>[]) {
        if (categoryName(item.category) != name) continue;
        if (where != null && !where(item)) continue;
        if (!seen.add('${item.source}/${item.id}')) continue;
        items.add(item);
        if (items.length >= limit) return items;
      }
    }
    return items;
  }

  /// 缓存里每个分类各有多少部（0.8.38）。
  ///
  /// 舞台要"随机挑几个分类做成入口"，但挑到只有 1 部剧的分类，点进去就是
  /// 一页空白。先数一下，只挑存货够的；「未分类」不算——那种栏目没人想看。
  Map<String, int> categoryCounts(SourceGroup group) {
    final stage = stageFor(group);
    if (stage != null && stage.counts.isNotEmpty) return stage.counts;
    final counts = <String, int>{};
    for (final source in group.sources) {
      for (final item in _library[source.id]?.values ?? const <Drama>[]) {
        final name = categoryName(item.category);
        if (name.isEmpty || name == '未分类') continue;
        counts[name] = (counts[name] ?? 0) + 1;
      }
    }
    return counts;
  }

  Future<CatalogPage> load(
    SourceGroup group, {
    String category = '',
    String query = '',
    String sort = '',
    // 搜索方式（0.9.5）：'remote' 远程优先 / 'local' 仅本地缓存，空等同 remote。
    String searchMode = '',
    bool television = false,
    bool more = false,
    bool force = false,
    // 分片源本地优先：这些源首屏不 force，吃本地分片+后台刷，
    // 其余源保持 force 远程；续页与首屏同源同路，数据源一致。
    Set<String> localFirstSources = const {},
    bool useCache = false,
    bool cacheOnly = false,
    void Function(CatalogPage)? onCached,
    void Function(CatalogPage)? onProgress,
  }) async {
    if (cacheOnly && (more || force || query.trim().isNotEmpty)) {
      throw AppFailure('缓存读取不能同时请求搜索或续页');
    }
    final request = ++_generation;
    for (final session in _sessions.values) {
      session.generation++;
    }
    await repository.cancelCatalog();
    if (request != _generation) throw AppFailure('已取消加载');
    final filter = parseFilterCategory(category);
    final choice = _choice(group, filter.category);
    final requests = choice != null && !choice.category.local
        ? {
            for (final entry in choice.requests.entries)
              entry.key: composeNativeCategory(entry.value, filter),
          }
        : {
            for (final source in group.sources)
              source.id: composeNativeCategory('', filter),
          };
    final key =
        '${group.sources.map((s) => s.id).join(',')}|$category|$sort|$query|$searchMode';
    final session = _sessions.putIfAbsent(key, _CatalogSession.new);
    final generation = ++session.generation;
    final failures = <String, String>{};
    final sourceOrder = requests.keys.toList();
    final serial = _serialSources(sourceOrder);
    for (final source in sourceOrder) {
      session.entries.putIfAbsent(source, _CatalogEntry.new);
    }

    CatalogPage snapshot() {
      final rows = sourceOrder
          .map((source) => session.entries[source]!.items)
          .toList();
      final items = <String, Drama>{};
      final count = rows.fold<int>(0, (count, row) => max(count, row.length));
      for (var index = 0; index < count; index++) {
        for (final row in rows) {
          if (index < row.length) items[row[index].id] = row[index];
        }
      }
      // 有在线搜索能力的站源只认站源在线返回的结果，不再把本地剧库条目
      // 按关键词混进搜索结果（以前 2048 等非在线筛选源会在这里被补进缓存
      // 条目，用户看到的就是"搜索用的是离线数据"）。分类浏览（query 为空）
      // 仍保留 2048 等站源的本地条目补充；没有在线搜索能力的站源（黄豆 /
      // 网果 / 黄果剧场 / 黄果旧版）保留离线搜索，本地条目照关键词匹配。
      if (choice != null &&
          sort.isEmpty &&
          filter.time.isEmpty &&
          filter.year.isEmpty &&
          filter.isend == null) {
        for (final source in group.sources) {
          // 在线筛选源平时不混本地条目；local: 兜底分类（菜单缺失）
          // 例外，本地条目就是该分类的全部内容。
          if (onlineFilterSources.contains(source.id) &&
              !choice.category.local) {
            continue;
          }
          final offline = !SourceSite.byId(source.id).onlineSearch;
          for (final item in _library[source.id]?.values ?? const <Drama>[]) {
            if ((choice.category.local ||
                    categoryName(item.category) == choice.category.name) &&
                (query.isEmpty ||
                    (offline &&
                        item.title.toLowerCase().contains(query.toLowerCase())))) {
              items.putIfAbsent(item.id, () => item);
            }
          }
        }
      }
      return CatalogPage(
        items.values.toList(),
        hasMore: sourceOrder.any((source) => session.entries[source]!.hasMore),
        page: sourceOrder.fold<int>(
          1,
          (page, source) => max(page, session.entries[source]!.page),
        ),
        fresh: sourceOrder.every((source) => session.entries[source]!.fresh),
        warning: failures.values.toSet().join('；'),
      );
    }

    if ((useCache || cacheOnly) && !force && !more && query.isEmpty) {
      await _each(sourceOrder, (source) async {
        try {
          final cached = await repository.cached(
            source,
            category: requests[source]!,
            sort: sort,
          );
          if (generation != session.generation || cached.items.isEmpty) return;
          final entry = session.entries[source]!;
          entry.items = cached.items;
          entry.page = cached.page;
          entry.nextPage = cached.page + 1;
          entry.hasMore = cached.hasMore || cached.warning.isNotEmpty;
          entry.fresh = cached.fresh && cached.warning.isEmpty;
          if (cached.warning.isNotEmpty) failures[source] = cached.warning;
          _remember(source, cached.items);
        } catch (error) {
          if (cacheOnly) failures[source] = error.toString();
        }
      }, serial: serial);
      if (generation != session.generation) return snapshot();
      final cached = snapshot();
      if (cached.items.isNotEmpty) onCached?.call(cached);
      if (cacheOnly) return cached;
      // 缓存先行后台刷（统一全源）：缓存新鲜直接用，不再强制在线；
      // 不新鲜也先上屏，下方 force=false 调用由原生层缓存先行返回、
      // 后台刷新合并，不阻塞首屏。手动刷新走 force=true 穿透。
      if (cached.items.isNotEmpty && cached.fresh) return cached;
    }

    await _each(sourceOrder, (source) async {
      if (generation != session.generation) return;
      final entry = session.entries[source]!;
      if (more && !entry.hasMore) return;
      final page = more ? entry.nextPage : 1;
      try {
        final result = query.trim().isNotEmpty
            ? await repository.search(
                source,
                category: requests[source]!,
                query: query,
                sort: sort,
                page: page,
                force: localFirstSources.contains(source) ? false : force,
                searchMode: searchMode,
                television: television,
              )
            : await repository.catalog(
                source,
                category: requests[source]!,
                query: query,
                sort: sort,
                page: page,
                force: localFirstSources.contains(source) ? false : force,
              );
        if (generation != session.generation) return;
        final items = <String, Drama>{
          if (more)
            for (final item in entry.items) item.id: item,
          for (final item in result.items) item.id: item,
        };
        entry.items = items.values.toList();
        entry.page = result.page;
        entry.nextPage = result.warning.isEmpty ? result.page + 1 : page;
        entry.hasMore =
            (query.isEmpty || SourceSite.byId(source).pagedSearch) &&
            (result.hasMore || result.warning.isNotEmpty);
        entry.fresh = result.fresh && result.warning.isEmpty;
        // 0.9.0：搜索结果无条件进内存剧库，不再限「query 为空」。
        //
        // 红果标签筛选依赖本地剧库统计标签，但标签只挂在详情里；用户搜出来
        // 的剧如果只在结果列表里闪一下、不进库，标签池就永远是登录首屏那批，
        // 筛选面板里根本不会出现搜索命中的标签。搜索结果本身就是站源真实
        // 返回的条目，进库比丢掉更划算。
        _remember(source, result.items);
        if (result.warning.isNotEmpty) {
          failures[source] = result.warning;
        } else {
          failures.remove(source);
        }
      } catch (error) {
        if (generation != session.generation) return;
        // 缓存兜底时保留原来的分页位置：首屏刷新失败后「加载更多」仍从
        // 缓存页码的下一页继续，而不是回到第 1 页重拉。
        entry.nextPage = !more && entry.page > 0 && entry.items.isNotEmpty
            ? entry.page + 1
            : page;
        entry.hasMore = query.isEmpty || SourceSite.byId(source).pagedSearch;
        entry.fresh = false;
        failures[source] = error.toString();
      }
      // 多源动态出结果：每完成一个站源就把当前聚合快照推给界面，
      // 配合大源串行加载，用户先看到已返回站源的结果而不是干等全部。
      if (onProgress != null &&
          sourceOrder.length > 1 &&
          generation == session.generation) {
        onProgress(snapshot());
      }
    }, serial: serial);
    final result = snapshot();
    if (result.items.isEmpty && failures.isNotEmpty) {
      throw AppFailure(result.warning);
    }
    return result;
  }
}
