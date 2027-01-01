import 'dart:async';
import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart';
import 'package:media_kit/media_kit.dart';

import 'app_layout.dart';
import 'about_credit.dart';
import 'app_bottom_navigation.dart';
import 'back_guard.dart';
import 'core_bridge.dart';
import 'catalog_filters.dart';
import 'catalog_browser.dart';
import 'catalog_auto_updater.dart';
import 'catalog_sort.dart';
import 'catalog_sort_sheet.dart';
import 'discover_stage.dart';
import 'display_mode.dart';
import 'recommendations_screen.dart';
import 'tv_home.dart';
import 'update_entry.dart';
import 'vertical_feed_screen.dart';
import 'rankings_screen.dart';
import 'detail_screen.dart';
import 'downloads_screen.dart';
import 'local_store.dart';
import 'lan_screen.dart';
import 'models.dart';
import 'remote_widgets.dart';
import 'widgets.dart';
import 'vip_icon.dart';
import 'settings_screen.dart';
import 'profiles_screen.dart';
import 'pinyin.dart';
import 'search_input.dart';
import 'sources_screen.dart';
import 'batch_download_screen.dart';
import 'batch_downloads.dart';
import 'drama_actions.dart';
import 'library_updater.dart';
import 'windows_pip.dart';
import 'saved_library.dart';
import 'phone_home.dart';

class HomeScreen extends StatefulWidget {
  const HomeScreen({
    super.key,
    required this.repository,
    required this.store,
    this.initialTab,
    this.feedPlayerFactory,
    this.onFeedReady,
  });
  final AppRepository repository;
  final LocalStore store;

  /// 初始标签下标。为空时默认打开「首页」（竖滑视频流）。
  final int? initialTab;

  /// 测试用：注入首页假播放器。
  final Player Function()? feedPlayerFactory;

  /// 首页竖滑流拿到第一批可播放视频后回调（用于关闭开屏页）。
  final VoidCallback? onFeedReady;
  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> with WidgetsBindingObserver {
  static const _recommendationCategory = 'app:recommendations';
  final _search = TextEditingController();
  final _scroll = ScrollController();
  Timer? _debounce;
  late SourceSite _source;
  bool _allSources = false;

  /// 多选站源（非空时优先于单源/全部，作为当前浏览范围）。
  List<String> _multiSources = const [];
  List<Drama> _items = [];

  /// 舞台的回调稳定引用（0.8.39 性能）。
  ///
  /// 原来每次 build 都现写 `(drama) => _openDrama(drama, resume: true)` 这样的
  /// lambda，切 tab 时即使数据没变，也必须走一遍新的函数对象 → DiscoverStage
  /// 整棵子树（轮播 + 分类宫格 + 图文）全部 didUpdateWidget + rebuild。缓存成
  /// final 字段后函数引用稳定，配合数据List不变即可整块跳过重建。
  late final ValueChanged<Drama> _stageOpen = _openDrama;
  late final ValueChanged<Drama> _stagePlay = (drama) =>
      _openDrama(drama, resume: true);
  late final ValueChanged<DiscoverCategory> _stageCategory = (entry) =>
      _changeCategory(entry.id);
  late final VoidCallback _stageRefresh = () => _refreshStage(rotate: true);
  late final VoidCallback _stageEditCategories = _editStage;

  /// 多选下载入口（0.8.40）：从顶栏挪到「全部剧集」标题行。
  ///
  /// 同样缓存成稳定引用；是否真正渲染由 build 时按当前状态判断
  /// （推荐模式 / 能不能下载），条件变化时传 null 即可。
  late final VoidCallback _stageSelect = () =>
      setState(() => _selectionMode = true);

  /// 当前生效的拼音/首字母关键词（0.8.4），空串表示没在用拼音搜索。
  ///
  /// 单独存一份而不是复用 `_search.text`：用户敲完 `hjdnz` 之后可能又手动
  /// 改了输入框但没提交，这时候列表应该保持上一次提交的结果，而不是抖成空。
  String _pinyinQuery = '';

  /// 拼音搜索的候选池 = 浏览过的全部剧目（见 `CatalogBrowser.library`）。
  List<Drama> _pinyinPool = const [];

  /// 拼音池在后台 isolate 算出的命中结果。分片同步后池子可达几十万
  /// 条，UI 线程逐条转拼音会卡死整个 App（英文搜索必现），所以
  /// `_computeVisible` 只读这份异步结果，不再同步扫描。
  List<Drama> _pinyinMatches = const [];
  int _pinyinGeneration = 0;

  void _computePinyinMatches(List<Drama> pool, String query) {
    final generation = ++_pinyinGeneration;
    _pinyinMatches = const [];
    if (query.isEmpty || pool.isEmpty) return;
    final titles = [for (final drama in pool) drama.title];
    unawaited(
      compute(pinyinMatchIndices, (titles, query)).then((indices) {
        if (!mounted ||
            generation != _pinyinGeneration ||
            query != _pinyinQuery) {
          return;
        }
        setState(() {
          _pinyinMatches = [for (final i in indices) pool[i]];
        });
      }),
    );
  }
  bool _loading = true;
  bool _loadingMore = false;
  bool _hasMore = true;
  int _generation = 0;
  int _tab = 0;
  bool _downloadVisited = false;

  /// 已经构建过的标签页。IndexedStack 会在首帧把所有子页一起构建：
  /// 追剧 / 最近观看的网格封面会立刻抢原生单锁发请求、解码图片，
  /// 与首屏目录争抢，正是「初次进入卡」的一部分；而首次点底部菜单
  /// 又要等该页首帧布局 + 封面解码，表现为点一下顿一下。
  ///
  /// 改为首帧只构建落地页，其余页在空闲时逐个预构建（见
  /// [_scheduleTabWarmup]）：启动变轻，用户点过去时页面与封面已就绪。
  final Set<int> _builtTabs = {};
  Timer? _warmupTimer;
  String _submittedQuery = '';

  /// 搜索方式（0.9.5）：'remote' 远程优先（分片大站源远程失败时降级本地
  /// 分片索引并提示），'local' 仅搜索本地缓存、不联网。搜索框下方可选，
  /// 选择结果持久化到本地设置。
  String _searchMode = 'remote';

  /// 静默重试：加载失败时不再往发现页抛错误，改为后台按退避重试。
  /// 次数用完就停，真正的原因留在「站源管理」页给用户看。
  Timer? _retryTimer;
  int _retryAttempt = 0;
  Timer? _startupTimer;

  /// 发现页顶部的「舞台」（0.8.38）：热榜轮播 / 分类入口 / 图文混排。
  ///
  /// 用户三次否掉「一排排横滑小卡」之后给的方向："按热榜找几个放上简介做轮播
  /// 滚动 / 展示多个分类页，点击进去后就是这个分类的所有剧集 / 可以有图文
  /// 混排"。三块数据全部来自本地剧库缓存，**一次网络请求都不发**——为首页装饰
  /// 多发四条目录请求，正是"刚进 App 就超时"最容易复现的路径。
  List<Drama> _billboard = const [];

  /// 轮播角标的文案（`热榜` / `新上线` / `推荐`），跟着 [_rankedBillboard] 一起算。
  String _billboardLabel = '推荐';

  /// 轮播当前窗口的起点：点「换一批」就往后挪 5 部。
  ///
  /// 候选池本身不再单独存字段（0.8.40 清理）：窗口是 `_ensureStage` 里
  /// 现算的，存一份 pool 从来没人读。
  int _billboardOffset = 0;

  /// 角标编号的起点（1 基）。窗口挪到第 2 批就是 6。
  int _billboardStartRank = 1;
  List<DiscoverCategory> _categoryCards = const [];
  List<Drama> _featured = const [];
  bool _stageBuilt = false;

  /// 舞台是否用本地分类临时建卡（菜单未回来）。菜单落地后重建换远端 id；
  /// provisional 期间不固化分类清单，避免薄缓存挑的分类被钉死。
  bool _stageProvisional = false;

  /// 0.9.4：本地剧库（当前站源组、过滤 VIP 后）是否已经攒够一屏舞台的内容。
  /// 只在 `_ensureStage` 里按当次剧库重算；库太薄（< `_minSectionItems` 部）时
  /// 不强行亮舞台，保持紧凑首页布局（首屏海报靠上）。
  bool _stageReady = false;

  /// 上一次挑中的分类名。VIP 过滤开关变化时按这份清单重算，不重新随机——
  /// 换个开关就换一批分类会显得页面在乱跳。
  List<String> _stageNames = const [];

  /// 本次会话是否已经把「首页展示分类」写回设置（0.9.0）。
  ///
  /// 只写一次：否则每次 `_ensureStage` 都把同一份清单再落一次盘，既浪费
  /// 也会在用户手动改过设置（比如勾了别的分类）后被覆盖回去。
  bool _stagePinnedOnce = false;

  /// 一个分类至少要这么多部剧才做成入口卡片：只有一两部的分类点进去是空页。
  static const _minSectionItems = 4;

  /// 分类入口最多几个：手机 2 列、桌面 3 列，6 个正好两整行。
  static const _maxCategoryCards = 6;

  /// 轮播一批几部：一屏一部，5 部正好够看、又不至于让人等太久。
  static const _billboardSize = 5;
  /// 0.9.0：分类入口不再随机挑（用户要求"首次固定就固定死"），
  /// 原来的 `_random = Random()` 已删除。
  static const _retryDelays = [
    Duration(seconds: 4),
    Duration(seconds: 12),
    Duration(seconds: 30),
    Duration(seconds: 90),
  ];
  final _categorySelections = <String, String>{};
  final _timeSelections = <String, ({String segment, String id})>{};
  final _seasonSelections = <String, ({String segment, String id})>{};
  final _giriYearSelections = <String, ({String segment, String id})>{};
  final _autoContinueCounts = <String, int>{};
  late final CatalogBrowser _browser;
  bool _searchVisible = false;
  bool _categoriesLoading = false;
  String? _categoriesError;
  int _categoryGeneration = 0;
  late final LibraryUpdater _updater;
  late final CatalogAutoUpdater _autoUpdater;
  final _changedSources = <String>{};
  final _selectedDramas = <String, Drama>{};
  Timer? _cacheRefreshTimer;
  bool _refreshingUpdatedCache = false;

  /// 已经处理过的快照同步计数（0.8.20），见 [CatalogUpdates.snapshotRevision]。
  int _seenSnapshotRevision = 0;
  bool _selectionMode = false;
  bool _showRecommendations = false;

  /// 「排序与筛选」行内面板是否展开（0.9.2：不再是底部弹窗）。
  bool _catalogPanelOpen = false;

  /// 双击「首页」标签时自增，通知竖滑流重新随机。
  final _feedRefresh = ValueNotifier<int>(0);

  /// 首页剧类筛选（0.7.2，`XQ-0106`）：all / real / comic。
  ///
  /// 用户明确限定：**只有单独选中红果时可用**；
  /// 其它源或多源（即使包含红果）都不支持——因为这些站源没有这套分类。
  String _feedGenre = 'all';

  /// 剧类选项（值, 标题, 说明）。
  static const _feedGenreOptions = <(String, String, String)>[
    ('all', '全部', '真人剧 + 漫剧 + AI 剧 混合随机'),
    ('real', '真人剧', '只刷红果真人剧'),
    ('comic', '漫剧', '漫剧 + AI 剧'),
  ];

  /// 当前是否允许使用剧类筛选：**恰好只有一个红果源**。
  bool get _feedGenreEnabled {
    final sources = _group.sources;
    return sources.length == 1 && sources.first.id == 'hongguo';
  }

  String get _feedGenreLabel => switch (_feedGenre) {
    'real' => '真人剧',
    'comic' => '漫剧',
    _ => '全部',
  };

  /// 传给竖滑流的红果分类；null = 默认三类混合。
  List<String>? get _feedHongguoGenres {
    if (!_feedGenreEnabled) return null;
    return switch (_feedGenre) {
      'real' => const ['short_play'],
      'comic' => const ['comic_series', 'ai_series'],
      _ => null,
    };
  }

  /// 打开剧类筛选弹窗（0.7.2，`XQ-0106`）。
  Future<void> _openFeedGenreSheet() async {
    if (!widget.store.sources.any((site) => site.id == 'hongguo')) {
      return;
    }
    if (!_feedGenreEnabled) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('剧类筛选只在「仅红果」时可用')));
      return;
    }
    final picked = await showModalBottomSheet<String>(
      context: context,
      builder: (sheetContext) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Padding(
              padding: EdgeInsets.fromLTRB(16, 16, 16, 8),
              child: Text(
                '剧类（仅红果）',
                style: TextStyle(fontWeight: FontWeight.w800, fontSize: 16),
              ),
            ),
            for (final option in _feedGenreOptions)
              ListTile(
                key: ValueKey('feed-genre-${option.$1}'),
                leading: Icon(
                  option.$1 == _feedGenre
                      ? Icons.radio_button_checked_rounded
                      : Icons.radio_button_off_rounded,
                ),
                title: Text(option.$2),
                subtitle: Text(option.$3),
                onTap: () => Navigator.of(sheetContext).pop(option.$1),
              ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
    if (picked == null || !mounted || picked == _feedGenre) return;
    setState(() => _feedGenre = picked);
  }

  List<SourceGroup> get _sourceGroups {
    final groups = SourceGroup.fromSources(widget.store.sources);
    return groups;
  }

  /// 多选模式下自定义的站源分组。
  SourceGroup? get _multiGroup {
    if (_multiSources.isEmpty) return null;
    final sites = widget.store.sources
        .where((site) => _multiSources.contains(site.id))
        .toList();
    if (sites.isEmpty) return null;
    // 0.6.11 修复（用户反馈"仅选两个播放器也会提示切换到全部源"）：
    //
    // 原先判据是 `sites.length == widget.store.sources.length` —— 只比**数量**。
    // 早期黄果三入口合并成一个组，勾一项就选中 3 个站点；若可用源恰好也是 3 个，
    // 数量相等 → 误判为「全部站源」。0.8.36 虽已拆开分组，这个判据仍保留：
    // 正确判据必须是**选中的 id 集合 == 可用的 id 集合**，而不是数量相等。
    final allIds = widget.store.sources.map((site) => site.id).toSet();
    final pickedIds = sites.map((site) => site.id).toSet();
    final isAll =
        allIds.length == pickedIds.length && allIds.containsAll(pickedIds);
    final name = isAll ? '全部站源' : sites.map((site) => site.entryName).join('+');
    return SourceGroup('multi', name, sites);
  }

  SourceGroup get _group {
    final multi = _multiGroup;
    if (multi != null) return multi;
    return _sourceGroups
            .where((group) => group.id == _source.groupId)
            .firstOrNull ??
        SourceGroup(_source.groupId, _source.groupName, [_source]);
  }

  bool get _onlineSearch => _group.sources.any((source) => source.onlineSearch);
  bool get _searchSuggestions =>
      _group.sources.any((source) => source.searchSuggestions);
  String get _searchHint {
    if (_searchMode == 'local') return '搜索本地缓存，不联网';
    final online = _group.sources
        .where((source) => source.onlineSearch)
        .toList();
    if (online.isEmpty) {
      // 没有在线搜索能力的站源（黄豆 / 网果 / 黄果剧场 / 黄果旧版）保留离线
      // 搜索：在已更新的本机剧库里按关键词过滤。
      return '筛选本机已更新剧库';
    }
    final names = online.map((source) => source.name).join('、');
    // 「或拼音/首字母」（0.8.4）：这个能力不写在提示里，用户不会知道。
    return online.length == _group.sources.length
        ? '搜索${names}短剧，或拼音/首字母'
        : '搜索${names}及本机剧库，或拼音/首字母';
  }

  String get _category => _categorySelections[_group.id] ?? '';
  String get _timeSlot => _timeSelections[_group.id]?.segment ?? '';
  String get _seasonSlot => _seasonSelections[_group.id]?.segment ?? '';
  String get _giriYearSlot => _giriYearSelections[_group.id]?.segment ?? '';
  List<CatalogCategory> get _categories => _browser.categories(_group);
  String get _displayCategory {
    if (_showRecommendations) return _recommendationCategory;
    if (_category.isNotEmpty) return _category;
    return _timeSelections[_group.id]?.id ??
        _seasonSelections[_group.id]?.id ??
        _giriYearSelections[_group.id]?.id ??
        '';
  }
  List<CatalogCategory> get _displayCategories => [
    CatalogCategory.all,
    if (_group.id == 'hongguo')
      const CatalogCategory(_recommendationCategory, '推荐'),
    ..._categories.where((entry) => entry.id.isNotEmpty),
  ];

  /// 是否有分类可选（0.9.2）。
  ///
  /// 站源只有一个分类（`_displayCategories` 里除「全部」外只有一项）时，
  /// 分类选择条和首页的分类模块都不展示——只有一个选项的筛选条毫无意义。
  /// 红果的「推荐」也算一项（它不是分类，但确实是筛选条上的入口）。
  bool get _hasCategoryChoice =>
      _displayCategories.where((entry) => entry.id.isNotEmpty).length > 1;

  Future<void> _loadCategories({
    bool force = false,
    bool cacheOnly = false,
    bool silent = false,
  }) async {
    final generation = ++_categoryGeneration;
    final group = _group;
    setState(() {
      // 0.8.37：后台静默刷新不亮分类加载态。
      _categoriesLoading = !silent;
      _categoriesError = null;
    });
    final error = await _browser.loadCategories(
      group,
      force: force,
      cacheOnly: cacheOnly,
      onCached: () {
        if (mounted && generation == _categoryGeneration && group.id == _group.id) {
          _ensureStage(allowLocal: true);
        }
      },
    );
    if (!mounted ||
        generation != _categoryGeneration ||
        group.id != _group.id) {
      return;
    }
    setState(() {
      _categoriesLoading = false;
      _categoriesError = error;
    });
    for (final selections in [
      _timeSelections,
      _seasonSelections,
      _giriYearSelections,
    ]) {
      final selected = selections[group.id];
      if (selected != null &&
          !_categories.any((entry) => entry.id == selected.id)) {
        selections.remove(group.id);
      }
    }
    // provisional 阶段用户点了本地分类卡：菜单回来后同名分类 id 换成
    // category:，静默 remap 不踢回全部（列表已是该分类内容）。
    if (_category.startsWith('local:')) {
      final name = _category.substring('local:'.length);
      final remote = _categories.where(
        (entry) => entry.id == 'category:$name',
      );
      if (remote.isNotEmpty) {
        _categorySelections[group.id] = remote.first.id;
      }
    }
    if (!_showRecommendations &&
        _category.isNotEmpty &&
        (!_hasCategoryChoice ||
            !_categories.any((entry) => entry.id == _category))) {
      _changeCategory('');
    }
    // 菜单落地：provisional 本地卡换远端 id 重建；用户未配置分类时
    // 清掉 provisional 挑的名字，远端菜单下重新挑满。
    if (_stageProvisional) {
      _stageBuilt = false;
      if (widget.store.discoverSections.isEmpty) _stageNames = const [];
    }
    _ensureStage(allowLocal: true);
  }

  /// 是否处于多选站源视图（0.9.0）。
  ///
  /// 用户要求：多选时**不展示轮播、不展示分类模块**，只按最新发布时间排一个
  /// 聚合列表。轮播和分类入口都是"按某个站源的口径"算出来的（热度标准、
  /// 分类体系各不相同），多源混在一起讲不清是什么榜、什么类。
  bool get _multiView => _group.sources.length > 1;

  /// 舞台是否展示：只在"全部"分类、非搜索、非推荐页时出现，且**单选**站源。
  ///
  /// 选了具体分类就说明用户想看那一类的完整列表，这时候再在顶上堆轮播和
  /// 分类入口是干扰。
  ///
  /// 注意这里判的是"**有没有在搜索**"，不是 `_onlineSearch`——后者表示
  /// "当前站源支持在线搜索"这个**能力**，恒为真，拿它当开关会让舞台永远不出现
  /// （0.8.38 第一版就踩了这个坑，回归用例直接抓到）。
  bool get _stageVisible =>
      !_multiView &&
      !_showRecommendations &&
      _submittedQuery.isEmpty &&
      _search.text.trim().isEmpty &&
      _category.isEmpty &&
      _timeSlot.isEmpty &&
      _seasonSlot.isEmpty &&
      _giriYearSlot.isEmpty &&
      // 0.9.2：单分类站源没有分类模块，但轮播仍要展示；多分类站源沿用
      // 旧口径（分类卡没建起来就不亮舞台，避免只有轮播的半成品）。0.9.4
      // 的兜底是让「剧库够一屏但每类凑不满 4 部」时也建出分类卡（见
      // `_ensureStage`），而不是让没分类的剧库只亮一个轮播。
      (_categoryCards.isNotEmpty ||
          (!_hasCategoryChoice && _billboard.isNotEmpty));

  /// 组装发现页舞台（0.8.38）：热榜轮播 + 分类入口 + 图文混排。
  ///
  /// 数据全部来自 [CatalogBrowser.sectionItems] / [CatalogBrowser.categoryCounts]
  /// 读的本地剧库缓存，**一次网络请求都不发**，所以这里是同步的：算完直接
  /// `setState`，进首页就看得见。
  ///
  /// [allowLocal] 控制能不能用"仅存在于本地缓存"的分类（`local:`）。正常情况下
  /// 只认上游分类（`category:`）——那样点分类入口进的是站源自己的分类页，
  /// 左侧筛选条上对应的 chip 也会跟着点亮。只有分类菜单彻底没拿到（离线首启）
  /// 时才退而用本地分类兜底。
  void _ensureStage({bool allowLocal = false}) {
    if (_stageBuilt || !mounted) return;
    // 舞台聚合先行：原生回计数+每类前4+轮播池，Dart 不持整库全扫。
    // 聚合为空（测试夹具/未同步）时走原本地逻辑兜底。
    if (!_multiView && !_browser.stageAttempted(_group)) {
      final group = _group;
      unawaited(
        _browser.loadStage(group).then((_) {
          if (mounted && group.id == _group.id) {
            _stageBuilt = false;
            _ensureStage(allowLocal: true);
          }
        }),
      );
      return;
    }
    // 0.9.0：多选站源不建舞台（无轮播、无分类入口），直接清空即可。
    if (_multiView) {
      _stageBuilt = true;
      _stageReady = false;
      if (_billboard.isNotEmpty || _categoryCards.isNotEmpty) {
        setState(() {
          _billboard = const [];
          _categoryCards = const [];
          _featured = const [];
          _stageNames = const [];
          _billboardOffset = 0;
          _billboardStartRank = 1;
        });
      }
      return;
    }
    final counts = _browser.categoryCounts(_group);
    final entries = [
      for (final entry in _displayCategories)
        if (entry.id.isNotEmpty && !entry.id.startsWith('app:')) entry,
    ];
    // 0.8.40：远端分类（`category:`）和本地分类（`local:`）都要进候选。
    //
    // 之前只收 `category:` 前缀的，用户勾的分类如果只在本地缓存里有
    // （远端分类菜单没有这个名字，`CatalogBrowser` 会补成 `local:X`），
    // 就会被下面的 `byName.containsKey(name)` 直接丢掉 —— 用户看到的是
    // "首页展示勾了 6 个，舞台上只出来 3 个"。
    final remote = [
      for (final entry in entries)
        if (entry.id.startsWith('category:')) entry,
    ];
    // 分类菜单还没回来时先别建舞台，否则会把 `local:` 钉成最终 id。
    if (remote.isEmpty && !allowLocal) return;
    if (entries.isEmpty) return;
    // 远端排前面：同名时取远端，点进去走网络分类能拿到更全的列表；
    // 按名字去重，否则同名分类在候选池里出现两次、宫格里出两张一样的卡。
    final available = <CatalogCategory>[];
    final seenNames = <String>{};
    for (final entry in [...remote, ...entries]) {
      if (seenNames.add(entry.name)) available.add(entry);
    }
    _stageBuilt = true;
    _stageProvisional = remote.isEmpty;
    final stageTotal = _browser.stageFor(_group)?.total ?? 0;
    _stageReady =
        stageTotal >= _minSectionItems ||
        _browser
                .cachedLibrary([for (final source in _group.sources) source.id])
                .where(_dramaVisible)
                .length >=
            _minSectionItems;

    // 0.9.2：站源只有一个分类时不展示首页分类模块，只留轮播（+ 图文混排）。
    final showShelf = _hasCategoryChoice;
    final cards = <DiscoverCategory>[];
    if (!showShelf) {
      _stageNames = const [];
    } else {
      final byName = <String, CatalogCategory>{
        for (final entry in available) entry.name: entry,
      };
      // 优先沿用上次挑中的分类（VIP 开关重算时走这条路），否则用用户勾选，
      // 再否则自动挑——本次会话内固定，别每帧都换。
      //
      // 0.8.39：**别在这儿按存货把分类过滤掉**。之前 `entries` 只留 counts>=4
      // 的分类，而站源菜单里大部分分类在本地缓存里只有 1–3 部，于是用户在
      // 「首页展示」里勾了一堆，最后永远只剩那一个存货达标的——"不管怎么
      // 设置都只有一个分类"。现在菜单里的分类全都算候选，用户勾的照单全收。
      var names = [
        for (final name in _stageNames)
          if (byName.containsKey(name)) name,
      ];
      if (names.isEmpty) {
        names = [
          for (final name in widget.store.discoverSections)
            if (byName.containsKey(name)) name,
        ];
      }
      if (names.isEmpty) {
        // 没配过才自动挑（0.9.0）：**按存货从多到少取前 N 个，不再随机**。
        //
        // 用户反馈"首页分类老是变"：原来这里是 `take(12)..shuffle(_random)`
        // 再 `take(_maxCategoryCards)`，每次冷启动/切源重算都是另一组。
        // 现在纯确定性挑选 —— 同一份剧库算出来永远是同一批，再配合下面的
        // 「选中后写回 discoverSections」，第一次看到的分类就固定死了。
        // 并列时按名称排，保证结果稳定（sort 本身不稳定）。
        final pool =
            available.where((entry) => (counts[entry.name] ?? 0) > 0).toList()
              ..sort((a, b) {
                final byCount = (counts[b.name] ?? 0).compareTo(
                  counts[a.name] ?? 0,
                );
                return byCount != 0 ? byCount : a.name.compareTo(b.name);
              });
        names = [for (final entry in pool.take(_maxCategoryCards)) entry.name];
      }
      _stageNames = names.take(_maxCategoryCards).toList();

      // 0.9.0：把这次算出来的分类**固化**到本地设置里。
      //
      // 用户要求"首次固定下来就固定死"。之后 `_stageNames` 的优先级最高，
      // 就算剧库存货变了、换了作用域，也不会自己换一批分类；只有用户在
      // 「首页展示」里改，或按「换一批」时才会变。
      //
      // 必须在**这一帧画完之后**再写：`setDiscoverSections` 会立刻通知
      // `LocalStore` 的监听者，而在 `_ensureStage` 里同步 setState 会让当前
      // 这帧多出一次重建 —— 回归用例（刷新按钮旋转）就是在第二次重建里
      // 多渲染出一张重复卡片而挂掉的。
      // 0.9.3 修复：只在用户**从没配过**（`discoverSections` 为空）时把自动
      // 挑出来的清单固化下来。用户已经保存过的配置绝不在这里回写。
      //
      // 以前条件写成「`_stageNames` 和已保存列表不一致就写回」：升级后首次
      // 启动、分类菜单还没回来（`byName` 只有本地缓存里的分类）、切站源 /
      // 作用域时，已保存分类里暂时对不上名字的那些会被 `byName.containsKey`
      // 过滤掉，`_stageNames` 变成过滤后的子集，紧接着被当成新配置写回 ——
      // 用户看到的就是「每次更新后原有首页分类保存丢失」。现在对不上的分类
      // 只是这次不展示，保存的清单原样保留，等菜单 / 站源恢复后自动回来。
      final pinned = widget.store.discoverSections;
      if (!_stageProvisional &&
          !_stagePinnedOnce &&
          pinned.isEmpty &&
          _stageNames.isNotEmpty) {
        _stagePinnedOnce = true;
        final names = _stageNames;
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (mounted) unawaited(widget.store.setDiscoverSections(names));
        });
      }

      for (final name in _stageNames) {
        final items = _browser.sectionItems(
          _group,
          name,
          limit: _minSectionItems,
          where: _dramaVisible,
        );
        // 自动挑的必须够 4 部才上，避免随机挑到冷门；用户明确勾过的就算本地
        // 一部都没有也给入口（点进去会走网络加载那一类的完整列表，不是空白页）。
        final explicit = widget.store.discoverSections.contains(name);
        if (!explicit && items.length < _minSectionItems) continue;
        cards.add(
          DiscoverCategory(
            id: byName[name]!.id,
            name: name,
            count: counts[name] ?? items.length,
            items: items,
          ),
        );
      }
      // 0.9.4：缓存薄（每个分类只有 1–3 部）时上面一个都凑不够 4 部，分类卡
      // 会全被跳过 → 整个舞台不显示（切到新站源/刚缓存几页时必现）。这里兜
      // 底：剧库整体够一屏内容（`_stageReady`）时，只要分类里确实有货就上卡，
      // 数量少也总比空舞台强；剧库只有一两部时保持紧凑布局，不亮空舞台。
      if (cards.isEmpty && _stageReady) {
        for (final name in _stageNames) {
          final items = _browser.sectionItems(
            _group,
            name,
            limit: _minSectionItems,
            where: _dramaVisible,
          );
          if (items.isEmpty) continue;
          cards.add(
            DiscoverCategory(
              id: byName[name]!.id,
              name: name,
              count: counts[name] ?? items.length,
              items: items,
            ),
          );
        }
      }
    }

    final billboard = _rankedBillboard();

    // 轮播窗口：点「换一批」往后挪 5 部；装不下 5 部时回到第 1 批，
    // 这样角标编号永远是真实存在的名次（不会出现「热榜 19」）。
    final start = _billboardOffset + _billboardSize <= billboard.pool.length
        ? _billboardOffset
        : 0;
    final window = billboard.pool.length <= _billboardSize
        ? billboard.pool
        : [
            for (var index = 0; index < _billboardSize; index++)
              billboard.pool[(start + index) % billboard.pool.length],
          ];

    // 图文混排：每张分类卡片各出第一部（第一轮），不够再出第二轮。
    // 这样混排里的剧覆盖多个分类，不会五条全是同一类。
    //
    // 去重只针对**轮播当前这一屏**的 5 部——早先拿整个候选池去重，站源剧库
    // 不大时候选池就等于全库，分类卡里的剧全被当成"已经在轮播里了"，
    // 图文混排整块消失（0.8.38 回归用例抓到）。
    final taken = {for (final drama in window) '${drama.source}/${drama.id}'};
    final featured = <Drama>[];
    for (var round = 0; round < 3 && featured.length < 3; round++) {
      for (final card in cards) {
        if (round >= card.items.length) continue;
        final drama = card.items[round];
        if (!taken.add('${drama.source}/${drama.id}')) continue;
        featured.add(drama);
        if (featured.length >= 3) break;
      }
    }

    setState(() {
      _billboardOffset = start;
      _billboardStartRank = start + 1;
      _billboard = window;
      _billboardLabel = billboard.label;
      _categoryCards = cards;
      _featured = featured;
    });
  }

  /// 热榜：本地剧库按热度（没有热度就看播放量、集数）排前 5。
  ///
  /// 为什么不直接打榜单接口：榜单是一次真实网络请求，而舞台是首屏第一屏的
  /// 内容——0.8.38 之前"刚进 App 就超时"就是首屏请求叠在一起造成的。热度
  /// 字段在剧库里本来就有，本地排序零成本，断网也有内容。
  ///
  /// **没有榜单数据的站源要有兜底**（用户 0.8.38 反馈）：不少站源根本没有
  /// 热度字段，全零时按热度排等于"随便排"，角标却还写着"热榜"，明显不对。
  /// 所以按数据情况分三档，文案也跟着换：
  /// - 有 ≥3 部带热度 → 按热度排，角标「热榜」；
  /// - 没有热度但有 ≥3 部带上线时间 → 按上线时间倒序，角标「新上线」；
  /// - 什么都没有 → 保持剧库原始顺序（快照本身就是新到旧），角标「推荐」。
  ({List<Drama> pool, String label}) _rankedBillboard() {
    final stage = _browser.stageFor(_group);
    if (stage != null && stage.billboard.isNotEmpty) {
      return (
        pool: stage.billboard.where(_dramaVisible).toList(),
        label: stage.label,
      );
    }
    final library = _browser
        .cachedLibrary([for (final source in _group.sources) source.id])
        .where(_dramaVisible)
        .toList();
    double heat(Drama drama) =>
        catalogMetric(drama.heat) ?? catalogMetric(drama.views) ?? 0;
    final hot = [
      for (final drama in library)
        if (heat(drama) > 0) drama,
    ];
    final dated = [
      for (final drama in library)
        if (DateTime.tryParse(drama.onlineDate) != null) drama,
    ];

    final ranked = [...library];
    var label = '推荐';
    if (hot.length >= 3) {
      label = '热榜';
      ranked.sort((a, b) {
        final byHeat = heat(b).compareTo(heat(a));
        if (byHeat != 0) return byHeat;
        return b.episodes.compareTo(a.episodes);
      });
    } else if (dated.length >= 3) {
      label = '新上线';
      ranked.sort((a, b) {
        final left = DateTime.tryParse(a.onlineDate);
        final right = DateTime.tryParse(b.onlineDate);
        if (left != null && right != null && left != right) {
          return right.compareTo(left);
        }
        if (left == null && right != null) return 1;
        if (left != null && right == null) return -1;
        return b.episodes.compareTo(a.episodes);
      });
    }

    // 轮播要放简介：优先挑有简介又有封面的，够 3 部才用这个池子。
    final rich = [
      for (final drama in ranked)
        if (drama.cover.isNotEmpty && drama.description.trim().isNotEmpty)
          drama,
    ];
    return (pool: rich.length >= 3 ? rich : ranked, label: label);
  }

  /// VIP 过滤开关 / 更新落地后重算舞台（0.8.38）。
  ///
  /// [rotate] 为真表示用户按了「换一批」：轮播窗口往后挪一批，其余不变。
  void _refreshStage({bool rotate = false}) {
    // 0.9.4：舞台为空时也要重建。以前这里直接 return，切源后舞台没建出来
    // 的话，刷新 / 自动更新落地都救不回来。
    if (rotate) _billboardOffset += _billboardSize;
    if (!rotate) _browser.invalidateStage();
    _stageBuilt = false;
    _ensureStage(allowLocal: true);
  }

  /// 「首页展示分类」多选面板（0.8.38）。
  Future<void> _editStage() async {
    final available = _displayCategories
        .where((entry) => entry.id.isNotEmpty && !entry.id.startsWith('app:'))
        .toList();
    if (available.isEmpty) return;
    final initial = {for (final card in _categoryCards) card.name};
    final result = await showModalBottomSheet<Set<String>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      builder: (_) => SectionPickerSheet(
        categories: available,
        initial: initial.isEmpty
            ? {for (final entry in available.take(4)) entry.name}
            : initial,
      ),
    );
    if (result == null || !mounted) return;
    await saveUserChange(
      context,
      () => widget.store.setDiscoverSections(result.toList()),
    );
    if (!mounted) return;
    setState(() {
      _stageBuilt = false;
      _stageReady = false;
      _stageNames = const [];
      _billboard = const [];
      _billboardOffset = 0;
      _billboardStartRank = 1;
      _categoryCards = const [];
      _featured = const [];
    });
    _ensureStage(allowLocal: true);
    if (_scroll.hasClients) _scroll.jumpTo(0);
  }

  Future<void> _refreshCatalog() async {
    if (widget.repository.supportsSourceManagement) {
      // 0.8.37：更新在后台静默进行，不再往发现页亮任何横幅 / 进度。
      // 正在更新时重复点按直接忽略——任务结束会自行无感刷新列表。
      // 这里刻意不顺手 `_load()`：任务结束时 `onCatalogChanged` 会触发缓存
      // 重载，这里再发一次会多打一轮目录请求（回归测试抓到的）。
      if (_group.sources.any((source) => _updater.busy(source.id))) return;
      _pauseCatalog();
      await _updater.update(_group.sources);
      // 0.8.38：刷新完把舞台也重建一遍，否则轮播和分类入口还挂着旧数据，
      // 用户点完刷新会觉得"什么都没发生"。
      if (mounted) _refreshStage();
      return;
    }
    await _loadCategories(force: true);
    if (!mounted) return;
    await _load(force: true);
    if (mounted) _refreshStage();
  }

  /// 上次触发重建时的「站源更新忙碌态」签名（0.9.3）。
  ///
  /// 首页构建只用到 `_updater.busy()`（刷新按钮禁用态）；更新任务跑起来后
  /// 进度字段每 2 秒都在变，以前每次通知都 `setState` 重建整页。只有忙碌态
  /// 真的变化才需要重建。
  String? _updaterBusySignature;

  void _updateChanged() {
    if (!mounted) return;
    final signature = [
      for (final source in _group.sources) _updater.busy(source.id) ? '1' : '0',
    ].join();
    if (signature == _updaterBusySignature) return;
    _updaterBusySignature = signature;
    setState(() {});
  }

  /// 剧集快照灌进了新剧库（0.8.20：只在手动同步后触发）：按站源走一次缓存重读。
  ///
  /// 复用 [_catalogUpdated] 的合并逻辑 —— 它已经处理了「只补更新、不打断
  /// 当前列表和已选剧集」的细节，没必要再写一份。
  void _snapshotApplied() {
    if (!mounted) return;
    for (final site in widget.store.sources) {
      _catalogUpdated(site.id);
    }
  }

  void _catalogUpdated(String source) {
    if (!mounted) return;
    _changedSources.add(source);
    _cacheRefreshTimer?.cancel();
    _cacheRefreshTimer = Timer(const Duration(milliseconds: 100), () {
      unawaited(_reloadUpdatedCache());
    });
  }

  Future<void> _reloadUpdatedCache() async {
    if (_refreshingUpdatedCache) return;
    _refreshingUpdatedCache = true;
    final epoch = widget.store.profileEpoch;
    try {
      while (mounted &&
          _changedSources.isNotEmpty &&
          epoch == widget.store.profileEpoch) {
        final sources = Set.of(_changedSources);
        _changedSources.clear();
        final updates = <String, Drama>{};
        for (final source in sources) {
          if (!widget.store.allowsSource(source)) continue;
          try {
            final cached = await widget.repository.cached(source);
            for (final drama in cached.items) {
              if (widget.store.allowsSource(drama.source)) {
                updates[drama.id] = drama;
              }
            }
          } catch (error) {
            // 0.8.37：自动更新后的缓存重读失败不再写进发现页的错误态，
            // 否则用户会看到一条莫名其妙的「重试」横幅。后台静默跳过，
            // 站源管理页会独立展示该站源的真实健康状态。
            debugPrint('更新后读取缓存失败（静默）：$error');
          }
        }
        if (!mounted || epoch != widget.store.profileEpoch) return;
        _browser.updateDramas(updates.values);
        setState(() {
          _items = [
            for (final item in _items)
              updates[item.id] == null ? item : item.merge(updates[item.id]!),
          ];
          for (final id in _selectedDramas.keys.toList()) {
            if (updates[id] != null) {
              _selectedDramas[id] = _selectedDramas[id]!.merge(updates[id]!);
            }
          }
        });
        await saveUserChange(
          context,
          () => widget.store.refreshDramas(updates.values),
        );
        if (!mounted || epoch != widget.store.profileEpoch) return;
        if (_group.sources.any((source) => sources.contains(source.id))) {
          await _loadCategories(cacheOnly: true, silent: true);
          if (mounted &&
              !_loading &&
              !_loadingMore &&
              (!_onlineSearch || _search.text.trim().isEmpty)) {
            await _load(cacheOnly: true, silent: true);
          }
        }
        // 后台更新落地后舞台也要跟着换新（0.8.38）：轮播热度、分类入口的
        // 存量都是缓存里算的，不重算就一直挂着更新前的数据。
        if (mounted) _refreshStage();
      }
    } finally {
      _refreshingUpdatedCache = false;
    }
  }

  /// AppBar 的站源入口：点开**弹窗**，勾选后按「确定」才生效。
  ///
  /// 0.6.11 改版（用户反馈）：
  /// 原先是 `PopupMenuButton`，**点一下菜单项就立刻生效并重载列表**，导致：
  /// ① 想选 3 个源要来回点 3 次，每次都会触发重载，界面卡顿；
  /// ② 中途误点无法取消，只能再点回来；
  /// ③ 下拉菜单在手机上偏窄、勾选状态不明显。
  /// 现在改为**底部弹窗 + 勾选 + 确定/取消**：弹窗内随便勾，只有按「确定」
  /// 才写回并重载一次，中途可按「取消」或点遮罩放弃。
  Widget _sourceMenu() {
    final enabled = widget.store.sources.isNotEmpty;
    return SourceSwitchPill(
      key: const ValueKey('source-switch'),
      label: _group.name,
      count: _group.sources.length,
      onPressed: enabled ? _openSourceSheet : null,
    );
  }

  /// 打开站源选择弹窗（0.6.11 新增，0.9.0 加作用域切换）。
  ///
  /// 弹窗内维护**临时**选中集合，只有按「确定」才调用 [_applyMultiSources]。
  /// 作用域切换（普通 ↔ 黑洞）也走同一条"临时"路径：弹窗里点了切换后
  /// 列表立刻变，但只有按「确定」才真正落盘；按「取消」等于没切过。
  Future<void> _openSourceSheet() async {
    if (widget.store.sources.isEmpty) return;
    // 0.9.0：弹窗内的作用域切换是本地状态，可能先改了存档（首次输口令时
    // `unlockBlackhole` 会直接落盘）。用打开弹窗前的值做基准，弹窗关闭后
    // 无论「确定」还是「取消」，只要存档作用域变了就把页面状态同步过去。
    final scopeBefore = widget.store.sourceScope;
    // 当前已选中的 group id 集合：多选时取 `_multiSources`，单选时取当前源。
    final initial = <String>{
      if (_multiSources.isNotEmpty)
        for (final site in widget.store.sources)
          if (_multiSources.contains(site.id)) site.groupId,
      if (_multiSources.isEmpty) _source.groupId,
    };
    // TV 上用**居中对话框**而不是底部弹窗：
    // 底部弹窗在 16:9 电视上离视线中心太远，且容易被底部过扫描裁掉；
    // 同时遥控器的焦点在居中卡片里横向移动更自然。
    final television = AppLayout.isTelevision(context);
    final ({SourceScope scope, Set<String> ids})? result;
    if (television) {
      result = await showDialog<({SourceScope scope, Set<String> ids})>(
        context: context,
        barrierColor: Colors.black.withValues(alpha: .66),
        builder: (dialogContext) => Dialog(
          backgroundColor: Colors.transparent,
          elevation: 0,
          insetPadding: EdgeInsets.symmetric(
            horizontal: 48,
            vertical: MediaQuery.sizeOf(dialogContext).height < 600 ? 12 : 32,
          ),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 760),
            child: _SourcePickerSheet(
              groups: _sourceGroups,
              initial: initial,
              allSources: _allScopeSites,
              scope: widget.store.sourceScope,
              onScope: _requestScopeSwitch,
              scopeSwitchUnlocked: widget.store.eggUnlocked,
              television: true,
            ),
          ),
        ),
      );
    } else {
      result = await showModalBottomSheet<({SourceScope scope, Set<String> ids})>(
        context: context,
        backgroundColor: Colors.transparent,
        isScrollControlled: true,
        builder: (sheetContext) => SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
            child: _SourcePickerSheet(
              groups: _sourceGroups,
              initial: initial,
              allSources: _allScopeSites,
              scope: widget.store.sourceScope,
              onScope: _requestScopeSwitch,
              scopeSwitchUnlocked: widget.store.eggUnlocked,
            ),
          ),
        ),
      );
    }
    if (result == null || !mounted) {
      // 用户在弹窗里输入过口令（存档作用域已变）又点了取消：把首页状态
      // 同步到新作用域，避免「列表还是旧作用域的源、站源却已换了一批」。
      if (mounted && widget.store.sourceScope != scopeBefore) {
        await _applyScope(widget.store.sourceScope);
      }
      return;
    }
    // 先按目标作用域展开勾选的分组；作用域变了就走一次性落盘 + 单次重载
    // （0.9.2：原来先 _applyScope 落盘+重载一次、再 _applyMultiSources
    // 又写盘+重载一次，切换时明显卡顿/闪一下）。
    final ids = <String>[
      for (final site in _scopeSites(result.scope))
        if (result.ids.contains(site.groupId)) site.id,
    ];
    if (result.scope != scopeBefore) {
      await _applyScope(result.scope, ids: ids);
      return;
    }
    if (ids.isEmpty) {
      // 一个都没勾 = 恢复单选当前源（不允许"什么都不选"的空状态）。
      _changeSource(_sourceOfScope());
      return;
    }
    await _applyMultiSources(ids);
  }

  /// 打开「关于」对话框（0.9.3 彩蛋改造）。
  ///
  /// 关于页只保留两个可点击链接（项目仓库 + 作者），其它仓库只展示灰色
  /// 仓库名；长按作者 3 秒触发彩蛋，解锁后站源弹窗才出现切换黑洞站源的入口。
  Future<void> _showAbout() => showDialog<void>(
    context: context,
    builder: (_) => _AboutAppDialog(
      store: widget.store,
      applicationName: appName,
      applicationVersion: AppLayout.versionOf(context),
      onLocked: _eggLocked,
    ),
  );

  /// 某个作用域下**可展示**的站点全集（权限放行 + 用户展示开关 + 作用域过滤）。
  ///
  /// 直接复用 `LocalStore.sources` 的过滤顺序，但作用域可换 ——
  /// 弹窗里切换作用域时 `store` 还没落盘，得按"目标作用域"现算。
  List<SourceSite> _scopeSites(SourceScope scope) {
    final blackhole = scope == SourceScope.blackhole;
    return SourceSite.displayValues
        .where((site) => widget.store.allowsSource(site.id))
        .where((site) => widget.store.isSourceVisible(site.id))
        .where((site) => SourceSite.isBlackhole(site.id) == blackhole)
        .toList();
  }

  /// 两个作用域的并集（权限放行 + 用户展示开关），交给站源弹窗自己按
  /// `_scope` 过滤 —— 弹窗内的切换是本地状态，只有全集才能保证切完
  /// 立刻看到新作用域的站源（0.9.0）。
  List<SourceSite> get _allScopeSites => SourceSite.displayValues
      .where((site) => widget.store.allowsSource(site.id))
      .where((site) => widget.store.isSourceVisible(site.id))
      .toList();

  /// 当前作用域里"仍然存在"的单选源；不存在就退回该作用域第一个。
  SourceSite _sourceOfScope() {
    final sites = widget.store.sources;
    return sites.where((site) => site.id == _source.id).firstOrNull ??
        sites.firstOrNull ??
        _source;
  }

  /// 用户点「切换到…站源」后的完整流程（0.9.0）：确认 → 口令 → 返回目标作用域。
  ///
  /// [current] 是**弹窗当前展示的作用域**（不是存档里的值）：弹窗内允许
  /// 连续切换多次而尚未按「确定」，按它取反才能切回去。
  ///
  /// - 切到**普通**：不用口令，一句确认就切（用户要求所有小字去掉）。
  /// - 切到**黑洞**：首次要口令（[LocalStore.scopeUnlocked] 落过就跳过），
  ///   每次都要一句确认 —— "是否已满 18 岁"就体现在这条确认里。
  ///
  /// 返回 null = 用户取消，作用域不动。
  Future<SourceScope?> _requestScopeSwitch(SourceScope current) async {
    final target = current == SourceScope.blackhole
        ? SourceScope.normal
        : SourceScope.blackhole;
    final toBlackhole = target == SourceScope.blackhole;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: Text(toBlackhole ? '切换到黑洞站源？' : '切换到普通站源？'),
        content: Text(
          toBlackhole ? '已满 18 岁并确认切换？' : '将离开黑洞站源，确认切换？',
        ),
        actions: [
          TextButton(
            key: const ValueKey('scope-cancel'),
            onPressed: () => Navigator.pop(dialogContext, false),
            child: const Text('取消'),
          ),
          FilledButton(
            key: const ValueKey('scope-confirm'),
            onPressed: () => Navigator.pop(dialogContext, true),
            child: const Text('确认切换'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return null;
    if (!toBlackhole || widget.store.scopeUnlocked) return target;
    final unlocked = await showDialog<bool>(
      context: context,
      builder: (_) => BlackholePasswordDialog(
        onSubmit: widget.store.unlockBlackhole,
      ),
    );
    if (unlocked != true || !mounted) return null;
    return target;
  }

  /// 把作用域落盘，并把选择收敛到新作用域里合法的源上（0.9.0）。
  ///
  /// 0.9.2：作用域、解锁位、单选源、多选集合合并成**一次**存储提交，
  /// 页面只 setState / 重载一次；[ids] 是弹窗里新勾选的站点 id，
  /// 传空表示只切作用域（例如输完口令又取消）。
  Future<void> _applyScope(SourceScope scope, {List<String> ids = const []}) async {
    final sites = _scopeSites(scope);
    final picked = <String>[
      for (final site in sites)
        if (ids.contains(site.id)) site.id,
    ];
    final multi = picked.length > 1 ? picked : const <String>[];
    final singleId = picked.length == 1
        ? picked.first
        : (sites.where((site) => site.id == _source.id).firstOrNull?.id ??
              sites.firstOrNull?.id ??
              _source.id);
    final single = SourceSite.byId(singleId);
    await saveUserChange(context, () async {
      await widget.store.setScopeAndSources(
        scope: scope,
        source: single.id,
        multiSources: multi,
        allSources: false,
      );
      await _resetCatalogViewFor(picked.isNotEmpty ? picked : [single.id]);
    });
    if (!mounted || widget.store.sourceScope != scope) return;
    _adoptScope(single, multi);
  }

  /// 彩蛋被重新锁定（0.9.3，关于页再次长按作者 3 秒）：store 已在
  /// [LocalStore.lockEgg] 里切回普通作用域 + 红果，这里按同一套换源流程
  /// 把首页收敛到新作用域并重载，避免页面还停在黑洞那批站源上。
  Future<void> _eggLocked() async {
    if (!mounted) return;
    await _resetCatalogViewFor([_sourceOfScope().id]);
    if (!mounted || widget.store.sourceScope != SourceScope.normal) return;
    _adoptScope(_sourceOfScope(), widget.store.multiSources);
  }

  /// 作用域 / 站源已落盘后，把首页状态切到新选择并重载列表（0.9.3 抽出，
  /// 供 [_applyScope] 与 [_eggLocked] 共用）。
  void _adoptScope(SourceSite single, List<String> multi) {
    _debounce?.cancel();
    _search.clear();
    widget.repository.invalidateCovers(
      keepSources: multi.isNotEmpty ? multi.toSet() : {single.id},
    );
    setState(() {
      _source = single;
      _multiSources = multi;
      _allSources = false;
      _showRecommendations = false;
      _selectionMode = false;
      _catalogPanelOpen = false;
      _selectedDramas.clear();
      _feedGenre = 'all';
      _items = [];
      _hasMore = true;
      _submittedQuery = '';
      _pinyinQuery = '';
      _pinyinPool = const [];
      // 换了一批站源 = 换了一套分类与舞台，全部重建。
      _stageBuilt = false;
      _stageReady = false;
      _stageNames = const [];
      _billboard = const [];
      _billboardOffset = 0;
      _billboardStartRank = 1;
      _categoryCards = const [];
      _featured = const [];
    });
    if (_scroll.hasClients) _scroll.jumpTo(0);
    _load(useCache: true);
    _loadCategories();
  }

  /// 切换到「多选站源」状态：同时聚合勾选的若干个源。
  ///
  /// 勾选数量语义：
  /// - 0 个：回到单选（使用 [_source]）。
  /// - 1 个：等价单选，直接切到该源。
  /// - ≥2 个：多选聚合，`_multiSources` 生效。
  Future<void> _applyMultiSources(List<String> ids) async {
    final available = widget.store.sources
        .where((site) => ids.contains(site.id))
        .map((site) => site.id)
        .toList();
    if (available.isEmpty) {
      setState(() {
        _multiSources = const [];
        _allSources = false;
      });
      await widget.store.setMultiSources(const []);
      return;
    }
    if (available.length == 1) {
      final leavingMulti =
          _multiSources.isNotEmpty || widget.store.multiSources.isNotEmpty;
      setState(() {
        _multiSources = const [];
        _allSources = false;
      });
      await widget.store.setMultiSources(const []);
      if (!mounted) return;
      // 0.8.10：从多选退到单选必须强制重载，否则"目标源恰好就是原来的单选源"时
      // `_changeSource` 会直接返回，列表还停在上一次的多源聚合结果。
      _changeSource(SourceSite.byId(available.first), force: leavingMulti);
      return;
    }
    widget.repository.invalidateCovers(keepSources: available.toSet());
    setState(() {
      _multiSources = available;
      _allSources = false;
      // 多选分组不是「红果」，推荐流对它是无意义的；留着 `_showRecommendations`
      // 还会让紧接着的 `_load` 在开头直接 return，页面一样不刷新。
      _showRecommendations = false;
      _selectionMode = false;
      _catalogPanelOpen = false;
      _selectedDramas.clear();
    });
    await widget.store.setMultiSources(available);
    await _resetCatalogViewFor();
    if (!mounted) return;
    if (_scroll.hasClients) _scroll.jumpTo(0);
    _load(useCache: true);
    _loadCategories();
  }

  /// 把"想进的分类"落到一个当前真实存在的 id 上（0.8.38）。
  ///
  /// 分类入口的 id 是建舞台时算出来的；中途换了站源、或重新拉了分类菜单，
  /// 那个 `category:xxx` 可能已经不在菜单里。这时候直接拿它去 `_load`，
  /// `_choice` 会返回 null，请求退化成"整库第一页"——用户看到的就是"点了
  /// 分类却没进分类页"。所以这里兜一层：菜单里没有就退回同名的本地分类
  /// （`local:xxx`），至少列表会被真正筛住、筛选条上的 chip 也能点亮。
  String _resolveCategory(String id) {
    if (id.isEmpty) return '';
    final categories = _displayCategories;
    if (categories.any((entry) => entry.id == id)) return id;
    if (id.startsWith('category:')) {
      final local = 'local:${id.substring('category:'.length)}';
      if (categories.any((entry) => entry.id == local)) return local;
    }
    return id;
  }

  /// [keepPanel] 面板内点选时保持筛选面板展开（与分类条同状态）。
  /// [clearSlots] 点「全部」是否连时间/季度/年份槽一起清：分类条
  /// 「全部」清（rc.3 语义），面板分类组「全部」只清分类一维。
  void _changeCategory(
    String category, {
    bool keepPanel = false,
    bool clearSlots = true,
  }) {
    category = _resolveCategory(category);
    if (category == _recommendationCategory && _group.id == 'hongguo') {
      if (_showRecommendations) return;
      _pauseCatalog();
      setState(() {
        _showRecommendations = true;
        _selectionMode = false;
        _catalogPanelOpen = keepPanel && _catalogPanelOpen;
        _selectedDramas.clear();
        _search.clear();
        _searchVisible = false;
        _submittedQuery = '';
      });
      return;
    }
    final segment = _browser.categorySegment(_group, category);
    if (segment != null && segment.segment.isNotEmpty) {
      final selections = switch (segment.kind) {
        'h' => _timeSelections,
        's' => _seasonSelections,
        _ => _giriYearSelections,
      };
      final toggleOff =
          !_showRecommendations &&
          selections[_group.id]?.segment == segment.segment;
      _debounce?.cancel();
      setState(() {
        _showRecommendations = false;
        _selectionMode = false;
        _catalogPanelOpen = keepPanel && _catalogPanelOpen;
        _selectedDramas.clear();
        if (toggleOff) {
          selections.remove(_group.id);
        } else {
          selections[_group.id] = (segment: segment.segment, id: category);
          if (segment.kind == 'h') _seasonSelections.remove(_group.id);
          if (segment.kind == 's') _timeSelections.remove(_group.id);
        }
        _items = [];
        _hasMore = true;
      });
      widget.repository.invalidateCovers(
        keepSources: _group.sources.map((site) => site.id).toSet(),
      );
      if (_scroll.hasClients) _scroll.jumpTo(0);
      _load(useCache: true);
      return;
    }
    final clearingAll = category.isEmpty;
    if (!clearingAll && _category == category && !_showRecommendations) {
      return;
    }
    if (clearingAll &&
        !_showRecommendations &&
        _category.isEmpty &&
        (!clearSlots ||
            (_timeSlot.isEmpty &&
                _seasonSlot.isEmpty &&
                _giriYearSlot.isEmpty))) {
      return;
    }
    _debounce?.cancel();
    setState(() {
      _showRecommendations = false;
      _selectionMode = false;
      _catalogPanelOpen = keepPanel && _catalogPanelOpen;
      _selectedDramas.clear();
      _categorySelections[_group.id] = category;
      if (clearingAll && clearSlots) {
        _timeSelections.remove(_group.id);
        _seasonSelections.remove(_group.id);
        _giriYearSelections.remove(_group.id);
      }
      _items = [];
      _hasMore = true;
    });
    widget.repository.invalidateCovers(
      keepSources: _group.sources.map((site) => site.id).toSet(),
    );
    if (_scroll.hasClients) _scroll.jumpTo(0);
    _load(useCache: true);
  }

  void _swipeCategory(DragEndDetails details) {
    // 0.9.2：没有分类可选（站源只有一个分类）时不响应左右滑切换。
    if (!_hasCategoryChoice) return;
    final velocity = details.primaryVelocity ?? 0;
    if (velocity.abs() < 240) return;
    final categories = _displayCategories;
    final index = categories.indexWhere(
      (entry) => entry.id == _displayCategory,
    );
    final next = index + (velocity < 0 ? 1 : -1);
    if (next >= 0 && next < categories.length) {
      _changeCategory(categories[next].id);
    }
  }

  void _toggleSearch() {
    if (AppLayout.isTelevision(context)) {
      _televisionSearch();
      return;
    }
    if (_showRecommendations) _changeCategory('');
    final hadQuery = _search.text.isNotEmpty;
    setState(() {
      _searchVisible = !_searchVisible;
      if (!_searchVisible) _search.clear();
    });
    if (!_searchVisible && hadQuery) _searchChanged('');
  }

  void _openRankings() {
    _pauseCatalog();
    unawaited(_openRankingsThenSync());
  }

  /// 排行榜页退出后重读本地缓存（0.9.0：热度双向同步）。
  ///
  /// 排行榜每次进入都强制走远程，native 侧拿到新热度后会写回本地剧库
  /// （`absorbRankingsLocked`）。这里等页面退出再重读一次缓存并重建舞台，
  /// 用户从榜单回来就能看到轮播和「热度」排序跟着变了 —— 而首页本身
  /// 依然一次网络请求都不发。
  Future<void> _openRankingsThenSync() async {
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => RankingsScreen(
          repository: widget.repository,
          store: widget.store,
          initialGroup: _group.id,
        ),
      ),
    );
    if (!mounted) return;
    await _load(useCache: true);
    if (!mounted) return;
    _refreshStage();
  }

  Future<void> _manageSources() async {
    _pauseCatalog();
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => SourcesScreen(
          repository: widget.repository,
          store: widget.store,
          initialSource: _source.id,
        ),
      ),
    );
    if (!mounted) return;
    await _loadCategories();
    if (mounted && (!_onlineSearch || _submittedQuery.isEmpty)) {
      await _load(useCache: true);
    }
  }

  Future<void> _chooseDisplayMode() => chooseDisplayMode(context, widget.store);

  /// 电视搜索的「热门搜索」词（0.8.3）。
  ///
  /// 取当前剧库里**真实存在**的片名，而不是写死的营销词——
  /// 无输入法的盒子上，用户点一下就能搜到眼前这部；写死的词很可能搜不到东西，
  /// 点了等于白点。
  List<String> get _televisionHotSearches {
    final seen = <String>{};
    final result = <String>[];
    for (final drama in _items) {
      final title = drama.title.trim();
      if (title.isEmpty || !seen.add(title)) continue;
      result.add(title);
      if (result.length >= 10) break;
    }
    return result;
  }

  Future<void> _televisionSearch() async {
    final submission = await showDialog<TelevisionSearchSubmission>(
      context: context,
      builder: (_) => TelevisionSearchDialog(
        initialValue: _search.text,
        searchMode: _searchMode,
        title: _multiSources.isNotEmpty
            ? '搜索已选站源'
            : _onlineSearch
            ? '搜索${_group.name}短剧'
            : '筛选当前已加载短剧',
        recentSearches: widget.store.recentSearches,
        hotSearches: _televisionHotSearches,
        onCancel: () => unawaited(widget.repository.cancelSuggestions()),
        suggestions: _searchSuggestions ? widget.repository.suggestions : null,
      ),
    );
    if (submission != null && mounted) {
      if (submission.mode != _searchMode) {
        final next = submission.mode == 'local' ? 'local' : 'remote';
        setState(() => _searchMode = next);
        unawaited(
          saveUserChange(context, () => widget.store.setSearchMode(next)),
        );
      }
      _submitSearch(submission.query);
    }
  }

  /// 电视返回键（0.8.1，0.8.7 改为"再按一次退出"，0.8.9 修回首页焦点）。
  ///
  /// 逐层退让：选择模式 → 退出选择；不在首页 → 回首页（**并把左侧菜单的
  /// 焦点一并移回「首页」**）；搜索有词 → 清空搜索；都没有 → 第一次按提示、
  /// 两秒内再按一次才退出应用。
  ///
  /// 0.8.7 不再弹"是否退出"对话框：电视上返回键会先把对话框关掉，
  /// 下一次返回又被同一条逻辑重新弹出来，用户绕不出去。
  ///
  /// 0.8.9 修两个真机问题：
  /// 1. 在「发现」页按返回，偶尔直接弹"再按一次退出"。部分盒子一次按键会
  ///    同时产生键盘事件和系统 `popRoute`，两条都走到这里：第一条把页面退回
  ///    首页，第二条到达时 `_tab` 已经是首页，于是被当成"在首页按返回"。
  ///    现在把去重窗口放宽到 [_backRepeatWindow]（见下方 `_backGuard` 的注释），
  ///    同一次按键的第二条事件在入口就被丢掉，不会再往下逐层退让。
  /// 2. 界面退回首页了，但左侧菜单的光标还停在「最近观看」上。
  ///    现在退回首页时显式把焦点交给「首页」那一项（[_focusNavItem]）。
  Future<void> _televisionBack() async {
    if (!_backGuard.claim()) return;
    if (_selectionMode) {
      _cancelSelection();
      return;
    }
    // 0.8.9：发现页里打开的"推荐分类"是一层子页面，先退这一层，
    // 再退到首页，否则一次返回会连跳两级。
    //
    // 这里必须走 `_changeCategory('')` 而不是裸 `setState`：后者只把标记翻掉，
    // 列表里仍是推荐内容，而且不会重新拉取分类数据（`_changeCategory` 会清空
    // `_items`、重置分页、回滚滚动位置并 `_load`）。
    if (_showRecommendations) {
      _changeCategory('');
      return;
    }
    if (_tab != _feedIndex) {
      _changeTab(_feedIndex);
      _focusNavItem(_feedIndex);
      return;
    }
    if (_search.text.isNotEmpty || _pinyinQuery.isNotEmpty) {
      _clearSearch();
      return;
    }
    _armExit();
  }

  /// 左侧菜单每项的焦点节点（0.8.9）。
  ///
  /// 为什么需要：`IndexedStack` 只切换显示页，左侧菜单始终在树里，
  /// 焦点会**留在原来那一项**上。返回键退回首页时如果不显式移焦，
  /// 光标就停在「最近观看」上，和当前页面不一致。
  final Map<int, FocusNode> _navFocusNodes = {};

  FocusNode _navFocusNode(int tab) => _navFocusNodes.putIfAbsent(
    tab,
    () => FocusNode(debugLabel: 'tv-nav-focus-$tab'),
  );

  /// 把左侧菜单焦点移到指定项（下一帧，等页面切换完成）。
  void _focusNavItem(int tab) {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      _navFocusNode(tab).requestFocus();
    });
  }

  /// 电视返回键去重（0.8.9：窗口 180ms → 400ms）。
  ///
  /// 部分盒子把**一次**返回按键同时报成键盘事件和系统 `popRoute`，两条都会
  /// 走到 [_televisionBack]。原来 180ms 只够覆盖"两条都在处理前到达"的情况；
  /// 一旦第一条已经把页面退到首页、第二条稍后才到（实测间隔 100~200ms，
  /// 加上退页动画还会更久），去重就失效，第二条被当成"在首页又按了一次"，
  /// 于是直接弹出"再按一次退出"。
  ///
  /// 400ms 的依据：重复事件间隔实测在 200ms 以内，留一倍余量；同时不会吃掉
  /// 用户为了退出而**真的**再按一次（提示出现后人手再按通常 ≥500ms）。
  /// 这个 guard 只有电视返回键在用，不影响手机端。
  final _backGuard = BackGuard(window: const Duration(milliseconds: 400));
  DateTime? _exitArmedAt;
  Timer? _exitTimer;
  static const _exitWindow = Duration(seconds: 2);

  void _armExit() {
    final armed = _exitArmedAt;
    if (armed != null && DateTime.now().difference(armed) <= _exitWindow) {
      _exitTimer?.cancel();
      _exitArmedAt = null;
      unawaited(SystemNavigator.pop());
      return;
    }
    _exitArmedAt = DateTime.now();
    _exitTimer?.cancel();
    _exitTimer = Timer(_exitWindow, () => _exitArmedAt = null);
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(
        SnackBar(
          content: Text(
            '再按一次「返回」退出$appName',
            style: const TextStyle(fontSize: 15),
          ),
          duration: _exitWindow,
          behavior: SnackBarBehavior.floating,
          margin: const EdgeInsets.fromLTRB(24, 0, 24, 28),
        ),
      );
  }

  /// 遥控器返回键的键盘事件入口（部分盒子只发键盘事件，不发系统返回）。
  void _keyboardBack() => popWithBackGuard(context);

  bool get _phoneHome =>
      widget.initialTab == null &&
      defaultTargetPlatform == TargetPlatform.android &&
      !AppLayout.peekTelevision(context);

  @override
  void initState() {
    super.initState();
    // 监听前后台切换：从后台返回时刷新首页竖滑流一次（用户要求）。
    WidgetsBinding.instance.addObserver(this);
    _source = SourceSite.byId(widget.store.source);
    _allSources = widget.store.catalogView.allSources;
    _multiSources = widget.store.multiSources;
    _searchMode = widget.store.searchMode;
    if (_allSources &&
        _multiSources.isEmpty &&
        widget.store.sources.length > 1) {
      // 旧版「全部站源」在单选模型下没有对应状态，但我们已恢复多选，
      // 这里保持多选语义：若历史配置是 allSources，不强制改写，交给用户再次选择。
    }
    // 0.8.36：竖滑流从「首页」降级为小功能，手机 / Windows 落地页统一改成
    // 「发现」（剧库海报墙）。0.8.37 起它连导航位都不占了，改挂在发现页
    // 筛选条左侧的入口上（见 `_feedEntryChip`），槽位本身仍保留给电视 /
    // 画中画 / 独立路由使用。
    // 电视仍由 didChangeDependencies 把默认页拨回 TvHomeScreen。
    _tab = widget.initialTab ?? _discoverIndex;

    if (!widget.store.canDownload && _tab == _downloadIndex) {
      _tab = _discoverIndex;
    }
    _downloadVisited = _tab == _downloadIndex;
    _builtTabs.add(_tab);
    _browser = CatalogBrowser(widget.repository);
    _updater = LibraryUpdater(
      widget.repository,
      widget.store,
      onCatalogChanged: _catalogUpdated,
    )..addListener(_updateChanged);
    _updater.startWatching();
    // 剧库自适应自动更新：打开 App 后延迟 2 分钟，默认每 2 小时一轮，
    // 连续无新剧后降级为 6 小时；设置里可完全关闭。
    //
    // 0.9.3：不再监听它的通知 —— 首页构建不依赖自动更新器的任何状态，
    // 以前每轮结束都白重建一次整页。
    _autoUpdater = CatalogAutoUpdater(widget.repository, widget.store)..start();
    widget.repository.catalogUpdates.addListener(_metadataChanged);
    // 0.8.38：无限下拉。滚到接近底部就自动续一页，不再需要点「加载更多」。
    _scroll.addListener(_maybeLoadMore);
    if (_phoneHome) {
      // 手机新首页只读落盘快照，栏目手动刷新；旧发现页目录不在后台抢请求。
      _loading = false;
    } else if (widget.store.sources.isNotEmpty) {
      // 剧集快照（0.8.20）：**不再自动同步**。用户明确要求"后续全改为手动
      // 同步"，入口在「设置 → 站源管理 → 同步远程数据源」，那里会显示远端
      // 数据的同步时间。首页只在手动同步成功后（markSnapshotSynced）重读缓存，
      // 进首页本身不再发任何快照请求。
      _load(useCache: true);
      // 0.8.38：分类请求错开 240ms 再发。
      //
      // 原生核心是单进程一把锁，`Isolate.run` 只是把调用丢到别的 isolate 里
      // 排队。之前 `_load` 和 `_loadCategories` 在同一帧里并发发起，冷启动
      // 时两个请求互相排队，后发的那条白等前一条的时间，弱网下很容易吃满
      // 70 秒上限。错开一拍让首屏那条先拿到锁，分类晚 0.24 秒完全不影响观感。
      //
      // 注意这只是"别自己撞自己"，不是万能药：单锁排队导致的超时根子在原生
      // 侧的计时起点，所以这里同时做了两件事——发现页不再展示任何错误
      // （见 `_catalog` 里的静默重试），以及 `core_bridge` 里超时会打出
      // `[core] action=… 超时：等待 Xms` 便于定位。
      _startupTimer = Timer(const Duration(milliseconds: 240), () {
        if (mounted) _loadCategories();
      });
    } else {
      _loading = false;
    }
    // 老存档里可能留着别的站源的筛选条件（标签/完结/指标排序），
    // 当前站源不支持时清掉，否则列表会被旧条件筛成空。
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      unawaited(_resetCatalogViewFor());
    });
    if (!_phoneHome) _scheduleTabWarmup();
  }

  /// 空闲时逐个预构建其余标签页，让首次点击底部菜单无感。
  ///
  /// 节奏：落地约 1 秒后开始（避开开屏淡出与首屏目录 / 封面），
  /// 每页帧后构建、间隔 400ms 分帧，绝不在同一帧堆两页；
  /// 用户先点过去的页由 [_changeTab] 立即构建，这里自动跳过。
  void _scheduleTabWarmup() {
    final queue = [
      _followIndex,
      _historyIndex,
      if (widget.store.canDownload) _downloadIndex,
      _feedIndex,
    ].where((tab) => !_builtTabs.contains(tab)).toList();
    void step() {
      if (!mounted || queue.isEmpty) return;
      final next = queue.removeAt(0);
      // 帧后构建：一页的构建 / 封面请求不与当前帧的绘制挤在一起。
      SchedulerBinding.instance.addPostFrameCallback((_) {
        if (!mounted) return;
        if (!_builtTabs.contains(next)) {
          setState(() {
            _builtTabs.add(next);
            if (next == _downloadIndex) _downloadVisited = true;
          });
        }
        _warmupTimer = Timer(const Duration(milliseconds: 400), step);
      });
      SchedulerBinding.instance.ensureVisualUpdate();
    }

    _warmupTimer = Timer(const Duration(milliseconds: 1000), step);
  }

  bool _tvLandingApplied = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final television = AppLayout.isTelevision(context);
    if (!_tvLandingApplied) {
      _tvLandingApplied = true;
      // 电视的 0 号页是 TvHomeScreen（横向海报首页），不是竖滑流。
      // 手机 / Windows 的 0 号页才是刷剧，落地页必须是「发现」。
      if (widget.initialTab == null && television) {
        setState(() {
          _tab = _feedIndex;
          _builtTabs.add(_feedIndex);
        });
      }
      return;
    }
    if (widget.initialTab != null) return;
    // 0.9.0：从电视切回「手机 / 电脑」时，0 号槽在手机上已经不是首页、
    // 而是竖滑流 —— 停在 0 号会一进来就自动播，和 0.8.40 定下的
    // 「手机落地页是发现」相悖。这里拨回发现页。
    if (!television && _tab == _feedIndex) {
      setState(() {
        _tab = _discoverIndex;
        _builtTabs.add(_discoverIndex);
      });
    }
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _updater.removeListener(_updateChanged);
    _updater.dispose();
    _autoUpdater.dispose();
    _feedRefresh.dispose();
    _cacheRefreshTimer?.cancel();
    _retryTimer?.cancel();
    _startupTimer?.cancel();
    _warmupTimer?.cancel();
    _exitTimer?.cancel();
    widget.repository.catalogUpdates.removeListener(_metadataChanged);
    _generation++;
    _categoryGeneration++;
    unawaited(_browser.cancel());
    unawaited(widget.repository.cancelSuggestions());
    _debounce?.cancel();
    _search.dispose();
    _scroll.removeListener(_maybeLoadMore);
    _scroll.dispose();
    for (final node in _navFocusNodes.values) {
      node.dispose();
    }
    super.dispose();
  }

  void _metadataChanged() {
    // 手动同步了远端剧集快照（0.8.20）：整库重读缓存，不等某一部剧的资料更新。
    final revision = widget.repository.catalogUpdates.snapshotRevision;
    if (revision != _seenSnapshotRevision) {
      _seenSnapshotRevision = revision;
      _snapshotApplied();
      return;
    }
    final drama = widget.repository.catalogUpdates.latest;
    if (!mounted || drama == null) {
      return;
    }
    // 0.9.4：剧库更新不受当前站源限制。之前先判 allowsSource，切到别的站源
    // 时收到的封面/资料更新被整条丢掉，切回去还是旧封面（旧地址可能已失效，
    // 图片就一直不加载）。
    _browser.updateDrama(drama);
    if (!widget.store.allowsSource(drama.source)) return;
    setState(() {
      _items = [
        for (final item in _items)
          item.id == drama.id ? item.merge(drama) : item,
      ];
    });
    unawaited(saveUserChange(context, () => widget.store.refreshDrama(drama)));
  }

  /// 无限下拉：滚到距底部 600 逻辑像素以内就自动续一页（0.8.38）。
  ///
  /// 用户原话是"最底下是当前剧集列表支持无限下拉"。原来的「加载更多」按钮
  /// 保留着当兜底（电视遥控器 / 无障碍），但手机和 Windows 上正常滑动根本
  /// 不会停下来点它——滚到底自动续页才符合刷海报墙的直觉。
  void _maybeLoadMore() {
    if (!mounted || _showRecommendations) return;
    if (_loading || _loadingMore || !_hasMore) return;
    // 正在退避重试：别再叠一条请求，否则弱网下会越重试越堵。
    if (_retryTimer != null) return;
    if (!_scroll.hasClients) return;
    final position = _scroll.position;
    if (!position.hasContentDimensions) return;
    // 内容还没铺满一屏（maxScrollExtent == 0）时不动：那种情况下任何一次
    // 下拉手势（包括顶部下拉刷新）都会落进"距底 600px 以内"，容易和刷新
    // 撞在一起。这时候用页尾的「加载更多」按钮更稳。
    if (position.maxScrollExtent <= 0) return;
    if (position.maxScrollExtent - position.pixels > 600) return;
    unawaited(_load(more: true));
  }

  Future<void> _load({
    bool more = false,
    bool useCache = false,
    bool force = false,
    bool cacheOnly = false,
    bool silent = false,
  }) async {
    if (_showRecommendations) return;
    if (more && (_loading || _loadingMore || !_hasMore)) return;
    final generation = ++_generation;
    final group = _group;
    // 「本地缓存」搜索方式下，没有在线搜索能力的站源也把关键词交给原生
    // 层查本地剧库，而不是只过滤当前已加载的这一页。
    final query = (_onlineSearch || _searchMode == 'local')
        ? _search.text.trim()
        : '';
    // 纯字母关键词既可能是拼音，也可能是站源本身支持的英文标题。
    // 0.8.4 曾在这里直接 return，只过滤“浏览过的本地缓存”，导致未缓存剧目
    // 永远搜不到，同时也误伤真正的英文搜索。现在改为双路并行：
    // 1. 原关键词继续交给站源搜索；
    // 2. 本地缓存额外做完整拼音 / 首字母匹配，最终在 _visible 中合并去重。
    final pinyinQuery = isPinyinQuery(query) ? query : '';
    _pinyinQuery = pinyinQuery;
    _pinyinPool = pinyinQuery.isEmpty
        ? const []
        : _browser.cachedLibrary(group.sources.map((site) => site.id));
    _computePinyinMatches(_pinyinPool, pinyinQuery);
    final filter = _filterQuery(query);
    final remoteSort = remoteCatalogSortParam(_capabilities, filter.sort);
    setState(() {
      if (more) {
        _loadingMore = true;
      } else {
        // 0.8.37：后台静默刷新不置 loading，列表原地更新，用户无感。
        _loading = !silent;
        _loadingMore = false;
        if (!silent && query != _submittedQuery) _items = [];
      }
    });
    void accept(CatalogPage result, {bool cached = false}) {
      if (!mounted || generation != _generation) return;
      _retryAttempt = 0;
      _retryTimer?.cancel();
      _retryTimer = null;
      setState(() {
        _items = result.items;
        _hasMore = result.hasMore;
        _submittedQuery = query;
        // 只要已经有内容（无论是磁盘缓存还是网络返回），就立刻结束加载态。
        // 之前写成 cached && !result.fresh 会让"缓存命中但待刷新"时
        // 仍然显示加载指示，用户感知就是"一直在转圈"。
        // 新鲜度由后台刷新负责，不再阻塞界面。
        _loading = false;
        _loadingMore = false;
      });
      // 部分站源失败（`result.warning`）也不再往发现页抛横幅：0.8.38 起
      // 发现页不承载任何站源健康信息，统一由「站源管理」展示。
      if (result.warning.isNotEmpty) {
        debugPrint('部分站源未返回（发现页静默）：${result.warning}');
      }
      unawaited(
        saveUserChange(context, () => widget.store.refreshDramas(result.items)),
      );
      // 首次安装时剧库缓存是空的，舞台会算不出来；第一页网络数据落地后
      // 缓存里有货了，这里再补算一次（`_ensureStage` 内部有 built 门闩，
      // 已经有舞台时是空操作）。
      if (query.isEmpty && !more) {
        if (_categoryCards.isEmpty) {
          _stageBuilt = false;
          // 缓存先行：有本地数据立即用本地分类建卡，不等菜单；
          // 菜单回来后 _loadCategories 重建换远端 id。
          _ensureStage(allowLocal: true);
        } else if (!cached && result.warning.isEmpty) {
          // 在线刷新落地后重建舞台：轮播 / 分类入口读的是本地剧库，
          // 不重建就会一直停在进站源时那份缓存快照上。
          _refreshStage();
        }
      }
    }

    try {
      final result = await _browser.load(
        group,
        category: filter.compositeCategory,
        query: query,
        sort: remoteSort,
        searchMode: _searchMode,
        television: AppLayout.peekTelevision(context),
        more: more,
        useCache: useCache,
        force: force,
        cacheOnly: cacheOnly,
        onCached: (result) => accept(result, cached: true),
        onProgress: group.sources.length > 1
            ? (result) => accept(result, cached: true)
            : null,
      );
      accept(result, cached: cacheOnly);
      if (!cacheOnly && generation == _generation) _maybeAutoContinue();
    } catch (error) {
      if (!mounted || generation != _generation) return;
      // 0.8.38：加载失败**不再往发现页抛任何错误 UI**（用户明确要求"让用户
      // 无感，错误展示在站源管理"）。这里只落日志 + 排一次静默重试，
      // 界面上继续显示骨架屏/已有内容，用户不会看到"超时，请重试"。
      debugPrint('剧库加载失败（静默重试中）：$error');
      setState(() {
        _loading = false;
        _loadingMore = false;
      });
      _scheduleSilentRetry(more: more);
    }
  }

  /// 排一次静默重试：指数退避，用完就停（真正的病因留给站源管理页）。
  ///
  /// 只在"手上没有内容"时才把界面留在加载态，让用户看到的是"还在加载"
  /// 而不是"空页面"；已经有内容时完全静默，不闪任何东西。
  void _scheduleSilentRetry({required bool more}) {
    if (_retryTimer != null) return;
    if (!mounted) return;
    if (_retryAttempt >= _retryDelays.length) return;
    final delay = _retryDelays[_retryAttempt++];
    _retryTimer = Timer(delay, () {
      _retryTimer = null;
      if (!mounted) return;
      // 没内容 → 继续显示骨架屏（用户看到"还在加载"）；有内容 → 完全静默。
      unawaited(_load(more: more, force: true, silent: _items.isNotEmpty));
    });
  }

  void _changeSource(
    SourceSite source, {
    bool allSources = false,
    bool force = false,
  }) {
    // 0.8.10：`force` 用于「从多选退到单选」——
    // 那条路径会先把 `_multiSources` 清空再调进来，于是"目标源 == 原来的单选源"
    // 会命中这里的提前返回，页面就继续停在多源聚合结果上不刷新
    // （用户反馈"去掉一个站源后页面不刷新为最新配置"）。
    if (!force &&
        _source.id == source.id &&
        _allSources == allSources &&
        _multiSources.isEmpty) {
      return;
    }
    _debounce?.cancel();
    _search.clear();
    widget.repository.invalidateCovers(
      keepSources: allSources
          ? widget.store.sources.map((site) => site.id).toSet()
          : widget.store.sources
                .where((site) => site.groupId == source.groupId)
                .map((site) => site.id)
                .toSet(),
    );
    setState(() {
      _showRecommendations = false;
      _selectionMode = false;
      _catalogPanelOpen = false;
      _selectedDramas.clear();
      _source = source;
      _allSources = allSources;
      _multiSources = const [];
      _items = [];
      _hasMore = true;
      _submittedQuery = '';
      _pinyinQuery = '';
      _pinyinPool = const [];
      // 换站源 = 换了一套分类，舞台必须重建（0.8.38）。
      _stageBuilt = false;
      _stageReady = false;
      _stageNames = const [];
      _billboard = const [];
      _billboardOffset = 0;
      _billboardStartRank = 1;
      _categoryCards = const [];
      _featured = const [];
    });
    unawaited(
      saveUserChange(context, () async {
        await widget.store.setMultiSources(const []);
        await widget.store.setCatalogSource(source.id, allSources: allSources);
        await _resetCatalogViewFor();
      }),
    );
    if (_scroll.hasClients) {
      _scroll.jumpTo(0);
    }
    _load(useCache: true);
    _loadCategories();
  }

  /// 退出搜索态、回到常规首页（0.8.4）。
  ///
  /// 电视搜索结果页的「清除搜索」和返回键都走这里。**不走** `_searchChanged`
  /// 那 300ms 防抖：遥控器上按一下要等三分之一秒才有反应，观感就是"没按上"。
  void _clearSearch() {
    _debounce?.cancel();
    _selectionMode = false;
    _selectedDramas.clear();
    _search.clear();
    setState(() {
      _pinyinQuery = '';
      _pinyinPool = const [];
    });
    if (_onlineSearch || _searchMode == 'local') _load();
  }

  void _searchChanged(String query) {
    _debounce?.cancel();
    _selectionMode = false;
    _selectedDramas.clear();
    if ((_onlineSearch || _searchMode == 'local') &&
        (_loading || _loadingMore)) {
      _generation++;
      unawaited(_browser.cancel());
      _loading = _loadingMore = false;
    }
    // 关键词被清空（用户手动删光 / 点了取消）就退出搜索态，
    // 否则 `_pinyinQuery` 会一直把列表钉在旧结果上。
    if (query.trim().isEmpty && _pinyinQuery.isNotEmpty) {
      _pinyinQuery = '';
      _pinyinPool = const [];
    }
    setState(() {});
    if ((_onlineSearch || _searchMode == 'local') && query.trim().isEmpty) {
      _debounce = Timer(const Duration(milliseconds: 300), () => _load());
    }
  }

  /// 切换搜索方式（0.9.5）：写盘并在有搜索词时立刻按新方式重搜。
  void _setSearchMode(String mode) {
    final next = mode == 'local' ? 'local' : 'remote';
    if (_searchMode == next) return;
    setState(() => _searchMode = next);
    unawaited(
      saveUserChange(context, () => widget.store.setSearchMode(next)),
    );
    final query = _search.text.trim();
    if (query.isNotEmpty) _submitSearch(query);
  }

  void _submitSearch(String query) {
    if (_showRecommendations) {
      _showRecommendations = false;
    }
    _selectionMode = false;
    _selectedDramas.clear();
    _search.text = query.trim();
    _debounce?.cancel();
    if (_search.text.isNotEmpty) {
      unawaited(
        saveUserChange(
          context,
          () => widget.store.rememberSearch(_search.text),
        ),
      );
    }
    // 有在线搜索能力的站源走真实在线搜索（`_load` 会把关键词发给站源）；
    // 没有在线搜索能力的站源保留离线搜索，在 `_items` 里本地过滤。
    // 0.9.5：「本地缓存」搜索方式下所有站源都把关键词交给原生层查本地缓存。
    // 拼音/首字母（0.8.4）：纯字母关键词走本地拼音匹配。
    if (_onlineSearch || _searchMode == 'local') {
      _load();
    } else if (isPinyinQuery(_search.text)) {
      // 不联网的站源本来就在 `_items` 里筛，这里只是把「搜索态」标出来，
      // 好让电视切到搜索结果页——否则用户看不出搜索到底生效了没有。
      setState(() => _pinyinQuery = _search.text.trim());
      _pinyinPool = _items;
      _computePinyinMatches(_pinyinPool, _pinyinQuery);
    } else {
      setState(() {
        _pinyinQuery = '';
        _pinyinPool = const [];
      });
    }
  }

  /// 当前站源组在「排序与筛选」面板真有数据的维度（能力声明，多选取交集）。
  CatalogCapabilities get _capabilities =>
      catalogCapabilitiesFor(_group.sources.map((source) => source.id));

  bool get _tagFilterEnabled => _capabilities.tags;

  /// 已选条件收敛到当前源支持范围后的生效视图：不支持的排序回落
  /// 默认、不支持的状态/标签清掉，列表不会被旧条件筛空。
  CatalogView get _effectiveView =>
      effectiveCatalogView(widget.store.catalogView, _capabilities, _items);

  /// 分类条与筛选面板共用的同一份筛选状态（0.9.4-rc.3 状态归一）。
  ///
  /// 分类/时间/季度按组存内存、面板侧维度持久化，但读写都经这里，
  /// 改任一入口另一入口即时反映。Giri 年份与 MacCMS 年份同为 year。
  FilterState get _filterState {
    final view = _effectiveView;
    String labelOf(String id) => _displayCategories
        .where((entry) => entry.id == id)
        .map((entry) => entry.name)
        .firstOrNull ??
        '';
    return FilterState(
      category: _category,
      categoryLabel: labelOf(_category),
      time: _timeSelections[_group.id]?.id ?? '',
      timeLabel: labelOf(_timeSelections[_group.id]?.id ?? ''),
      season: _seasonSelections[_group.id]?.id ?? '',
      seasonLabel: labelOf(_seasonSelections[_group.id]?.id ?? ''),
      year: _capabilities.year
          ? view.year
          : _giriYearSlot.startsWith('y:')
          ? _giriYearSlot.substring(2)
          : '',
      release: view.release,
      sort: view.sort,
      tags: view.tags,
      allSources: view.allSources,
    );
  }

  /// 按当前站源组生成多维筛选维度组。
  ///
  /// 分类菜单条目按段分类：`h:` 时间、`s:` 季度、`y:` 年份（Giri），
  /// 其余是分类。时间/季度组要求每条段在全源一致（段非空）才生成，
  /// 多选聚合分类同名合并、只覆盖部分源时标注。
  List<FilterDimension> get _filterDimensions {
    final capabilities = _capabilities;
    final categoryOptions = <FilterOption>[];
    final timeOptions = <FilterOption>[];
    final seasonOptions = <FilterOption>[];
    final giriYearOptions = <FilterOption>[];
    var timeConsistent = true;
    var seasonConsistent = true;
    var categoryPartial = false;
    var categoryLocal = true;
    for (final entry in _displayCategories) {
      if (entry.id.isEmpty || entry.id == _recommendationCategory) continue;
      final segment = _browser.categorySegment(_group, entry.id);
      if (segment != null) {
        switch (segment.kind) {
          case 'h':
            if (segment.segment.isEmpty) timeConsistent = false;
            timeOptions.add(FilterOption(entry.id, entry.name));
          case 's':
            if (segment.segment.isEmpty) seasonConsistent = false;
            seasonOptions.add(FilterOption(entry.id, entry.name));
          default:
            giriYearOptions.add(
              FilterOption(segment.segment.substring(2), entry.name),
            );
        }
        continue;
      }
      categoryOptions.add(FilterOption(entry.id, entry.name));
      if (!entry.local) categoryLocal = false;
      if (_browser.categorySourceCount(_group, entry.id) <
          _group.sources.length) {
        categoryPartial = true;
      }
    }
    final currentYear = DateTime.now().year;
    final yearOptions = capabilities.year
        ? [
            for (var year = currentYear; year > currentYear - 10; year--)
              FilterOption('$year', '$year'),
            if (_effectiveView.year.isNotEmpty &&
                int.tryParse(_effectiveView.year) != null &&
                (int.parse(_effectiveView.year) > currentYear ||
                    int.parse(_effectiveView.year) <= currentYear - 10))
              FilterOption(_effectiveView.year, _effectiveView.year),
          ]
        : giriYearOptions;
    return buildFilterDimensions(
      state: _filterState,
      capabilities: capabilities,
      categoryOptions: categoryOptions,
      categoryMode: categoryLocal && categoryOptions.isNotEmpty
          ? '已加载'
          : categoryPartial
          ? '部分站源'
          : '站源',
      timeOptions: timeConsistent ? timeOptions : const [],
      seasonOptions: seasonConsistent ? seasonOptions : const [],
      yearOptions: yearOptions,
      releaseEnabled: catalogReleaseEnabled(capabilities, _items),
      releaseMode: capabilities.isend ? '站源' : '已加载',
      tagCounts: _tagFilterEnabled
          ? catalogTagCounts(_tagPool).take(36).toList()
          : const [],
      sorts: availableCatalogSorts(capabilities, _items),
      remoteSorts: capabilities.remoteSorts,
    );
  }

  /// 面板维度点选：分类/时间/季度/年份（Giri）走分类条同一路径，
  /// 面板侧维度走 CatalogView 持久化。
  void _onFilterDimension(FilterDimensionId id, String value) {
    final view = _effectiveView;
    switch (id) {
      case FilterDimensionId.category:
        _changeCategory(value, keepPanel: true, clearSlots: false);
      case FilterDimensionId.time:
      case FilterDimensionId.season:
        if (value.isEmpty) {
          final selected = id == FilterDimensionId.time
              ? _timeSelections[_group.id]?.id
              : _seasonSelections[_group.id]?.id;
          if (selected != null) _changeCategory(selected, keepPanel: true);
        } else {
          _changeCategory(value, keepPanel: true);
        }
      case FilterDimensionId.year:
        if (_capabilities.year) {
          unawaited(_setCatalogView(view.copyWith(year: value)));
        } else if (value.isEmpty) {
          final selected = _giriYearSelections[_group.id]?.id;
          if (selected != null) _changeCategory(selected, keepPanel: true);
        } else {
          _changeCategory('category:$value年', keepPanel: true);
        }
      case FilterDimensionId.release:
        unawaited(_setCatalogView(view.copyWith(release: value)));
      case FilterDimensionId.sort:
        unawaited(
          _setCatalogView(
            view.copyWith(
              sort:
                  CatalogSort.values
                      .where((sort) => sort.name == value)
                      .firstOrNull ??
                  CatalogSort.source,
            ),
          ),
        );
      case FilterDimensionId.tags:
        // 面板标签点选与汇总 chip 清除都传标签值：已选则取消；
        // 空值是整组清空。
        final next = {...view.tags};
        if (value.isEmpty) {
          next.clear();
        } else if (!next.remove(value)) {
          next.add(value);
        }
        unawaited(_setCatalogView(view.copyWith(tags: next)));
    }
  }

  /// 一键清除全部筛选维度（保留搜索词），只重拉一次。
  void _clearAllFilters() => unawaited(_clearAllFiltersAsync());

  Future<void> _clearAllFiltersAsync() async {
    _debounce?.cancel();
    setState(() {
      _showRecommendations = false;
      _selectionMode = false;
      _selectedDramas.clear();
      _categorySelections[_group.id] = '';
      _timeSelections.remove(_group.id);
      _seasonSelections.remove(_group.id);
      _giriYearSelections.remove(_group.id);
      _items = [];
      _hasMore = true;
    });
    // 先落盘清面板维度再重拉，否则 _load 会读到旧 year/isend/sort。
    await saveUserChange(
      context,
      () => widget.store.setCatalogView(
        CatalogView(allSources: widget.store.catalogView.allSources),
      ),
    );
    if (!mounted) return;
    if (_scroll.hasClients) _scroll.jumpTo(0);
    _load(useCache: true);
  }

  /// 行内「排序与筛选」面板（0.9.2）：点选即生效，不再弹底部弹窗。
  ///
  /// 手机放在筛选条下方、列表上方；各端都限高并可上下滚动。
  Widget _catalogViewPanel({bool scrollable = true}) => CatalogViewPanel(
    view: _effectiveView,
    sorts: availableCatalogSorts(_capabilities, _items),
    releaseEnabled: catalogReleaseEnabled(_capabilities, _items),
    yearEnabled: _capabilities.year,
    remoteSorts: _capabilities.remoteSorts,
    loadedCount: _items.length,
    tagCounts: _tagFilterEnabled
        ? catalogTagCounts(_tagPool).take(36).toList()
        : const [],
    scrollable: scrollable,
    dimensions: _filterDimensions,
    onDimensionChanged: _onFilterDimension,
    onClearAll: _clearAllFilters,
    onChanged: (next) => unawaited(_setCatalogView(next)),
    onClose: () => setState(() => _catalogPanelOpen = false),
  );

  FilterQuery _filterQuery(String query) {
    final view = _effectiveView;
    final capabilities = _capabilities;
    return FilterQuery(
      category: _category,
      time: _timeSlot.isNotEmpty ? _timeSlot : _seasonSlot,
      year: capabilities.year
          ? view.year
          : _giriYearSlot.startsWith('y:')
          ? _giriYearSlot.substring(2)
          : '',
      isend: capabilities.isend
          ? switch (view.release) {
              'finished' => true,
              'ongoing' => false,
              _ => null,
            }
          : null,
      sort: view.sort,
      query: query,
      tags: view.tags,
    );
  }

  bool get _remoteRelease =>
      _capabilities.isend &&
      (_effectiveView.release == 'finished' ||
          _effectiveView.release == 'ongoing');

  bool get _localFilterActive {
    final view = _effectiveView;
    return view.tags.isNotEmpty ||
        (view.release.isNotEmpty && !_remoteRelease) ||
        _category.startsWith('local:') ||
        (!_onlineSearch && _search.text.trim().isNotEmpty) ||
        (_searchMode == 'local' && _search.text.trim().isNotEmpty) ||
        _pinyinQuery.isNotEmpty;
  }

  void _maybeAutoContinue() {
    if (!mounted ||
        _showRecommendations ||
        _loading ||
        _loadingMore ||
        !_hasMore ||
        _items.isEmpty ||
        !_localFilterActive ||
        _visible.isNotEmpty) {
      return;
    }
    final signature =
        '${_group.id}|${_filterQuery(_search.text.trim()).signature}'
        '|${_effectiveView.release}';
    final count = _autoContinueCounts[signature] ?? 0;
    if (count >= 5) return;
    if (_autoContinueCounts.length > 20) _autoContinueCounts.clear();
    _autoContinueCounts[signature] = count + 1;
    unawaited(_load(more: true));
  }

  Future<void> _setCatalogView(CatalogView next) async {
    final previous = _effectiveView;
    await saveUserChange(context, () => widget.store.setCatalogView(next));
    if (!mounted) return;
    if (_scroll.hasClients) _scroll.jumpTo(0);
    final capabilities = _capabilities;
    final effective = effectiveCatalogView(next, capabilities, _items);
    final reload =
        effective.year != previous.year ||
        (capabilities.isend && effective.release != previous.release) ||
        remoteCatalogSortParam(capabilities, effective.sort) !=
            remoteCatalogSortParam(capabilities, previous.sort);
    if (_showRecommendations) return;
    if (reload) {
      setState(() {
        _items = [];
        _hasMore = true;
      });
      unawaited(_load(useCache: true));
    } else {
      _maybeAutoContinue();
    }
  }

  /// 统计标签用的池子（0.9.0）：当前站源已加载的剧集。
  ///
  /// 用 `_visible` 的源数据（不是筛选后的结果），否则选中一个标签后
  /// 剩下的标签就会从面板里消失，用户没法再叠加或取消。
  List<Drama> get _tagPool {
    if (!_tagFilterEnabled) return const [];
    return _items;
  }

  /// 切站源 / 作用域 / 多选时，把筛选条件收敛到目标源支持的范围。
  ///
  /// 标签词表、完结状态、指标排序都是各站源自己的数据，换源后旧条件
  /// 可能一条都匹配不上、列表直接空。不支持的维度清掉/回落默认，
  /// 支持的保留。选切源清理而不是按源存一份：多选组合无穷，
  /// 按源存要改存档结构，清理更简单可预测。
  Future<void> _resetCatalogViewFor([List<String>? sourceIds]) async {
    final view = widget.store.catalogView;
    final capabilities = catalogCapabilitiesFor(
      sourceIds ?? _group.sources.map((source) => source.id),
    );
    // 切源时新源条目还没加载，只按能力声明收敛，不看覆盖率。
    final next = effectiveCatalogView(view, capabilities, const []);
    if (next.sort == view.sort &&
        next.release == view.release &&
        next.year == view.year &&
        next.tags.length == view.tags.length) {
      return;
    }
    await widget.store.setCatalogView(next);
  }

  void _openDrama(Drama drama, {bool resume = false, bool download = false}) {
    _pauseCatalog();
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => DetailScreen(
          drama: drama,
          repository: widget.repository,
          store: widget.store,
          resumeOnOpen: resume,
          downloadOnOpen: download,
        ),
      ),
    );
  }

  /// 进入竖滑「刷剧」模式（0.8.3）。
  ///
  /// 电视首页是横向海报行，竖滑流改由这个独立路由承载：
  /// 返回键回到电视首页，竖滑流内部还有一层「退出播放」确认框。
  void _startFeed() {
    _pauseCatalog();
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => VerticalFeedScreen(
          repository: widget.repository,
          store: widget.store,
          sources: _group.sources,
          hongguoGenres: _feedHongguoGenres,
          playerFactory: widget.feedPlayerFactory,
        ),
      ),
    );
  }

  void _changeTab(int tab) => setState(() {
    _tab = tab;
    _builtTabs.add(tab);
    if (tab == _downloadIndex) _downloadVisited = true;
    _selectionMode = false;
    _selectedDramas.clear();
  });

  /// 前后台切换（0.2.26 新增；0.2.27 修正）。
  ///
  /// 0.2.27 修正（用户真机反馈第 1 条）：
  /// 用户明确："返回到桌面（应用仍在后台存活）不算退后台，不该触发刷新；
  /// 只有应用被**彻底退出进程后重新冷启动**才算重新启动、才正常刷新"。
  ///
  /// 原实现在 `resumed && _wentToBackground` 时 `_feedRefresh.value++`，
  /// 但真机上"从桌面切回应用"会经历 `inactive/paused → resumed`，
  /// 于是每次从桌面回来都会误刷新一次首页。
  ///
  /// 现在**彻底移除生命周期驱动的刷新**：
  /// - 从桌面切回（进程存活）→ 不刷新；
  /// - 应用被杀后冷启动 → 走 `main` 初始化，首页自然首次加载（属正常刷新）。
  /// - 手动刷新入口保留：**双击「首页」标签**（`_onTabDoubleTap`）。
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    // 0.2.27：不再根据前后台状态刷新首页。
    // 保留该方法以免影响 `WidgetsBindingObserver` 的注册/注销；
    // 若日后需要"真正退后台才刷新"，可在此处判断 `detached`（进程结束）再处理。
  }

  /// 双击标签：发现页重新载入剧库，刷剧页重新随机一批视频。
  void _onTabDoubleTap(int tab) {
    if (tab != _discoverIndex && tab != _feedIndex) return;
    _changeTab(tab);
    _feedRefresh.value++;
  }

  /// 竖滑流固定在 0 号槽（电视的 0 号槽是 TvHomeScreen）。
  static const _feedIndex = 0;

  /// 各功能标签在 IndexedStack 中的下标。
  int get _discoverIndex => 1;
  int get _followIndex => 2;
  int get _historyIndex => 3;
  int get _downloadIndex => 4;

  /// 手机底部导航 / Windows 侧栏展示顺序（0.8.37）。
  ///
  /// 刷剧不再占用导航位：它是发现页里的一个入口（见 `_startFeed`），
  /// 竖滑流仍留在 IndexedStack 第 0 槽供入口 / 电视 / PiP 使用。
  List<int> get _navTabs => [
    _discoverIndex,
    _followIndex,
    _historyIndex,
    if (widget.store.canDownload) _downloadIndex,
  ];

  /// tab 在导航栏里的位置；不在导航里（如刷剧槽）时回退到发现。
  int _navIndex(int tab) {
    final index = _navTabs.indexOf(tab);
    return index < 0 ? 0 : index;
  }

  String _navLabel(int tab) {
    if (tab == _feedIndex) return '刷剧';
    if (tab == _discoverIndex) return '发现';
    if (tab == _followIndex) return '追剧';
    if (tab == _historyIndex) return '最近观看';
    return '下载';
  }

  (IconData, IconData) _navIcons(int tab) {
    if (tab == _feedIndex) {
      return (Icons.smart_display_outlined, Icons.smart_display_rounded);
    }
    if (tab == _discoverIndex) {
      return (Icons.explore_outlined, Icons.explore);
    }
    if (tab == _followIndex) {
      return (Icons.bookmark_border_rounded, Icons.bookmark_rounded);
    }
    if (tab == _historyIndex) {
      return (Icons.history_rounded, Icons.history_rounded);
    }
    return (Icons.download_outlined, Icons.download_rounded);
  }

  void _cancelSelection() => setState(() {
    _selectionMode = false;
    _selectedDramas.clear();
  });

  void _selectDrama(Drama drama) {
    if (!widget.store.canDownload ||
        !widget.repository.supportsDownloads ||
        !widget.store.allowsSource(drama.source)) {
      return;
    }
    if (!_selectedDramas.containsKey(drama.id) &&
        _selectedDramas.length >= BatchDownloads.maxDramas) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('一次最多选择 50 部短剧，请分批下载')));
      return;
    }
    setState(() {
      _selectionMode = true;
      if (_selectedDramas.remove(drama.id) == null) {
        _selectedDramas[drama.id] = drama;
      }
    });
  }

  void _downloadSelected() {
    if (!widget.store.canDownload || _selectedDramas.isEmpty) return;
    _pauseCatalog();
    Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => BatchDownloadScreen(
          repository: widget.repository,
          store: widget.store,
          dramas: _selectedDramas.values.toList(),
        ),
      ),
    );
  }

  void _dramaActions(Drama drama) => showDramaActions(
    context,
    drama: drama,
    store: widget.store,
    onContinue: () => _openDrama(drama, resume: true),
    onDownload: widget.repository.supportsDownloads && widget.store.canDownload
        ? () => _openDrama(drama, download: true)
        : null,
    onSelect: widget.repository.supportsDownloads && widget.store.canDownload
        ? () => _selectDrama(drama)
        : null,
  );

  Widget _catalogTile(
    Drama drama, {
    FocusNode? focusNode,
    VoidCallback? onFocus,
  }) {
    final following = widget.store.following(drama.id);
    final canSelect =
        widget.store.canDownload && widget.repository.supportsDownloads;
    return DramaTile(
      key: ValueKey(drama.id),
      drama: drama,
      repository: widget.repository,
      focusNode: focusNode,
      onFocus: onFocus,
      onTap: () => _selectionMode ? _selectDrama(drama) : _openDrama(drama),
      onLongPress: canSelect ? () => _selectDrama(drama) : null,
      onMore: () => _dramaActions(drama),
      actions: DramaActionButton(
        drama: drama,
        onPressed: () => _dramaActions(drama),
      ),
      selected: _selectionMode ? _selectedDramas.containsKey(drama.id) : null,
      badge: following == null
          ? null
          : '${following.status.label}${following.newEpisodes > 0 ? ' · 更新 ${following.newEpisodes} 集' : ''}',
    );
  }

  void _pauseCatalog() {
    _debounce?.cancel();
    _generation++;
    unawaited(_browser.cancel());
    unawaited(widget.repository.cancelSuggestions());
    setState(() {
      _loading = false;
      _loadingMore = false;
    });
  }

  bool get _supportsVipFilter =>
      _group.sources.any((source) => source.id == 'huangdou');
  bool get _hideVip => _supportsVipFilter && widget.store.hideVip;

  /// 一部剧在当前设置下该不该露出来：站源可见 + VIP 过滤（0.8.38）。
  ///
  /// 从 `_visible.allowed` 里抽出来的，因为发现页顶部的分类分栏也要守同样的
  /// 规矩——否则关了 VIP 过滤，主列表干净了，分栏里还挂着一部会员剧。
  /// 分类那一条不在这里判：分栏本身就是一个分类。
  bool _dramaVisible(Drama drama) {
    if (!widget.store.allowsSource(drama.source)) return false;
    if (_hideVip && drama.source == 'huangdou' && drama.vip) return false;
    return true;
  }

  /// `_visible` 的缓存（0.8.39 性能）。
  ///
  /// 这个 getter 原来每次 build 都全库过滤 + 排序一遍：`_items` 无限下拉后
  /// 轻松上千部，`sortCatalog` 还要建 `positions`/`metrics` 两张 map 再 sort。
  /// 切 tab、轮播翻页、加载更多……任何一次 setState 都重算，是真机上"下滑
  /// 和切页不流畅"的主因。输入不变时结果必然相同，按签名缓存即可。
  List<Drama>? _visibleCache;
  String? _visibleCacheKey;

  List<Drama> get _visible {
    // 签名覆盖全部输入：剧库本体、搜索词、拼音候选池、分类、VIP 开关、站源
    // 权限（profileEpoch）、排序方式。少算一个都会导致界面显示旧结果。
    final view = _effectiveView;
    final key = [
      identityHashCode(_items).toString(),
      _search.text,
      _pinyinQuery,
      identityHashCode(_pinyinPool).toString(),
      identityHashCode(_pinyinMatches).toString(),
      _category,
      _hideVip.toString(),
      _onlineSearch.toString(),
      _searchMode,
      widget.store.profileEpoch.toString(),
      view.sort.name,
      view.release,
      view.year,
      _timeSlot,
      _seasonSlot,
      _giriYearSlot,
      remoteCatalogSortParam(_capabilities, view.sort),
      _remoteRelease.toString(),
      view.allSources.toString(),
      // 0.9.0：标签筛选也参与签名。漏掉这一项，勾选/取消标签后 `_visible`
      // 会命中旧缓存，列表不刷新（看起来像筛选没生效）。
      (view.tags.toList()..sort()).join(','),
    ].join('|');
    final cached = _visibleCache;
    if (cached != null && key == _visibleCacheKey) return cached;

    final result = _computeVisible();
    _visibleCache = result;
    _visibleCacheKey = key;
    return result;
  }

  /// 电视首页「搜索结果」页当前展示的关键词（0.9.4）。
  ///
  /// 不能只看 `_pinyinQuery`：有在线搜索能力的站源搜中文/英文时，关键词已
  /// 发给站源、`_items` 就是搜索结果，但 `_pinyinQuery` 只在纯拼音时才有值，
  /// 导致电视上搜中文永远进不了搜索结果页（仍停在常规海报行）。
  /// 电视搜索走弹窗提交制，`_search.text` 非空即处于搜索态；清除搜索、
  /// 换站源、返回都会同步清掉它。
  String get _tvSearchQuery =>
      _pinyinQuery.isNotEmpty ? _pinyinQuery : _search.text.trim();

  List<Drama> _computeVisible() {
    final query = _search.text.trim().toLowerCase();

    bool allowed(Drama drama) {
      if (!_dramaVisible(drama)) return false;
      if (_category.startsWith('local:') &&
          categoryName(drama.category) != _category.substring(6)) {
        return false;
      }
      return true;
    }

    // 拼音搜索：在线站源的原始搜索结果 + 本地缓存中的拼音命中结果合并去重。
    // 这样 `hjdnz` 能本地命中中文标题，`love` 这类纯英文关键词也不会被
    // 错当成拼音而丢掉服务端真实结果。
    if (_pinyinQuery.isNotEmpty) {
      final merged = <String, Drama>{};
      if (_onlineSearch) {
        for (final drama in _items) {
          if (allowed(drama)) merged['${drama.source}/${drama.id}'] = drama;
        }
      }
      for (final drama in _pinyinMatches) {
        if (!allowed(drama)) continue;
        merged.putIfAbsent('${drama.source}/${drama.id}', () => drama);
      }
      return sortCatalog(
        merged.values,
        _effectiveView,
        remoteSorted:
            remoteCatalogSortParam(_capabilities, _effectiveView.sort)
                .isNotEmpty,
        remoteRelease: _remoteRelease,
      );
    }

    // 有在线搜索能力的站源：关键词已经由站源在线筛选，这里只做本地视图
    // 筛选（分类 / 权限 / VIP / 标签），不再在本地按标题做离线匹配。
    // 没有在线搜索能力的站源保留离线搜索：仍按标题 / 描述 / 标签过滤。
    return sortCatalog(
      _items.where((drama) {
        if (!allowed(drama)) return false;
        if (query.isEmpty) return true;
        // 远程搜索或本地缓存搜索：关键词已由原生层过滤（本地模式下连没有
        // 在线搜索能力的站源也走本地剧库过滤），这里不再重复按标题裁剪。
        if (_onlineSearch || _searchMode == 'local') return true;
        return matchesDramaQuery(drama, query);
      }),
      _effectiveView,
      remoteSorted:
          remoteCatalogSortParam(_capabilities, _effectiveView.sort)
              .isNotEmpty,
      remoteRelease: _remoteRelease,
    );
  }

  /// 电视左侧菜单（0.8.7）。
  ///
  /// 顶部栏去掉后，站源、搜索、设置都收进这里：遥控器只要按左键就能
  /// 在"看什么"和"去哪儿"之间移动，顶部的高度全留给内容。
  Widget _televisionNav() {
    final entries = <(IconData, String, int)>[
      (Icons.smart_display_rounded, '首页', _feedIndex),
      (Icons.explore_rounded, '发现', _discoverIndex),
      (Icons.bookmark_rounded, '追剧', _followIndex),
      (Icons.history_rounded, '最近观看', _historyIndex),
      if (widget.store.canDownload)
        (Icons.download_rounded, '下载', _downloadIndex),
    ];
    Widget item(
      IconData icon,
      String label, {
      required Key key,
      required VoidCallback onPressed,
      bool selected = false,
      bool autofocus = false,
      FocusNode? focusNode,
    }) => Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: RemoteButton(
        key: key,
        label: label,
        icon: icon,
        selected: selected,
        autofocus: autofocus,
        focusNode: focusNode,
        onPressed: onPressed,
      ),
    );
    return SingleChildScrollView(
      padding: const EdgeInsets.fromLTRB(8, 14, 8, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          for (final (index, entry) in entries.indexed)
            item(
              entry.$1,
              entry.$2,
              key: ValueKey('tv-nav-${entry.$3}'),
              selected: _tab == entry.$3,
              autofocus: index == 0,
              // 每项一个稳定的焦点节点：返回键退回首页时要把光标移回「首页」
              // （见 _televisionBack / _focusNavItem）。
              focusNode: _navFocusNode(entry.$3),
              onPressed: () {
                // 电视没有"双击标签"这个手势：已经在当前页时再按一次 = 刷新剧库。
                if (_tab == entry.$3) {
                  if (widget.store.sources.isNotEmpty) _refreshCatalog();
                  return;
                }
                _changeTab(entry.$3);
              },
            ),
          const Divider(height: 18),
          item(
            Icons.search_rounded,
            '搜索',
            key: const ValueKey('tv-nav-search'),
            onPressed: () => unawaited(_televisionSearch()),
          ),
          if (widget.store.sources.isNotEmpty)
            item(
              Icons.live_tv_rounded,
              // 0.8.11：侧栏固定写「站源」。
              //
              // 多选时 `_group.name` 是「剧场+AI+旧版」这种拼接串，
              // 侧栏宽度只有十几个字，直接顶出去（用户反馈"外面显示 X果+X果，
              // 超长不好展示"）。点进去就是站源设置页，名字不影响判断。
              '站源',
              key: const ValueKey('tv-nav-source'),
              onPressed: _openSourceSheet,
            ),
          item(
            Icons.settings_rounded,
            '设置',
            key: const ValueKey('tv-nav-settings'),
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute<void>(
                builder: (_) => SettingsScreen(
                  repository: widget.repository,
                  store: widget.store,
                ),
              ),
            ),
          ),
          // 0.9.4：电视没有顶部栏「更多」菜单，关于页/作者彩蛋（解锁黑洞站源
          // 入口）在电视上原先完全点不到，这里补一个直达入口。
          item(
            Icons.info_outline_rounded,
            '关于',
            key: const ValueKey('tv-nav-about'),
            onPressed: () => unawaited(_showAbout()),
          ),
        ],
      ),
    );
  }

  List<Widget> _appBarActions(
    BuildContext context,
    BoxConstraints constraints,
  ) {
    // 0.8.38：窄屏顶栏只留「搜索 / 更多」两个动作，排序和多选收进页面内。
    // 之前手机上顶栏一次摆 5~6 个图标，配合左边两个胶囊挤成一片，
    // 用户评价"像一坨"。0.8.41 起排序与筛选也搬进「全部剧集」标题行，
    // 顶栏不再按宽度分叉。
    return [
      if (_selectionMode) ...[
        TextButton(
          key: const ValueKey('clear-catalog-selection'),
          onPressed: _selectedDramas.isEmpty
              ? null
              : () => setState(_selectedDramas.clear),
          child: const Text('清空'),
        ),
        TextButton(
          key: const ValueKey('cancel-catalog-selection'),
          onPressed: _cancelSelection,
          child: const Text('取消'),
        ),
      ] else ...[
        // 0.7.2（XQ-0106）：首页剧类筛选入口。仅"单独红果"时可用。
        // 0.8.3：电视首页是海报行，剧类筛选只对竖滑流有意义，电视隐藏。
        if (_tab == _feedIndex)
          IconButton(
            key: const ValueKey('feed-genre'),
            tooltip: _feedGenreEnabled
                ? '剧类 · $_feedGenreLabel'
                : '剧类筛选仅红果单独选择时可用',
            onPressed: _openFeedGenreSheet,
            color: _feedGenreEnabled && _feedGenre != 'all'
                ? Theme.of(context).colorScheme.primary
                : null,
            icon: const Icon(Icons.theater_comedy_outlined),
          ),
        if (_tab == _followIndex)
          IconButton(
            key: const ValueKey('follow-lan-sync'),
            tooltip: '追剧同步',
            onPressed: () => openLanSync(context),
            icon: const Icon(Icons.sync_rounded),
          ),
        if (_tab == _discoverIndex) ...[
          // 0.8.41：排序与筛选从顶栏（以及窄屏的溢出菜单）搬到「全部剧集」
          // 标题行，做成常驻胶囊 `open-catalog-view`。顶栏只留搜索 / 更多，
          // 手机和宽屏的顶栏结构终于一致了。
          IconButton(
            key: const ValueKey('toggle-search'),
            tooltip: _searchVisible ? '收起搜索' : '搜索',
            icon: Icon(
              _searchVisible ? Icons.search_off_rounded : Icons.search_rounded,
            ),
            onPressed: _toggleSearch,
          ),
        ],
        if (_tab == _discoverIndex &&
            !_showRecommendations &&
            // 0.8.38：试过把门槛从 400 降到 320 让手机也显示，结果 320/390 的
            // 顶栏直接溢出（多选下载图标一出来就挤爆）。刷新按钮改放到轮播卡里
            // （`discover-refresh`），顶栏这条保持原样。
            constraints.maxWidth >= 400)
          RefreshAction(
            key: const ValueKey('catalog-refresh'),
            // 0.8.37：不再把站源更新 busy 算进发现页的加载态——自动更新
            // 静默进行，刷新按钮保持静止，用户感知不到后台在更新。
            loading: _loading || _loadingMore || _categoriesLoading,
            tooltip: '更新剧库',
            onPressed: widget.store.sources.isEmpty ? null : _refreshCatalog,
          ),
        PopupMenuButton<String>(
          tooltip: '更多',
          onSelected: (value) {
            if (value == 'update') {
              _refreshCatalog();
            } else if (value == 'sources') {
              _manageSources();
            } else if (value == 'settings') {
              Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => SettingsScreen(
                    repository: widget.repository,
                    store: widget.store,
                  ),
                ),
              );
            } else if (value == 'users') {
              Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => ProfilesScreen(store: widget.store),
                ),
              );
            } else if (value == 'display') {
              _chooseDisplayMode();
            } else if (value == 'about') {
              _showAbout();
            }
          },
          itemBuilder: (_) => [
            if (_tab == _discoverIndex &&
                !_showRecommendations &&
                constraints.maxWidth < 400)
              PopupMenuItem(
                value: 'update',
                enabled:
                    widget.store.sources.isNotEmpty &&
                    !_group.sources.any((source) => _updater.busy(source.id)),
                child: const Text('更新剧库'),
              ),
            // 0.8.38：窄屏把「排序与筛选」从顶栏图标挪到这里，顶栏只留
            // 榜单 / 多选 / 搜索 / 更多。超窄屏（<360）本来就放不下榜单和多选，
            // 它们也一起收进来——保持原有兜底行为。
            // 0.8.40：榜单和多选下载在页面里都有常驻入口了（分类条右端 /
            // 「全部剧集」标题行），菜单里不再重复一份。
            // 0.8.41：排序与筛选也搬到「全部剧集」标题行（`open-catalog-view`），
            // 溢出菜单里不再留这一项 —— 否则同一功能两处入口，窄屏还会多一层。
            if (widget.repository.supportsSourceManagement)
              const PopupMenuItem(value: 'sources', child: Text('站源管理')),
            const PopupMenuItem(value: 'users', child: Text('用户管理')),
            const PopupMenuItem(value: 'settings', child: Text('设置与备份')),
            // 「界面模式」入口（0.8.0 恢复）。
            //
            // 0.2.26 曾隐藏此入口并强制手机版渲染；现恢复 TV 版，
            // 需要保留手动切换能力：部分电视盒子（定制 launcher、
            // 投影仪、模拟器）不会上报 leanback / television，
            // 自动识别失效时用户可在这里强制切到「电视 / 遥控器」。
            const PopupMenuItem(value: 'display', child: Text('界面模式')),
            const PopupMenuItem(value: 'about', child: Text('关于$appName')),
          ],
        ),
      ],
      const SizedBox(width: 8),
    ];
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    // 画中画切换会隐藏顶栏 / 侧栏，所以这里跟着 WindowsPip 重建。
    // 测试环境 supported == false，active 恒为 false。
    animation: Listenable.merge([widget.store, WindowsPip.instance]),
    builder: (context, _) => LayoutBuilder(
      builder: (context, constraints) {
        final television = AppLayout.isTelevision(context);
        if (!television &&
            widget.initialTab == null &&
            defaultTargetPlatform == TargetPlatform.android) {
          return PhoneHomeScreen(
            repository: widget.repository,
            store: widget.store,
            onReady: widget.onFeedReady,
          );
        }
        final pip = WindowsPip.instance.active;
        final desktop = constraints.maxWidth >= 840;
        // 0.8.36 双播放修复：旧逻辑进小窗时无条件把 IndexedStack 拨到
        // 竖滑流，于是「详情页推出来的独立播放路由」还在放 A 剧，底层
        // 刷剧页又被激活放 B 剧 —— 用户听到两个声音、看到两个播放器。
        // 小窗只是把当前窗口缩小，当前路由本来就是播放页就不需要换页；
        // 用户从发现页按全局热键时小窗显示剧库网格，退出画中画即恢复。
        final tab = _tab;
        final scaffold = Scaffold(
          // 0.8.7：电视不要顶部栏。站源/搜索/设置都挪进左侧菜单，
          // 顶部省下来的高度全给海报和剧集格子。
          appBar: television || pip
              ? null
              : AppBar(
                  // 桌面版（宽窗口）顶栏给到 62：鼠标点选的目标更大，
                  // 也能和上面 36px 的自绘标题栏凑成一块像样的头部。
                  // 手机保持 Material 默认 56，不额外吃掉竖屏高度。
                  toolbarHeight: desktop ? 62 : null,
                  titleSpacing: desktop ? 16 : 12,
                  title: _selectionMode
                      ? const Text(
                          '选择短剧',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        )
                      : tab == _discoverIndex
                      ? _discoverHeader()
                      : tab == _feedIndex
                      ? _sourceMenu()
                      : const Text(appName),
                  actions: _appBarActions(context, constraints),
                ),
          body: SafeArea(
            top: false,
            child: Row(
              children: [
                if (television) ...[
                  SizedBox(width: 132, child: _televisionNav()),
                  const VerticalDivider(width: 1),
                ] else if (desktop && !pip) ...[
                  NavigationRail(
                    // 0.8.37：刷剧不再占导航位。displayMode 从 TV 切到标准时
                    // tab 可能还停在 0（刷剧槽），indexOf 会是 -1 —— 回退到
                    // 发现（0），否则 NavigationRail 断言 selectedIndex 越界。
                    selectedIndex: _navIndex(tab),
                    onDestinationSelected: (index) =>
                        _changeTab(_navTabs[index]),
                    labelType: NavigationRailLabelType.all,
                    groupAlignment: -.8,
                    destinations: [
                      for (final entry in _navTabs)
                        NavigationRailDestination(
                          icon: Icon(_navIcons(entry).$1),
                          selectedIcon: Icon(_navIcons(entry).$2),
                          label: Text(_navLabel(entry)),
                        ),
                    ],
                  ),
                  const VerticalDivider(width: 1, thickness: 1),
                ],
                Expanded(
                  // 0.2.26 修正（用户反馈"每次回到首页都会重新刷新"）：
                  //
                  // 原先这里用 `_tab == _feedIndex ? A : _tab == B ? ...` 的三元表达式
                  // 直接构建，切换标签时**未选中的页面会被销毁**，切回来时重建，
                  // 于是首页（竖滑流）每次都重新加载、丢失播放进度与滚动位置。
                  //
                  // 改用 `IndexedStack`：所有页面同时存在树中，只显示当前一个。
                  // 这样首页（含播放器）在切标签时保持存活，不再重建。
                  //
                  // 刷新时机改为（用户明确要求）：
                  // - 手动双击「首页」标签（_onTabDoubleTap → _feedRefresh++）；
                  // - 退到后台再回来（前后台切换时首页会因内存回收自然重载，
                  //   同时 _feedRefresh 由生命周期兜底触发）。
                  child: IndexedStack(
                    index: tab,
                    children: [
                      // 首页（0.8.3）：电视和手机是两个完全不同的东西。
                      //
                      // 手机：竖滑短视频流（刷到就播，上下滑换剧）。
                      // 电视：横向海报行（继续观看 / 热门 / 分类），
                      //       竖滑流降级为「开始刷剧」按钮推进去的独立页面。
                      //
                      // 为什么不在电视上继续用竖滑流：遥控器上下键只能"下一部"，
                      // 用户既看不到剧库里有什么，也回不到刚才看过的那部；
                      // 而且一进应用就自动播，电视上很吵。
                      //
                      // 0.9.3：隐藏标签页里的动画（加载转圈、骨架屏、进度条）
                      // 以前在 IndexedStack 里照样每帧 tick，后台一直 60fps
                      // 调度帧，拖慢整机。用 TickerMode 把非当前页的 Ticker
                      // 静音，切回来自动恢复。
                      TickerMode(
                        enabled: tab == _feedIndex,
                        child: !_builtTabs.contains(_feedIndex)
                            ? const SizedBox.shrink()
                            : television
                            ? TvHomeScreen(
                              repository: widget.repository,
                              items: _visible,
                              history: widget.store.history,
                              loading: _loading,
                              searchQuery: _tvSearchQuery,
                              searchMode: _searchMode,
                              onClearSearch: _clearSearch,
                              emptyMessage: widget.store.sources.isEmpty
                                  ? '暂无可用站源，请联系管理员开放'
                                  : null,
                              onOpen: _openDrama,
                              onResume: (entry) =>
                                  _openDrama(entry.drama, resume: true),
                              onStartFeed: _startFeed,
                              onBrowse: () => _changeTab(_discoverIndex),
                              onSearch: () => unawaited(_televisionSearch()),
                              onRefresh: _refreshCatalog,
                              onContentReady: widget.onFeedReady,
                            )
                          : VerticalFeedScreen(
                              repository: widget.repository,
                              store: widget.store,
                              embedded: true,
                              sources: _group.sources,
                              hongguoGenres: _feedHongguoGenres,
                              playerFactory: widget.feedPlayerFactory,
                              refreshSignal: _feedRefresh,
                              onReady: widget.onFeedReady,
                              active: tab == _feedIndex,
                            ),
                      ),
                      // 发现页。
                      TickerMode(
                        enabled: tab == _discoverIndex,
                        child: !_builtTabs.contains(_discoverIndex)
                            ? const SizedBox.shrink()
                            : widget.store.sources.isEmpty
                            ? const StatusPanel(
                                title: '暂无可用站源',
                                message: '请联系管理员为当前用户开放站源。',
                              )
                            : _catalog(
                                selectionInBody: desktop || television,
                                active: tab == _discoverIndex && !pip,
                              ),
                      ),
                      // 追剧页。
                      TickerMode(
                        enabled: tab == _followIndex,
                        child: !_builtTabs.contains(_followIndex)
                            ? const SizedBox.shrink()
                            : SavedLibrary(
                                key: const ValueKey('saved-tab-follow'),
                                repository: widget.repository,
                                store: widget.store,
                                history: false,
                                onOpen: _openDrama,
                                onContinue: (drama) =>
                                    _openDrama(drama, resume: true),
                                onDownload:
                                    widget.repository.supportsDownloads &&
                                        widget.store.canDownload
                                    ? (drama) =>
                                          _openDrama(drama, download: true)
                                    : null,
                              ),
                      ),
                      // 最近观看。
                      TickerMode(
                        enabled: tab == _historyIndex,
                        child: !_builtTabs.contains(_historyIndex)
                            ? const SizedBox.shrink()
                            : SavedLibrary(
                                key: const ValueKey('saved-tab-history'),
                                repository: widget.repository,
                                store: widget.store,
                                history: true,
                                onOpen: _openDrama,
                                onContinue: (drama) =>
                                    _openDrama(drama, resume: true),
                                onDownload:
                                    widget.repository.supportsDownloads &&
                                        widget.store.canDownload
                                    ? (drama) =>
                                          _openDrama(drama, download: true)
                                    : null,
                              ),
                      ),
                      // 下载。
                      if (widget.store.canDownload)
                        TickerMode(
                          enabled: tab == _downloadIndex,
                          child: _downloadVisited
                              ? DownloadsScreen(
                                  repository: widget.repository,
                                  store: widget.store,
                                  embedded: true,
                                  active: tab == _downloadIndex,
                                )
                              : const SizedBox.shrink(),
                        ),
                    ],
                  ),
                ),
              ],
            ),
          ),
          bottomNavigationBar: desktop || television || pip
              ? null
              : _selectionMode
              ? _selectionBar()
              : AppBottomNavigation(
                  selectedIndex: _navIndex(tab),
                  onDestinationSelected: (index) => _changeTab(_navTabs[index]),
                  onDestinationDoubleTap: (index) =>
                      _onTabDoubleTap(_navTabs[index]),
                  destinations: [
                    for (final entry in _navTabs)
                      NavigationDestination(
                        icon: Icon(_navIcons(entry).$1),
                        selectedIcon: Icon(_navIcons(entry).$2),
                        label: _navLabel(entry),
                      ),
                  ],
                ),
        );
        // PiP 时不包 CallbackShortcuts：Esc 要留给 WindowsPip 退出小窗，
        // 不能被这里的「返回上一页」吃掉。
        if (pip) return scaffold;
        // 0.8.41：**外层结构必须与是否多选无关**。
        //
        // 以前非多选时直接 `return scaffold`，进多选才套 PopScope +
        // CallbackShortcuts —— 一进多选，整棵 Scaffold 子树被重建，
        // CustomScrollView 的 ScrollPosition 跟着丢（没有 PageStorageKey），
        // 表现就是「点一下多选，列表跳回顶部」。现在两种状态包同样的两层，
        // 只改 canPop，滚动位置不再受影响。
        return PopScope(
          // 电视（0.8.1）：所有返回都先交给 `_televisionBack` 逐层退让。
          // 手机：不在多选时直接交给系统退出。
          canPop: !_selectionMode && !television,
          onPopInvokedWithResult: (didPop, result) {
            if (didPop) return;
            unawaited(_televisionBack());
          },
          child: CallbackShortcuts(
            bindings: {
              const SingleActivator(LogicalKeyboardKey.escape): _keyboardBack,
              const SingleActivator(LogicalKeyboardKey.goBack): _keyboardBack,
            },
            child: scaffold,
          ),
        );
      },
    ),
  );

  /// 发现页标题区（0.8.38）：站源切换 + 「刷剧」主行动，合成一个视觉组。
  ///
  /// 之前「刷剧」孤零零挂在内容区顶部，左边一个红胶囊、右边一句「分类 · 54 个」，
  /// 用户原话是"单调一个按钮上面，给人看的吗"。现在把它提到顶栏，紧挨站源胶囊，
  /// 做成品牌渐变的胶囊按钮——顶栏就两组东西：看什么（站源）、去刷剧（主行动），
  /// 内容区从分类条直接开始。
  /// 发现页顶栏：站源下拉 + 「刷剧」。
  ///
  /// 0.8.42：外面套 `IntrinsicHeight` + `CrossAxisAlignment.stretch`，让两个
  /// 胶囊**强制等高**。只靠各自的 minHeight 不够 —— 系统字体放大到 2 倍时，
  /// 站源那侧的文字被父级行压到 22px、刷剧是 25px，两个胶囊就差 3px，
  /// 一行里还是高低不齐。stretch 让它们各自拉伸到这一行的最大高度，
  /// 任何字号下都严丝合缝。
  Widget _discoverHeader() => IntrinsicHeight(
    child: Row(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Flexible(child: _sourceMenu()),
        if (widget.store.sources.isNotEmpty) ...[
          const SizedBox(width: 8),
          _feedEntryChip(),
        ],
      ],
    ),
  );

  /// 「全部剧集」标题行（0.8.40；0.8.41 起钉在顶部，并接管排序与筛选）。
  ///
  /// 原来它是 `DiscoverStage.footerLabel`，跟着舞台一起渲染 —— 舞台在搜索 /
  /// 选分类 / 推荐模式下会隐藏，这一行也跟着消失。现在多选下载入口挂在这行
  /// 右侧（用户要求"下载选择放在全部剧集处"），所以必须常驻。
  ///
  /// 0.8.41：
  /// - 变成 `SliverPersistentHeader(pinned: true)` —— 滑过之后「全部剧集」这一行
  ///   停在顶部不动，用户在多选/排序时始终看得见入口；
  /// - 排序与筛选从顶栏图标 / 溢出菜单搬到这里，做成常驻胶囊（当前排序直接
  ///   写在按钮上，筛选生效时点亮品牌色）。
  ///
  /// 限宽 860 居中，和舞台对齐；下面的剧库网格仍然整宽。
  Widget _catalogHeader() {
    final scheme = Theme.of(context).colorScheme;
    final selectable =
        !_showRecommendations &&
        !_selectionMode &&
        widget.store.canDownload &&
        widget.repository.supportsDownloads;
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 860),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16),
          child: Row(
            children: [
              Text(
                '全部剧集',
                style: TextStyle(
                  fontSize: 17,
                  height: 1.1,
                  fontWeight: FontWeight.w800,
                  letterSpacing: -.3,
                  color: scheme.onSurface,
                ),
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Container(
                  height: 1,
                  color: scheme.outlineVariant.withValues(alpha: .6),
                ),
              ),
              const SizedBox(width: 8),
              _catalogViewChip(),
              if (selectable) ...[
                const SizedBox(width: 6),
                _selectDramasChip(),
              ],
            ],
          ),
        ),
      ),
    );
  }

  /// 标题行固定高度：随字体缩放自适应，避免大字号下被裁。
  double _catalogHeaderExtent(BuildContext context) {
    final scaler = MediaQuery.textScalerOf(context);
    final title = scaler.scale(17) * 1.1;
    // 胶囊 = 图标/文字行高 + 上下各 5 的内边距 + 1px 描边。
    final chip = max(scaler.scale(11.5) * 1.35, 14) + 12;
    return max(title, chip) + 18;
  }

  /// 窄屏 / 大字号时按钮只留图标，避免标题行溢出。
  bool get _denseCatalogHeader {
    final scaled = MediaQuery.textScalerOf(context).scale(11.5);
    return MediaQuery.sizeOf(context).width < 360 || scaled > 17;
  }

  /// 当前筛选是否生效（任一筛选维度非空，不含排序）。
  bool _catalogViewFiltered(CatalogView view) =>
      _filterState.activeFilterCount > 0;

  /// 排序与筛选入口（0.8.41：从顶栏 / 溢出菜单搬到「全部剧集」旁边）。
  ///
  /// 常态是淡填充胶囊，显示「筛选」；排序非默认或筛了
  /// 剧集状态 / 标签时整颗点亮品牌色，用户一眼能看出"列表被改过"。
  /// 0.9.2：筛选生效时按钮上直接显示「已筛选」—— 之前只认剧集状态、漏了
  /// 标签筛选，只勾标签时外面还显示排序名，看不出列表被筛过。
  Widget _catalogViewChip() {
    final scheme = Theme.of(context).colorScheme;
    final view = _effectiveView;
    final activeCount = _filterState.activeCount;
    final active = activeCount > 0;
    final dense = _denseCatalogHeader;
    final label = activeCount > 0 ? '筛选·$activeCount' : '筛选';
    final foreground = active ? scheme.primary : scheme.onSurfaceVariant;
    return Material(
      key: const ValueKey('open-catalog-view'),
      color: Colors.transparent,
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: () => setState(() => _catalogPanelOpen = !_catalogPanelOpen),
        child: Ink(
          decoration: BoxDecoration(
            color: active || _catalogPanelOpen
                ? scheme.primary.withValues(alpha: .12)
                : scheme.onSurface.withValues(alpha: .07),
            borderRadius: BorderRadius.circular(999),
            border: active || _catalogPanelOpen
                ? Border.all(color: scheme.primary.withValues(alpha: .5))
                : null,
          ),
          child: Padding(
            padding: EdgeInsets.symmetric(horizontal: dense ? 7 : 9, vertical: 5),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  _catalogPanelOpen
                      ? Icons.expand_less_rounded
                      : Icons.tune_rounded,
                  size: 14,
                  color: foreground,
                ),
                if (!dense) ...[
                  const SizedBox(width: 4),
                  Text(
                    label,
                    style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w600,
                      color: foreground,
                    ),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// 多选下载入口（0.8.40：从顶栏挪到「全部剧集」标题行）。
  ///
  /// 0.8.41：和排序胶囊同一套视觉；点它只切换选择态，**不动滚动位置**。
  Widget _selectDramasChip() {
    final scheme = Theme.of(context).colorScheme;
    final dense = _denseCatalogHeader;
    return Material(
      key: const ValueKey('select-catalog-dramas'),
      color: Colors.transparent,
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: _stageSelect,
        child: Ink(
          decoration: BoxDecoration(
            color: scheme.onSurface.withValues(alpha: .07),
            borderRadius: BorderRadius.circular(999),
          ),
          child: Padding(
            padding: EdgeInsets.symmetric(horizontal: dense ? 7 : 9, vertical: 5),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  Icons.checklist_rounded,
                  size: 14,
                  color: scheme.onSurfaceVariant,
                ),
                if (!dense) ...[
                  const SizedBox(width: 4),
                  Text(
                    '多选',
                    style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w600,
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// 「刷剧」主行动按钮（0.8.38）：品牌渐变胶囊，顶栏里唯一的强调色元素。
  ///
  /// 点按走 [_startFeed] 独立路由，返回键直接回发现页，不会在底层留下一个
  /// 正在播放的竖滑页（那正是 PiP 双声音的成因）。
  Widget _feedEntryChip() => Material(
    key: const ValueKey('discover-feed-entry'),
    color: Colors.transparent,
    shape: const StadiumBorder(),
    clipBehavior: Clip.antiAlias,
    child: Ink(
      decoration: const BoxDecoration(
        gradient: LinearGradient(
          colors: [Color(0xFFFF7A5C), Color(0xFFD9342B)],
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
        ),
      ),
      child: InkWell(
        onTap: _startFeed,
        // 0.8.42：和站源下拉用同一个高度下限（[topBarChipHeight]）。
        // 内边距上下各 6，所以这里减 12 —— 两个胶囊必须一样高，否则
        // 同一行里一高一低（用户反馈"站源比刷剧高"）。
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 6),
          child: ConstrainedBox(
            constraints: const BoxConstraints(
              minHeight: topBarChipHeight - 12,
            ),
            child: const Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.play_arrow_rounded, size: 17, color: Colors.white),
                SizedBox(width: 2),
                Text(
                  '刷剧',
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w800,
                    color: Colors.white,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    ),
  );

  Widget _catalog({required bool selectionInBody, required bool active}) {
    final items = _visible;
    final television = AppLayout.isTelevision(context);
    final viewFiltered = _catalogViewFiltered(_effectiveView);
    final canLoadMore =
        _hasMore &&
        !_loadingMore &&
        (!_onlineSearch ||
            _search.text.isEmpty ||
            _group.sources.any((source) => source.pagedSearch));
    void clearFilter() => _clearAllFilters();
    return Column(
      children: [
        // 0.8.38：桌面原来那块 Jellyfin 式单张主推横幅已经撤掉——热榜轮播
        // （`DiscoverStage`）在手机和桌面用同一套卡面，桌面是"左文右图"，
        // 再留一张静态横幅就是两个头。
        if (_searchVisible && !television)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
            child: SearchInput(
              key: ValueKey('search-${_group.id}'),
              controller: _search,
              autofocus: true,
              hint: _searchHint,
              suggestions: _searchSuggestions
                  ? widget.repository.suggestions
                  : null,
              onChanged: _searchChanged,
              onCancel: () => unawaited(widget.repository.cancelSuggestions()),
              onSearch: _submitSearch,
            ),
          ),
        // 0.9.5：搜索方式选择（远程搜索 / 本地缓存），让用户自己决定搜索
        // 是否联网；选择结果持久化到本地设置。
        if (_searchVisible && !television)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SearchModeSelector(
                  mode: _searchMode,
                  onChanged: _setSearchMode,
                ),
                const SizedBox(height: 4),
                Text(
                  _searchMode == 'local'
                      ? '只搜索本地缓存（分片索引 / 本机剧库），不联网'
                      : '向站源在线搜索；分片大站源远程失败时自动回退本地缓存',
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ],
            ),
          ),
        if (_searchVisible &&
            _search.text.trim().isEmpty &&
            widget.store.recentSearches.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: Row(
              children: [
                Expanded(
                  child: SingleChildScrollView(
                    scrollDirection: Axis.horizontal,
                    child: Row(
                      children: [
                        for (final query in widget.store.recentSearches)
                          Padding(
                            padding: const EdgeInsets.only(right: 8),
                            child: ActionChip(
                              avatar: const Icon(
                                Icons.history_rounded,
                                size: 16,
                              ),
                              label: Text(query),
                              onPressed: () => _submitSearch(query),
                            ),
                          ),
                      ],
                    ),
                  ),
                ),
                IconButton(
                  tooltip: '清空最近搜索',
                  onPressed: () =>
                      saveUserChange(context, widget.store.clearRecentSearches),
                  icon: const Icon(Icons.delete_outline_rounded, size: 20),
                ),
              ],
            ),
          ),
        CatalogFilters(
          key: ValueKey('filters-${_group.id}'),
          categories: _displayCategories,
          category: _displayCategory,
          selectedIds: _showRecommendations
              ? {_recommendationCategory}
              : {
                  if (_category.isNotEmpty) _category,
                  if (_timeSelections[_group.id] != null)
                    _timeSelections[_group.id]!.id,
                  if (_seasonSelections[_group.id] != null)
                    _seasonSelections[_group.id]!.id,
                  if (_giriYearSelections[_group.id] != null)
                    _giriYearSelections[_group.id]!.id,
                  if (_category.isEmpty &&
                      _timeSlot.isEmpty &&
                      _seasonSlot.isEmpty &&
                      _giriYearSlot.isEmpty)
                    '',
                },
          // 0.9.2：站源只有一个分类时整条分类选择隐藏。
          showCategories: _hasCategoryChoice,
          error: _categoriesError,
          onCategory: _changeCategory,
          onRetry: () => _loadCategories(force: true),
          onEditSections: _editStage,
          // 0.8.41：手机 / 桌面的榜单入口从"条右端的描边胶囊"改成筛选条的
          // 第一个 chip（和分类 chip 同款圆角），电视仍用自己的
          // `tv-catalog-rankings`。
          onRankings: _openRankings,
          rankingsEnabled: widget.store.sources.isNotEmpty,
          trailing: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              // 0.8.7：电视没有顶部栏了，榜单/排序/更新并到剧类行右侧。
              if (television) ...[
                RemoteButton(
                  key: const ValueKey('tv-catalog-rankings'),
                  label: '榜单',
                  icon: Icons.leaderboard_outlined,
                  onPressed: widget.store.sources.isEmpty
                      ? null
                      : _openRankings,
                ),
                const SizedBox(width: 6),
                RemoteButton(
                  key: const ValueKey('tv-catalog-sort'),
                  label: _catalogPanelOpen
                      ? '收起'
                      : _filterState.activeCount > 0
                      ? '筛选·${_filterState.activeCount}'
                      : '筛选',
                  icon: Icons.sort_rounded,
                  onPressed: () => setState(
                    () => _catalogPanelOpen = !_catalogPanelOpen,
                  ),
                ),
                const SizedBox(width: 6),
                RemoteButton(
                  key: const ValueKey('tv-catalog-refresh'),
                  label: '更新',
                  icon: Icons.refresh_rounded,
                  onPressed: widget.store.sources.isEmpty
                      ? null
                      : _refreshCatalog,
                ),
                const SizedBox(width: 6),
              ],
              if (_supportsVipFilter)
                IconButton(
                  tooltip: widget.store.hideVip ? 'VIP：隐藏' : 'VIP：显示',
                  onPressed: () async {
                    await saveUserChange(
                      context,
                      () => widget.store.setHideVip(!widget.store.hideVip),
                    );
                    if (mounted) _refreshStage();
                  },
                  icon: VipIcon(hidden: widget.store.hideVip),
                ),
            ],
          ),
        ),
        if (_showRecommendations)
          Expanded(
            child: GestureDetector(
              onHorizontalDragEnd: television ? null : _swipeCategory,
              child: RecommendationsScreen(
                repository: widget.repository,
                store: widget.store,
                embedded: true,
              ),
            ),
          )
        else ...[
          // 0.9.2：排序与筛选改成标题行下方行内展开的卡片，不再是底部弹窗。
          if (_catalogPanelOpen) _catalogViewPanel(),
          // 0.8.38：发现页**不展示任何加载错误**。
          //
          // 用户两次明确要求："错误不要体现在发现页，可以体现在站源管理处"、
          // "让用户无感"。所以这里既不亮横幅、也不给「重试」按钮：
          // - 有内容时：原地继续显示，后台静默重试（见 `_scheduleSilentRetry`）；
          // - 没内容时：保持骨架屏，看起来就是"还在加载"，重试成功后自然出现。
          // 站源真实健康状况统一在「站源管理」页看。
          if (_loading && _items.isNotEmpty)
            const LinearProgressIndicator(minHeight: 2),
          Expanded(
            child: GestureDetector(
              onHorizontalDragEnd: television ? null : _swipeCategory,
              child: _loading && _items.isEmpty
                  ? const DramaGridSkeleton()
                  : items.isEmpty
                  ? StatusPanel(
                      title: viewFiltered
                          ? '没有符合筛选的短剧'
                          : _submittedQuery.isNotEmpty
                          ? '没有找到匹配的短剧'
                          : '暂时没有内容',
                      message: viewFiltered
                          ? canLoadMore
                                ? '已加载的 ${_items.length} 条中没有符合的，可以继续加载更多，或清除筛选。'
                                : '清空筛选条件，或换个排序再看看。'
                          : _hideVip
                          ? '可以换个搜索词，或显示 VIP 内容。'
                          : widget.store.sources.length > 1
                          ? '可以换个搜索词或切换站源。'
                          : _submittedQuery.isNotEmpty
                          ? '可以换个搜索词，或下拉刷新。'
                          : '下拉刷新看看，或稍后再来。',
                      onRetry: canLoadMore
                          ? () => _load(more: true)
                          : viewFiltered
                          ? clearFilter
                          : null,
                      action: canLoadMore ? '加载更多' : '清除筛选',
                      secondaryAction: viewFiltered && canLoadMore
                          ? TextButton(
                              onPressed: clearFilter,
                              child: const Text('清除筛选'),
                            )
                          : null,
                    )
                  : LayoutBuilder(
                      builder: (context, constraints) {
                        if (television) {
                          final grid = _televisionGrid(
                            items,
                            constraints.maxWidth,
                            key:
                                'catalog-${_group.id}-$_category-$_submittedQuery',
                            controller: _scroll,
                            footer: Padding(
                              padding: const EdgeInsets.fromLTRB(18, 0, 18, 24),
                              child: Center(
                                child: _loadingMore
                                    ? const LoadingHint(
                                        message: '正在加载更多剧集…',
                                        compact: true,
                                      )
                                    : _hasMore
                                    ? RemoteButton(
                                        label: '加载更多',
                                        icon: Icons.expand_more,
                                        onPressed: () => _load(more: true),
                                      )
                                    : const Text('已经看到这里的全部剧集'),
                              ),
                            ),
                          );
                          if (!_catalogPanelOpen) return grid;
                          return Column(
                            children: [
                              Padding(
                                padding: const EdgeInsets.only(top: 2),
                                child: _catalogViewPanel(scrollable: true),
                              ),
                              Expanded(child: grid),
                            ],
                          );
                        }
                        final padding = constraints.maxWidth < 600
                            ? 16.0
                            : 24.0;
                        return RefreshIndicator(
                          onRefresh: _refreshCatalog,
                          child: CustomScrollView(
                            controller: _scroll,
                            physics: const AlwaysScrollableScrollPhysics(),
                            slivers: [
                              // 0.8.38：顶部舞台（热榜轮播 / 分类入口 / 图文
                              // 混排），下面才是完整剧库。舞台只读本地缓存，
                              // 不发任何请求。
                              if (_stageVisible)
                                // RepaintBoundary：舞台里有 PageView / 指示器 /
                                // 多张海报，滚动下方剧库时不该跟着整块重绘。
                                SliverToBoxAdapter(
                                  child: RepaintBoundary(
                                    child: DiscoverStage(
                                      key: const ValueKey('discover-stage'),
                                      billboard: _billboard,
                                      billboardLabel: _billboardLabel,
                                      billboardStartRank: _billboardStartRank,
                                      categories: _categoryCards,
                                      featured: _featured,
                                      repository: widget.repository,
                                      active: active,
                                      onOpen: _stageOpen,
                                      onPlay: _stagePlay,
                                      onCategory: _stageCategory,
                                      onEditCategories: _stageEditCategories,
                                      onRefresh: _stageRefresh,
                                    ),
                                  ),
                                ),
                              // 0.8.40：「全部剧集」标题行从舞台里搬出来，
                              // 变成常驻 sliver —— 多选下载入口挂在这一行，
                              // 而舞台在搜索 / 选分类 / 推荐模式下不出现，
                              // 跟着舞台走会让多选入口时有时无。
                              // 0.8.41：改成 pinned —— 滑过之后这一行停在顶部，
                              // 多选 / 排序入口始终在手边。
                              SliverPersistentHeader(
                                pinned: true,
                                delegate: _CatalogHeaderDelegate(
                                  extent: _catalogHeaderExtent(context),
                                  background:
                                      Theme.of(context).scaffoldBackgroundColor,
                                  divider: Theme.of(
                                    context,
                                  ).colorScheme.outlineVariant,
                                  child: _catalogHeader(),
                                ),
                              ),
                              SliverPadding(
                                padding: EdgeInsets.fromLTRB(
                                  padding,
                                  0,
                                  padding,
                                  16,
                                ),
                                sliver: SliverGrid(
                                  gridDelegate: dramaGridDelegate(
                                    context,
                                    constraints.maxWidth - 2 * padding,
                                  ),
                                  delegate: SliverChildBuilderDelegate(
                                    (_, index) => _catalogTile(items[index]),
                                    childCount: items.length,
                                  ),
                                ),
                              ),
                              SliverToBoxAdapter(
                                child: Padding(
                                  padding: const EdgeInsets.only(bottom: 24),
                                  child: Center(
                                    child: _loadingMore
                                        ? const LoadingHint(
                                            message: '正在加载更多剧集…',
                                            compact: true,
                                          )
                                        : _hasMore
                                        ? OutlinedButton.icon(
                                            onPressed: () => _load(more: true),
                                            icon: const Icon(
                                              Icons.expand_more_rounded,
                                            ),
                                            label: const Text('加载更多'),
                                          )
                                        : Text(
                                            '已经看到这里的全部剧集',
                                            style: TextStyle(
                                              color: Theme.of(
                                                context,
                                              ).colorScheme.onSurfaceVariant,
                                              fontSize: 12,
                                            ),
                                          ),
                                  ),
                                ),
                              ),
                            ],
                          ),
                        );
                      },
                    ),
            ),
          ),
          if (_selectionMode && selectionInBody)
            _selectionBar(safeBottom: false),
        ],
      ],
    );
  }

  Widget _selectionBar({bool safeBottom = true}) {
    final theme = Theme.of(context);
    final count = _selectedDramas.length;
    return Material(
      color: theme.colorScheme.surface,
      child: Container(
        width: double.infinity,
        decoration: BoxDecoration(
          border: Border(
            top: BorderSide(color: theme.colorScheme.outlineVariant),
          ),
        ),
        child: SafeArea(
          top: false,
          bottom: safeBottom,
          minimum: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
          child: LayoutBuilder(
            builder: (context, constraints) {
              final summary = Semantics(
                liveRegion: true,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      count == 0 ? '点选要下载的短剧' : '已选 $count 部',
                      style: theme.textTheme.titleSmall?.copyWith(
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      count == 0
                          ? '最多 ${BatchDownloads.maxDramas} 部'
                          : '下一步选择分集和画质',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                  ],
                ),
              );
              final next = FilledButton(
                key: const ValueKey('download-selected-dramas'),
                onPressed: count == 0 ? null : _downloadSelected,
                style: FilledButton.styleFrom(
                  minimumSize: const Size(96, 48),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 20,
                    vertical: 12,
                  ),
                ),
                child: const Text('下一步'),
              );
              if (constraints.maxWidth < 320 ||
                  MediaQuery.textScalerOf(context).scale(14) > 21) {
                return Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [summary, const SizedBox(height: 12), next],
                );
              }
              return Row(
                children: [
                  Expanded(child: summary),
                  const SizedBox(width: 16),
                  next,
                ],
              );
            },
          ),
        ),
      ),
    );
  }

  Widget _televisionGrid(
    List<Drama> items,
    double width, {
    required String key,
    ScrollController? controller,
    Widget? footer,
  }) {
    final columns = ((width - 36) / 120).floor().clamp(1, 10);
    final tileWidth = (width - 36 - (columns - 1) * 14) / columns;
    return RemoteGrid(
      key: ValueKey('tv-grid-$key'),
      itemKeys: items.map((item) => item.id).toList(),
      columns: columns,
      // Use the actual RemoteGrid cell width. The old tileWidth - 14/+14
      // formula under-allocated a 2:3 poster and could overflow on 720p TV layouts.
      itemExtent: DramaTile.extentFor(context, tileWidth),
      controller: controller,
      footer: footer,
      padding: const EdgeInsets.fromLTRB(18, 2, 18, 18),
      itemBuilder: (_, index, node, onFocus) =>
          _catalogTile(items[index], focusNode: node, onFocus: onFocus),
    );
  }
}

/// 「全部剧集」标题行的吸顶 sliver（0.8.41）。
///
/// 高度固定（随字体缩放由 [_HomeScreenState._catalogHeaderExtent] 算），
/// 内容滚到它下面时铺一层不透明底色，否则海报会从标题后面透出来；
/// `overlapsContent` 为真时补一条细分割线，滚动状态一眼可辨。
class _CatalogHeaderDelegate extends SliverPersistentHeaderDelegate {
  _CatalogHeaderDelegate({
    required this.extent,
    required this.background,
    required this.divider,
    required this.child,
  });

  final double extent;
  final Color background;
  final Color divider;
  final Widget child;

  @override
  double get minExtent => extent;

  @override
  double get maxExtent => extent;

  @override
  Widget build(BuildContext context, double shrinkOffset, bool overlaps) =>
      DecoratedBox(
        decoration: BoxDecoration(
          color: background,
          border: overlaps
              ? Border(bottom: BorderSide(color: divider, width: 1))
              : null,
        ),
        child: child,
      );

  @override
  bool shouldRebuild(covariant _CatalogHeaderDelegate old) =>
      old.extent != extent ||
      old.background != background ||
      old.divider != divider ||
      old.child != child;
}

/// 站源选择弹窗（0.6.11 新增）。
///
/// 用户反馈原下拉菜单"点一下就修改、多选要多点很多次"，
/// 故改为弹窗内自由勾选、**按「确定」才生效**。
///
/// 内部只维护 `Set<String>`（分组 id），按「确定」时
/// `Navigator.pop(selected)` 把结果交回调用方，由调用方展开成站点 id。
class _SourcePickerSheet extends StatefulWidget {
  const _SourcePickerSheet({
    required this.groups,
    required this.initial,
    required this.allSources,
    required this.scope,
    required this.onScope,
    required this.scopeSwitchUnlocked,
    this.television = false,
  });

  final List<SourceGroup> groups;
  final Set<String> initial;
  final List<SourceSite> allSources;

  /// 当前站源作用域（0.9.0）：普通 / 黑洞，互斥。
  final SourceScope scope;

  /// 是否显示「切换到…站源」按钮（0.9.3 彩蛋）：只有触发彩蛋
  /// （[LocalStore.eggUnlocked]）的用户才看得到这个入口。
  final bool scopeSwitchUnlocked;

  /// 点「切换到…站源」时回调；参数是弹窗当前展示的作用域，返回 null 表示
  /// 用户取消（不切换）。
  ///
  /// 由 [HomeScreen] 负责口令与确认弹窗 —— 弹窗自己不做二次确认，
  /// 这样电视端遥控器焦点不会被多层弹窗打断。
  final Future<SourceScope?> Function(SourceScope current) onScope;

  /// 电视模式：加大字号/点击区，并给每一行挂 RemoteTarget 焦点。
  ///
  /// 由调用方显式传入而不是只读 `AppLayout`，这样在纯 widget 测试里
  /// 也能直接构造电视版弹窗。
  final bool television;

  @override
  State<_SourcePickerSheet> createState() => _SourcePickerSheetState();
}

class _SourcePickerSheetState extends State<_SourcePickerSheet> {
  late final Set<String> _selected = {...widget.initial};

  /// 弹窗内维护的作用域副本（0.9.0）：点了切换立刻刷新列表，
  /// 但只有在按「确定」时才把作用域一起写回，按「取消」等于没切过。
  late SourceScope _scope = widget.scope;

  /// 切换按钮是否正在跑（口令弹窗 / 落盘），防重复点。
  bool _switching = false;

  bool get _tv => widget.television || AppLayout.isTelevision(context);

  /// 遥控器初始落点：优先停在**已勾选**的第一个分组上，
  /// 这样一打开就知道"现在用的是哪个源"，而不是从列表头开始瞎摸。
  int get _autoFocusIndex {
    final index = widget.groups.indexWhere(
      (group) => _selected.contains(group.id),
    );
    return index < 0 ? 0 : index;
  }

  void _toggle(String groupId) {
    setState(() {
      if (!_selected.remove(groupId)) _selected.add(groupId);
    });
  }

  void _selectAll() {
    setState(() {
      _selected
        ..clear()
        ..addAll(_visibleGroups.map((group) => group.id));
    });
  }

  void _clearAll() => setState(_selected.clear);

  /// 弹窗里显示的站源分组：按 [_scope] 现算，切换后立刻换成另一批。
  ///
  /// 传进来的 [allSources] 必须是**两个作用域的全集**：弹窗内的切换只在
  /// 本地改 `_scope`，不到按「确定」不落盘，所以这里不能依赖调用方已经
  /// 按作用域过滤好的列表——否则切过去之后过滤结果互相矛盾，列表直接空掉。
  List<SourceGroup> get _visibleGroups {
    final sites = widget.allSources
        .where((site) => SourceSite.isBlackhole(site.id) ==
            (_scope == SourceScope.blackhole))
        .toList();
    return SourceGroup.fromSources(sites);
  }

  Future<void> _switchScope() async {
    if (_switching) return;
    setState(() => _switching = true);
    SourceScope? next;
    try {
      next = await widget.onScope(_scope);
    } finally {
      if (mounted) setState(() => _switching = false);
    }
    if (next == null || !mounted || next == _scope) return;
    setState(() {
      _scope = next!;
      // 换了一批站源，原来的勾选已经全都不在列表里了：
      // 直接勾上新作用域的第一个分组，避免"确定"时一个都没选。
      _selected
        ..clear()
        ..addAll(
          _visibleGroups.isEmpty ? const [] : {_visibleGroups.first.id},
        );
    });
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = theme.colorScheme;
    final tv = _tv;
    final groups = _visibleGroups;
    final selectedCount = _selected.length;
    final groupCount = groups.length;
    final blackhole = _scope == SourceScope.blackhole;
    return Container(
      decoration: BoxDecoration(
        color: colors.surface,
        borderRadius: BorderRadius.circular(tv ? 24 : 18),
        border: tv
            ? Border.all(
                color: colors.outlineVariant.withValues(alpha: .8),
                width: 1,
              )
            : null,
        boxShadow: tv
            ? [
                BoxShadow(
                  color: Colors.black.withValues(alpha: .45),
                  blurRadius: 32,
                  spreadRadius: 4,
                ),
              ]
            : null,
      ),
      padding: EdgeInsets.fromLTRB(
        tv ? 18 : 16,
        14,
        tv ? 18 : 16,
        tv ? 14 : 12,
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  '选择站源',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: tv ? 19 : 17,
                    fontWeight: FontWeight.w800,
                  ),
                ),
              ),
              // 已选计数：多选时最容易"忘了自己勾了几个"。
              Container(
                padding: EdgeInsets.symmetric(
                  horizontal: tv ? 10 : 8,
                  vertical: tv ? 4 : 2,
                ),
                decoration: BoxDecoration(
                  color: colors.primary.withValues(alpha: .14),
                  borderRadius: BorderRadius.circular(9),
                ),
                child: Text(
                  '已选 $selectedCount/$groupCount',
                  style: TextStyle(
                    fontSize: tv ? 13 : 12,
                    fontWeight: FontWeight.w700,
                    color: colors.primary,
                  ),
                ),
              ),
              SizedBox(width: tv ? 16 : 6),
              _quickAction(
                key: const ValueKey('source-sheet-all'),
                label: '全选',
                onPressed: _selectAll,
              ),
              SizedBox(width: tv ? 8 : 2),
              _quickAction(
                key: const ValueKey('source-sheet-clear'),
                label: '清空',
                onPressed: _clearAll,
              ),
            ],
          ),
          SizedBox(height: tv ? 10 : 8),
          // 0.9.0：作用域切换按钮 —— **一个按钮**，点一次切一次，
          // 不搞「普通 | 黑洞」那种分段 tab。按钮文字写的是"点了会发生什么"。
          // 0.9.3：彩蛋未触发时整个入口不出现（普通用户看不到黑洞站源的存在）。
          if (widget.scopeSwitchUnlocked) ...[
            RemoteTarget(
              key: const ValueKey('source-sheet-scope'),
              onPressed: _switching ? null : _switchScope,
              label: blackhole ? '切换到普通站源' : '切换到黑洞站源',
              child: Container(
                padding: EdgeInsets.symmetric(
                  horizontal: tv ? 14 : 12,
                  vertical: tv ? 10 : 9,
                ),
                decoration: BoxDecoration(
                  color: blackhole
                      ? colors.primary.withValues(alpha: .16)
                      : colors.surfaceContainerHighest.withValues(alpha: .7),
                  borderRadius: BorderRadius.circular(tv ? 12 : 10),
                  border: Border.all(
                    color: blackhole
                        ? colors.primary.withValues(alpha: .55)
                        : colors.outlineVariant.withValues(alpha: .7),
                  ),
                ),
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    Icon(
                      blackhole
                          ? Icons.light_mode_outlined
                          : Icons.blur_on_rounded,
                      size: tv ? 20 : 18,
                      color: blackhole
                          ? colors.primary
                          : colors.onSurfaceVariant,
                    ),
                    SizedBox(width: tv ? 10 : 8),
                    Text(
                      blackhole ? '切换到普通站源' : '切换到黑洞站源',
                      style: TextStyle(
                        fontSize: tv ? 15 : 14,
                        fontWeight: FontWeight.w700,
                        color: blackhole ? colors.primary : colors.onSurface,
                      ),
                    ),
                  ],
                ),
              ),
            ),
            SizedBox(height: tv ? 12 : 8),
          ] else
            const SizedBox.shrink(),
          Text(
            tv
                ? '共 ${groups.fold<int>(0, (sum, group) => sum + group.sources.length)} 个站源，可同时勾选多个聚合浏览'
                : '可同时勾选多个站源聚合浏览',
            style: TextStyle(fontSize: 12, color: colors.onSurfaceVariant),
          ),
          SizedBox(height: tv ? 16 : 8),
          ConstrainedBox(
            constraints: BoxConstraints(
              maxHeight: tv
                  ? (MediaQuery.sizeOf(context).height < 600
                        ? (MediaQuery.sizeOf(context).height - 340).clamp(
                            140.0,
                            240.0,
                          )
                        : (MediaQuery.sizeOf(context).height * 0.46).clamp(
                            180.0,
                            420.0,
                          ))
                  : MediaQuery.sizeOf(context).height * 0.45,
            ),
            child: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  for (var index = 0; index < groups.length; index++)
                    _groupTile(groups[index], index, tv),
                ],
              ),
            ),
          ),
          SizedBox(height: tv ? 16 : 8),
          Row(
            children: [
              Expanded(
                child: _sheetButton(
                  key: const ValueKey('source-sheet-cancel'),
                  label: '取消',
                  tv: tv,
                  onPressed: () => Navigator.of(context).pop(),
                ),
              ),
              SizedBox(width: tv ? 16 : 12),
              Expanded(
                child: _sheetButton(
                  key: const ValueKey('source-sheet-confirm'),
                  label: '确定',
                  tv: tv,
                  filled: true,
                  onPressed: () =>
                      Navigator.of(context).pop((scope: _scope, ids: {..._selected})),
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  /// 单行分组：勾选框 + 名称 + 入口列表。
  ///
  /// 用 RemoteTarget 而不是 CheckboxListTile：后者在电视上只有一个很淡的
  /// 焦点色块，遥控器停在上面几乎看不出来；而且它的点击区只有文字那一行。
  Widget _groupTile(SourceGroup group, int index, bool tv) {
    final colors = Theme.of(context).colorScheme;
    final checked = _selected.contains(group.id);
    final entries = group.sources.map((site) => site.entryName).join(' · ');
    return Padding(
      padding: EdgeInsets.only(bottom: tv ? 8 : 6),
      child: RemoteTarget(
        key: ValueKey('source-sheet-${group.id}'),
        onPressed: () => _toggle(group.id),
        selected: checked,
        autofocus: tv && index == _autoFocusIndex,
        label:
            '${group.name}，${group.sources.length} 个入口，'
            '${checked ? '已选' : '未选'}',
        child: Padding(
          padding: EdgeInsets.symmetric(horizontal: tv ? 10 : 8, vertical: 8),
          child: Row(
            children: [
              _checkBox(checked, tv),
              SizedBox(width: tv ? 14 : 10),
              Expanded(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      group.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 15,
                        fontWeight: FontWeight.w700,
                        color: checked ? colors.primary : colors.onSurface,
                      ),
                    ),
                    if (group.sources.length > 1) ...[
                      const SizedBox(height: 3),
                      Text(
                        '${group.sources.length} 个入口 · $entries',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: tv ? 12 : 11.5,
                          color: colors.onSurfaceVariant,
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _checkBox(bool checked, bool tv) {
    final colors = Theme.of(context).colorScheme;
    final size = tv ? 24.0 : 22.0;
    return AnimatedContainer(
      duration: const Duration(milliseconds: 120),
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: checked ? colors.primary : Colors.transparent,
        borderRadius: BorderRadius.circular(tv ? 9 : 6),
        border: Border.all(
          color: checked ? colors.primary : colors.outline,
          width: 2,
        ),
      ),
      child: checked
          ? Icon(Icons.check_rounded, size: size - 8, color: colors.onPrimary)
          : null,
    );
  }

  /// 全选 / 清空：TV 上同样要能聚焦，所以 TV 用 RemoteTarget，
  /// 手机沿用 TextButton（触屏不需要焦点环，也省一点宽度）。
  Widget _quickAction({
    required Key key,
    required String label,
    required VoidCallback onPressed,
  }) {
    final tv = _tv;
    if (!tv) {
      return TextButton(key: key, onPressed: onPressed, child: Text(label));
    }
    final colors = Theme.of(context).colorScheme;
    return RemoteTarget(
      key: key,
      onPressed: onPressed,
      label: label,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w700,
            color: colors.primary,
          ),
        ),
      ),
    );
  }

  Widget _sheetButton({
    required Key key,
    required String label,
    required bool tv,
    required VoidCallback onPressed,
    bool filled = false,
  }) {
    if (!tv) {
      final child = Text(label);
      return filled
          ? FilledButton(key: key, onPressed: onPressed, child: child)
          : OutlinedButton(key: key, onPressed: onPressed, child: child);
    }
    final colors = Theme.of(context).colorScheme;
    return RemoteTarget(
      key: key,
      onPressed: onPressed,
      label: label,
      child: Container(
        height: 42,
        alignment: Alignment.center,
        decoration: BoxDecoration(
          color: filled ? colors.primary : colors.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(12),
          border: filled
              ? null
              : Border.all(color: colors.outlineVariant, width: 1),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 15,
            fontWeight: FontWeight.w700,
            color: filled ? colors.onPrimary : colors.onSurface,
          ),
        ),
      ),
    );
  }
}

/// 「关于」对话框（0.9.3 彩蛋改造 / rc.8 重排）。
///
/// 作者 `ai0by` 为按钮语义、连点 5 次触发彩蛋（带按下效果与计数圆点）；`repository` 行
/// 为可点击项目仓库链接；底部一行小字标注来源仓库。其它仓库不再单列。
class _AboutAppDialog extends StatefulWidget {
  const _AboutAppDialog({
    required this.store,
    required this.applicationName,
    required this.applicationVersion,
    this.onLocked,
  });

  final LocalStore store;
  final String applicationName;
  final String applicationVersion;

  /// 再次连点作者重新锁定彩蛋后回调，让首页切回红果站源并重载。
  final Future<void> Function()? onLocked;

  @override
  State<_AboutAppDialog> createState() => _AboutAppDialogState();
}

class _AboutAppDialogState extends State<_AboutAppDialog> {
  /// 本次连点触发后的提示：null 未触发过，false 已解锁，true 已锁定。
  bool? _lockedHint;

  Future<void> _tapAuthorEgg() async {
    final wasUnlocked = widget.store.eggUnlocked;
    try {
      if (wasUnlocked) {
        await widget.store.lockEgg();
      } else {
        await widget.store.unlockEgg();
      }
    } catch (_) {
      if (!mounted) return;
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        const SnackBar(content: Text('操作失败，请重试')),
      );
      return;
    }
    if (!mounted) return;
    setState(() => _lockedHint = wasUnlocked);
    if (wasUnlocked) widget.onLocked?.call();
  }

  @override
  Widget build(BuildContext context) {
    return AboutDialog(
      applicationName: widget.applicationName,
      applicationVersion: widget.applicationVersion,
      // 0.8.27：品牌图回滚成位图。SVG 直译的 Path 在渐变/遮罩上
      // 还原不准，直接用美术给的成品 logo，小尺寸下也更稳。
      applicationIcon: Image.asset('assets/logo.jpg', width: 48, height: 48),
      children: [
        const Text('好片随心看，多站源短剧聚合播放器'),
        const SizedBox(height: 12),
        // 检查更新（0.8.18）：只在用户点这里时才发请求。
        // Windows 侧没有 APK 安装通道与 duanju/device 原生实现，
        // 露出这个入口只会让用户点了没反应，所以按平台收起来。
        if (defaultTargetPlatform == TargetPlatform.android) ...[
          UpdateEntry(currentVersion: widget.applicationVersion),
          const SizedBox(height: 12),
        ],
        const Divider(height: 1),
        const SizedBox(height: 12),
        // 作者：整框按钮、连点 5 次触发彩蛋，每次点击有按下效果。
        AboutCredit(
          label: 'author : ',
          name: 'ai0by',
          url: 'https://github.com/ai0by',
          onEggTrigger: _tapAuthorEgg,
        ),
        if (_lockedHint != null) ...[
          const SizedBox(height: 10),
          Align(
            alignment: Alignment.centerLeft,
            child: Text(
              _lockedHint! ? '已锁定黑洞站源入口' : '已解锁黑洞站源入口',
              key: ValueKey(
                _lockedHint! ? 'about-egg-locked' : 'about-egg-unlocked',
              ),
              style: TextStyle(
                color: _lockedHint!
                    ? Theme.of(context).colorScheme.onSurfaceVariant
                    : Theme.of(context).colorScheme.primary,
                fontWeight: FontWeight.w700,
              ),
            ),
          ),
        ],
        const SizedBox(height: 12),
        // 项目仓库：整框可点击，跳 GitHub。
        const AboutCredit(
          label: 'repository : ',
          name: 'ai0by/zhenguojianTV',
          url: 'https://github.com/ai0by/zhenguojianTV',
        ),
        // 来源仓库：基于这两个仓库修改，一行小字、不可点。
        const AboutSourceRepos(
          text: '来源仓库：Topkill/guoapp3 · kuoluoss/zhenguojian',
        ),
      ],
    );
  }
}
