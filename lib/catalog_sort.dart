import 'models.dart';
import 'pinyin.dart';

enum CatalogSort {
  source('默认顺序'),
  name('名称'),
  season('自然季号'),
  date('上线日期'),
  heat('热度'),
  views('播放量'),
  score('评分');

  const CatalogSort(this.label);
  final String label;
}

class CatalogView {
  const CatalogView({
    this.sort = CatalogSort.source,
    this.release = '',
    this.year = '',
    this.allSources = false,
    this.tags = const {},
  });
  final CatalogSort sort;
  final String release;
  final String year;
  final bool allSources;

  /// 标签筛选（0.9.0，目前只有红果有标签数据）。
  ///
  /// 空集 = 不筛。多选是**与**语义：选中「甜宠」「逆袭」只留下两个标签都有的剧。
  /// 标签来自本地剧库缓存（`Drama.tags`），所以这是纯本地筛选，不发远程请求。
  final Set<String> tags;

  CatalogView copyWith({
    CatalogSort? sort,
    String? release,
    String? year,
    bool? allSources,
    Set<String>? tags,
  }) => CatalogView(
    sort: sort ?? this.sort,
    release: release ?? this.release,
    year: year ?? this.year,
    allSources: allSources ?? this.allSources,
    tags: tags ?? this.tags,
  );

  Map<String, dynamic> toJson() => {
    'sort': sort.name,
    'release': release,
    'year': year,
    'allSources': allSources,
    'tags': tags.toList()..sort(),
  };

  factory CatalogView.fromJson(Map<String, dynamic> value) => CatalogView(
    sort:
        CatalogSort.values
            .where((sort) => sort.name == value['sort'])
            .firstOrNull ??
        CatalogSort.source,
    release: {'', 'finished', 'ongoing', 'unknown'}.contains(value['release'])
        ? value['release'] as String
        : '',
    year: value['year'] is String &&
            RegExp(r'^\d{4}$').hasMatch(value['year'] as String)
        ? value['year'] as String
        : '',
    allSources: value['allSources'] == true,
    tags: {
      for (final tag in value['tags'] as List? ?? const [])
        if (tag is String && tag.trim().isNotEmpty) tag.trim(),
    },
  );
}

class FilterQuery {
  const FilterQuery({
    this.category = '',
    this.time = '',
    this.year = '',
    this.isend,
    this.sort = CatalogSort.source,
    this.query = '',
    this.tags = const {},
  });

  final String category;
  final String time;
  final String year;
  final bool? isend;
  final CatalogSort sort;
  final String query;
  final Set<String> tags;

  String get compositeCategory => composeFilterCategory(
    category: category,
    time: time,
    year: year,
    isend: isend,
  );

  String get signature => [
    category,
    time,
    year,
    isend?.toString() ?? '',
    sort.name,
    query,
    (tags.toList()..sort()).join(','),
  ].join('|');

  FilterQuery copyWith({
    String? category,
    String? time,
    String? year,
    Object? isend = _unset,
    CatalogSort? sort,
    String? query,
    Set<String>? tags,
  }) => FilterQuery(
    category: category ?? this.category,
    time: time ?? this.time,
    year: year ?? this.year,
    isend: identical(isend, _unset) ? this.isend : isend as bool?,
    sort: sort ?? this.sort,
    query: query ?? this.query,
    tags: tags ?? this.tags,
  );

  static const _unset = Object();
}

String composeFilterCategory({
  String category = '',
  String time = '',
  String year = '',
  bool? isend,
}) => [
  if (category.isNotEmpty) category,
  if (time.isNotEmpty) time,
  if (year.isNotEmpty) 'y:$year',
  if (isend != null) 'e:${isend ? 1 : 0}',
].join('+');

FilterQuery parseFilterCategory(
  String value, {
  CatalogSort sort = CatalogSort.source,
  String query = '',
  Set<String> tags = const {},
}) {
  final parts = value.split('+');
  var time = '';
  var year = '';
  bool? isend;
  var end = parts.length;
  while (end > 0) {
    final segment = parts[end - 1];
    if (RegExp(r'^[hs]:\d+$').hasMatch(segment) && time.isEmpty) {
      time = segment;
    } else if (RegExp(r'^y:\d{4}$').hasMatch(segment) && year.isEmpty) {
      year = segment.substring(2);
    } else if ((segment == 'e:1' || segment == 'e:0') && isend == null) {
      isend = segment == 'e:1';
    } else {
      break;
    }
    end--;
  }
  return FilterQuery(
    category: parts.take(end).join('+'),
    time: time,
    year: year,
    isend: isend,
    sort: sort,
    query: query,
    tags: tags,
  );
}

String composeNativeCategory(String rawCategory, FilterQuery filter) {
  final raw = parseFilterCategory(rawCategory);
  return composeFilterCategory(
    category: raw.category,
    time: filter.time.isNotEmpty ? filter.time : raw.time,
    year: filter.year.isNotEmpty ? filter.year : raw.year,
    isend: filter.isend ?? raw.isend,
  );
}

String normalizedSearchText(String text) {
  final value = String.fromCharCodes(
    text.runes.map(
      (rune) => rune >= 0xff01 && rune <= 0xff5e ? rune - 0xfee0 : rune,
    ),
  );
  return value.toLowerCase().replaceAll(
    RegExp(r'[\s\u3000，。！？、：；·「」『』（）【】《》“”‘’.,!?:;\-_/()\[\]{}]+'),
    '',
  );
}

bool matchesDramaQuery(Drama drama, String query) {
  final fields = normalizedSearchText(
    '${drama.title} ${drama.description} ${drama.tags.join(' ')}',
  );
  final terms = query
      .trim()
      .split(RegExp(r'\s+'))
      .map(normalizedSearchText)
      .where((word) => word.isNotEmpty);
  return terms.every(
    (term) =>
        fields.contains(term) ||
        // 拼音/首字母兜底（0.8.4）。
        //
        // 电视上没有输入法时用户只能用遥控器敲字母，敲 `hjdnz` 应当能搜到
        // 「黄金大逆转」。这里只对**标题**做拼音：描述和标签太长，
        // 命中噪音大且没有实际意义。
        //
        // 非纯字母关键词（中文、数字、混合）在 `matchesPinyin`
        // 内部直接返回 false，所以原有搜索行为完全不变。
        matchesPinyin(drama.title, term),
  );
}

double? catalogMetric(String text) {
  final cleaned = text.toLowerCase().replaceAll(RegExp(r'[,，\s]'), '');
  final match = RegExp(
    r'^(\d+(?:\.\d+)?)([亿万千wkmb]?)(?:\+)?(?:次播放|次观看|人看过|热度|播放|观看|次|分)?\+?$',
  ).firstMatch(cleaned);
  if (match == null) return null;
  final number = double.tryParse(match[1]!);
  if (number == null || !number.isFinite) return null;
  return number *
      switch (match[2]) {
        '亿' => 100000000,
        '万' || 'w' => 10000,
        '千' || 'k' => 1000,
        'm' => 1000000,
        'b' => 1000000000,
        _ => 1,
      };
}

int _seasonNumber(String label) {
  final numeric = int.tryParse(label);
  if (numeric != null) return numeric;
  const digits = {
    '零': 0,
    '〇': 0,
    '一': 1,
    '二': 2,
    '两': 2,
    '兩': 2,
    '三': 3,
    '四': 4,
    '五': 5,
    '六': 6,
    '七': 7,
    '八': 8,
    '九': 9,
  };
  var number = 0;
  var digit = 0;
  for (final rune in label.runes) {
    final character = String.fromCharCode(rune);
    if (digits.containsKey(character)) {
      digit = digit * 10 + digits[character]!;
    } else {
      final multiplier = character == '百' ? 100 : 10;
      number += (digit == 0 ? 1 : digit) * multiplier;
      digit = 0;
    }
  }
  return number + digit;
}

String _naturalTitle(String title) =>
    normalizedSearchText(title).replaceAllMapped(
      RegExp(r'第([0-9零〇一二两兩三四五六七八九十百]+)([季部])'),
      (match) => '第${_seasonNumber(match[1]!)}${match[2]}',
    );

int naturalTitleCompare(String left, String right) {
  final pattern = RegExp(r'\d+|\D+');
  final a = pattern
      .allMatches(_naturalTitle(left))
      .map((match) => match[0]!)
      .toList();
  final b = pattern
      .allMatches(_naturalTitle(right))
      .map((match) => match[0]!)
      .toList();
  for (var index = 0; index < a.length && index < b.length; index++) {
    final numberA = int.tryParse(a[index]);
    final numberB = int.tryParse(b[index]);
    final comparison = numberA != null && numberB != null
        ? numberA.compareTo(numberB)
        : a[index].compareTo(b[index]);
    if (comparison != 0) return comparison;
  }
  return a.length.compareTo(b.length);
}

int _descending(num? a, num? b) => a == null
    ? (b == null ? 0 : 1)
    : b == null
    ? -1
    : b.compareTo(a);

/// 一部剧是否命中选中的标签（0.9.0）。
///
/// **与**语义：每选中一个标签，这部剧都得带着它。比较用 [normalizedSearchText]，
/// 免得「甜 宠」和「甜宠」被当成两个标签。
bool matchesTags(Drama drama, Set<String> tags) {
  if (tags.isEmpty) return true;
  final own = {for (final tag in drama.tags) normalizedSearchText(tag)};
  for (final tag in tags) {
    if (!own.contains(normalizedSearchText(tag))) return false;
  }
  return true;
}

/// 标签筛选面板里不该出现的「伪标签」（0.9.2）。
///
/// 黄剧等站源会把地区 / 年份 / 评分也塞进 `Drama.tags`（详情页展示用），
/// 但把「2024年」「评分 8.5」做成筛选标签毫无意义，还会把真正的题材标签
/// 挤出前 36 个。统计标签时跳过它们。
bool _tagNoise(String tag) =>
    tag.startsWith('评分') || RegExp(r'^\d{4}年$').hasMatch(tag);

/// 从一批剧集里统计标签，按出现次数从多到少排（0.9.0）。
///
/// 只留出现过的标签：红果的标签是运营随手加的，长尾里有大量只挂一部剧的
/// 冷门词，全塞进筛选条会把面板撑爆。
List<({String tag, int count})> catalogTagCounts(Iterable<Drama> rows) {
  final counts = <String, int>{};
  final display = <String, String>{};
  for (final drama in rows) {
    for (final tag in drama.tags) {
      final trimmed = tag.trim();
      if (trimmed.isEmpty || _tagNoise(trimmed)) continue;
      final key = normalizedSearchText(trimmed);
      if (key.isEmpty) continue;
      display.putIfAbsent(key, () => trimmed);
      counts[key] = (counts[key] ?? 0) + 1;
    }
  }
  final entries = [
    for (final entry in counts.entries)
      (tag: display[entry.key]!, count: entry.value),
  ];
  entries.sort((a, b) {
    final byCount = b.count.compareTo(a.count);
    return byCount != 0 ? byCount : a.tag.compareTo(b.tag);
  });
  return entries;
}

List<({String tag, int count})> catalogTagChips(
  List<({String tag, int count})> tagCounts,
  Set<String> selected,
) {
  final counts = {for (final entry in tagCounts) entry.tag: entry.count};
  final pinned = selected.toList()..sort();
  return [
    for (final tag in pinned) (tag: tag, count: counts[tag] ?? 0),
    for (final entry in tagCounts)
      if (!selected.contains(entry.tag)) entry,
  ];
}

String normalizedReleaseStatus(Drama drama) => switch (drama.releaseStatus) {
  'completed' || '完结' || '已完结' => 'finished',
  '连载' || '连载中' => 'ongoing',
  _ => drama.releaseStatus,
};

List<Drama> sortCatalog(
  Iterable<Drama> rows,
  CatalogView view, {
  bool remoteSorted = false,
  bool remoteRelease = false,
}) {
  final items = rows.where((drama) {
    if (!matchesTags(drama, view.tags)) return false;
    if (view.release.isEmpty) return true;
    if (remoteRelease &&
        (view.release == 'finished' || view.release == 'ongoing')) {
      return true;
    }
    final release = normalizedReleaseStatus(drama);
    return view.release == 'unknown'
        ? release.isEmpty || release == 'unknown'
        : release == view.release;
  }).toList();
  if (remoteSorted || view.sort == CatalogSort.source) return items;
  final positions = {for (final entry in items.indexed) entry.$2.id: entry.$1};
  final metrics = <String, num?>{
    for (final drama in items)
      drama.id: switch (view.sort) {
        CatalogSort.heat => catalogMetric(drama.heat),
        CatalogSort.views => catalogMetric(drama.views),
        CatalogSort.score => catalogMetric(drama.score),
        CatalogSort.date => DateTime.tryParse(
          drama.onlineDate,
        )?.millisecondsSinceEpoch,
        _ => null,
      },
  };
  items.sort((a, b) {
    final comparison = switch (view.sort) {
      CatalogSort.source => 0,
      CatalogSort.name => normalizedSearchText(
        a.title,
      ).compareTo(normalizedSearchText(b.title)),
      CatalogSort.season => naturalTitleCompare(a.title, b.title),
      _ => _descending(metrics[a.id], metrics[b.id]),
    };
    return comparison != 0
        ? comparison
        : positions[a.id]!.compareTo(positions[b.id]!);
  });
  return items;
}


/// 「排序与筛选」按站源实际数据声明能力。
///
/// 分类条一直是按源声明的，面板以前却是全源固定一套：完结筛选对
/// 单集视频源筛出来必然为空，热度对 MacCMS 源是评分冒充。这里按
/// 审计实测的字段填充情况声明每个源真有数据的维度；多选聚合取
/// 交集（任一源没有该维度，整组不显示，免得筛掉那个源的全部条目）。
class CatalogCapabilities {
  const CatalogCapabilities({
    required this.sorts,
    required this.release,
    required this.tags,
    this.year = false,
    this.isend = false,
    this.remoteSorts = const {},
    this.category = true,
    this.time = false,
    this.season = false,
  });

  final Set<CatalogSort> sorts;
  final bool release;
  final bool tags;
  final bool year;
  final bool isend;
  final Set<CatalogSort> remoteSorts;

  /// 分类维度：黄豆无分类菜单，其余源由实际分类菜单决定是否生成组
  /// （单分类源不生成）。多选时分类同名合并，见面板生成。
  final bool category;

  /// 时间档（MacCMS `h:`）：实测真过滤的源才声明；多选要求全源支持。
  final bool time;

  /// 季度档（Giri `s:`）：只有 Giri 单源有，多选不生成。
  final bool season;
}

const _timeSources = {
  'senlin',
  'zy155',
  'naixx',
  'changzhang',
  'heitao',
  'modu',
  'modu-r18',
  'taohua',
  '91md',
  'shayu',
};

const _releaseSources = {
  'hongguo',
  'huangdou',
  'huangju',
  '51duanju',
  'ezdmw',
  'changzhang',
  'heitao',
  'modu',
  'modu-r18',
  'giri',
  'huaguo',
  'wangguo',
  'faguo',
  'wuguo',
  'huangguo-video',
  'cloudfront',
  'mxdm',
  'jcydm',
};

const _tagSources = {
  'hongguo',
  'yeguo',
  'huangguoai',
  'cloudfront',
  '51duanju',
  'huangju',
};

const _yearSources = {
  'senlin',
  'zy155',
  'naixx',
  'changzhang',
  'modu',
  'modu-r18',
  'taohua',
};

const _isendSources = {'changzhang', 'modu', 'modu-r18', 'taohua'};

Set<CatalogSort> _declaredSorts(String id) => switch (id) {
  'changzhang' => {CatalogSort.date},
  'modu' || 'modu-r18' => {CatalogSort.date, CatalogSort.views},
  'senlin' || 'zy155' || 'naixx' || 'heitao' || 'taohua' => {
    CatalogSort.date,
    CatalogSort.views,
    CatalogSort.score,
  },
  // 91麻豆 hits 为站方口径真值、score 合成不声明；
  // 鲨鱼 hits/score 均随机假值，只声明日期（2026-12-26 实测）。
  '91md' => {CatalogSort.date, CatalogSort.views},
  'shayu' => {CatalogSort.date},
  'giri' => {
    CatalogSort.date,
    CatalogSort.views,
    CatalogSort.score,
    CatalogSort.heat,
  },
  'hongguo' => {
    CatalogSort.date,
    CatalogSort.heat,
    CatalogSort.views,
    CatalogSort.score,
  },
  'huangdou' || 'cloudfront' => {
    CatalogSort.date,
    CatalogSort.heat,
    CatalogSort.views,
  },
  'huangju' => {CatalogSort.date, CatalogSort.heat, CatalogSort.score},
  'yeguo' => {CatalogSort.date, CatalogSort.heat},
  'jinguo' => {CatalogSort.heat},
  '91dj' || 'relang' => {CatalogSort.heat, CatalogSort.date},
  '2048ai' => {CatalogSort.date, CatalogSort.heat, CatalogSort.views},
  'huangguoai' => {CatalogSort.date, CatalogSort.views, CatalogSort.score},
  'xigua' => {CatalogSort.date, CatalogSort.heat, CatalogSort.views, CatalogSort.score},
  _ => const {},
};

Set<CatalogSort> _declaredRemoteSorts(String id) => switch (id) {
  'hongguo' => {CatalogSort.heat, CatalogSort.views, CatalogSort.date},
  'huangju' => {CatalogSort.heat, CatalogSort.date},
  '2048ai' => {CatalogSort.views, CatalogSort.heat},
  'yeguo' => {CatalogSort.heat, CatalogSort.date},
  '91dj' || 'relang' => {CatalogSort.heat, CatalogSort.date},
  'huangguoai' => {CatalogSort.date},
  'xigua' => {CatalogSort.date, CatalogSort.score},
  'huangdou' => {CatalogSort.heat, CatalogSort.date},
  'giri' => {
    CatalogSort.views,
    CatalogSort.score,
    CatalogSort.heat,
    CatalogSort.date,
  },
  _ => const {},
};

CatalogCapabilities catalogCapabilitiesFor(Iterable<String> sourceIds) {
  final ids = sourceIds.toSet();
  if (ids.isEmpty) {
    return const CatalogCapabilities(sorts: {}, release: false, tags: false);
  }
  var sorts = _declaredSorts(ids.first);
  var remoteSorts = _declaredRemoteSorts(ids.first);
  for (final id in ids.skip(1)) {
    sorts = sorts.intersection(_declaredSorts(id));
    remoteSorts = remoteSorts.intersection(_declaredRemoteSorts(id));
  }
  return CatalogCapabilities(
    sorts: sorts,
    release: ids.every(_releaseSources.contains),
    tags: ids.length == 1 && _tagSources.contains(ids.first),
    year: ids.every(_yearSources.contains),
    isend: ids.every(_isendSources.contains),
    remoteSorts: remoteSorts.intersection(sorts),
    category: !(ids.length == 1 && ids.first == 'huangdou'),
    time: ids.every(_timeSources.contains),
    season: ids.length == 1 && ids.first == 'giri',
  );
}

bool isRemoteCatalogSort(CatalogCapabilities capabilities, CatalogSort sort) =>
    sort != CatalogSort.source && capabilities.remoteSorts.contains(sort);

String remoteCatalogSortParam(
  CatalogCapabilities capabilities,
  CatalogSort sort,
) => isRemoteCatalogSort(capabilities, sort) ? sort.name : '';

bool _sortCoverageOk(CatalogSort sort, List<Drama> rows) {
  if (rows.length < 10) return true;
  var filled = 0;
  for (final drama in rows) {
    final value = switch (sort) {
      CatalogSort.date =>
        DateTime.tryParse(drama.onlineDate) == null ? null : 1,
      CatalogSort.heat => catalogMetric(drama.heat),
      CatalogSort.views => catalogMetric(drama.views),
      CatalogSort.score => catalogMetric(drama.score),
      _ => null,
    };
    if (value != null && value > 0) filled++;
  }
  return filled >= 3 && filled * 5 >= rows.length;
}

List<CatalogSort> availableCatalogSorts(
  CatalogCapabilities capabilities,
  List<Drama> rows,
) => [
  CatalogSort.source,
  CatalogSort.name,
  CatalogSort.season,
  for (final sort in CatalogSort.values)
    if (capabilities.sorts.contains(sort) &&
        (capabilities.remoteSorts.contains(sort) ||
            _sortCoverageOk(sort, rows)))
      sort,
];

bool catalogReleaseCoverageOk(List<Drama> rows) {
  if (rows.length < 10) return true;
  var filled = 0;
  for (final drama in rows) {
    final release = normalizedReleaseStatus(drama);
    if (release == 'finished' || release == 'ongoing') filled++;
  }
  return filled >= 3 && filled * 5 >= rows.length;
}

bool catalogReleaseEnabled(
  CatalogCapabilities capabilities,
  List<Drama> rows,
) =>
    (capabilities.release || capabilities.isend) &&
    (capabilities.isend || catalogReleaseCoverageOk(rows));

CatalogView effectiveCatalogView(
  CatalogView view,
  CatalogCapabilities capabilities,
  List<Drama> rows,
) {
  final sorts = availableCatalogSorts(capabilities, rows);
  return view.copyWith(
    sort: sorts.contains(view.sort) ? view.sort : CatalogSort.source,
    release: catalogReleaseEnabled(capabilities, rows) ? view.release : '',
    year: capabilities.year ? view.year : '',
    tags: capabilities.tags ? view.tags : const <String>{},
  );
}

/// 多维筛选的维度标识（0.9.4-rc.3 完整版）。
///
/// 面板按站源生成维度组，顺序固定：分类 → 时间/季度 → 年份 →
/// 剧集状态 → 标签 → 排序。分类/时间/季度以前只在分类条上，
/// 与面板是两套入口两套状态，用户在「筛选」里找不到分类。
enum FilterDimensionId { category, time, season, year, release, tags, sort }

class FilterOption {
  const FilterOption(this.value, this.label, {this.count = 0});
  final String value;
  final String label;
  final int count;
}

/// 一个筛选维度组：选项、已选、单选/多选、口径标注。
///
/// [modeLabel] 明示这一维是向站源远程拉取（「站源」）还是只作用于
/// 已加载条目（「已加载」），多选聚合时分类只覆盖部分源标「部分站源」。
class FilterDimension {
  const FilterDimension({
    required this.id,
    required this.title,
    required this.modeLabel,
    required this.options,
    required this.selected,
    this.multi = false,
    this.searchable = false,
  });

  final FilterDimensionId id;
  final String title;
  final String modeLabel;
  final List<FilterOption> options;
  final Set<String> selected;
  final bool multi;

  /// 选项很多（黄剧 442 类）时组内带搜索框。
  final bool searchable;

  bool get active => selected.any((value) => value.isNotEmpty);
}

/// 分类条与筛选面板共用的同一份筛选状态（0.9.4-rc.3 状态归一）。
///
/// 持久化仍只存面板侧维度（排序/状态/年份/标签，见 [CatalogView]），
/// 分类/时间/季度按站源组存内存，避免冷启动带着旧分类进源；
/// 但读写都经这一份状态，改任一入口另一入口即时反映。
/// Giri 年份与 MacCMS 年份合并为同一个 [year] 字段。
class FilterState {
  const FilterState({
    this.category = '',
    this.categoryLabel = '',
    this.time = '',
    this.timeLabel = '',
    this.season = '',
    this.seasonLabel = '',
    this.year = '',
    this.release = '',
    this.sort = CatalogSort.source,
    this.tags = const {},
    this.allSources = false,
  });

  final String category;
  final String categoryLabel;
  final String time;
  final String timeLabel;
  final String season;
  final String seasonLabel;
  final String year;
  final String release;
  final CatalogSort sort;
  final Set<String> tags;
  final bool allSources;

  CatalogView toCatalogView() => CatalogView(
    sort: sort,
    release: release,
    year: year,
    allSources: allSources,
    tags: tags,
  );

  /// 活跃维度数（标签算一维，排序非默认算一维），筛选胶囊计数用。
  int get activeCount =>
      (category.isNotEmpty ? 1 : 0) +
      (time.isNotEmpty ? 1 : 0) +
      (season.isNotEmpty ? 1 : 0) +
      (year.isNotEmpty ? 1 : 0) +
      (release.isNotEmpty ? 1 : 0) +
      (tags.isNotEmpty ? 1 : 0) +
      (sort != CatalogSort.source ? 1 : 0);

  /// 不含排序的活跃筛选维度数（空态文案/清除判断用）。
  int get activeFilterCount => activeCount - (sort != CatalogSort.source ? 1 : 0);

  FilterState cleared() => FilterState(allSources: allSources);

  FilterState clearDimension(FilterDimensionId id, [String value = '']) =>
      switch (id) {
        FilterDimensionId.category => copyWith(category: '', categoryLabel: ''),
        FilterDimensionId.time => copyWith(time: '', timeLabel: ''),
        FilterDimensionId.season => copyWith(season: '', seasonLabel: ''),
        FilterDimensionId.year => copyWith(year: ''),
        FilterDimensionId.release => copyWith(release: ''),
        FilterDimensionId.tags => copyWith(
          tags: value.isEmpty ? const <String>{} : ({...tags}..remove(value)),
        ),
        FilterDimensionId.sort => copyWith(sort: CatalogSort.source),
      };

  FilterState copyWith({
    String? category,
    String? categoryLabel,
    String? time,
    String? timeLabel,
    String? season,
    String? seasonLabel,
    String? year,
    String? release,
    CatalogSort? sort,
    Set<String>? tags,
    bool? allSources,
  }) => FilterState(
    category: category ?? this.category,
    categoryLabel: categoryLabel ?? this.categoryLabel,
    time: time ?? this.time,
    timeLabel: timeLabel ?? this.timeLabel,
    season: season ?? this.season,
    seasonLabel: seasonLabel ?? this.seasonLabel,
    year: year ?? this.year,
    release: release ?? this.release,
    sort: sort ?? this.sort,
    tags: tags ?? this.tags,
    allSources: allSources ?? this.allSources,
  );
}

/// 按站源实际能力生成筛选维度组（0.9.4-rc.3）。
///
/// 没数据的维度不生成：无分类源/单分类源无分类组、单集源无状态组、
/// 时间组要求全源支持同一 `h` 段（调用方已按段校验过滤选项）。
/// [categoryOptions] 等选项由调用方从分类菜单分类后传入，
/// 值即分类条 chip 的 id，面板点选与分类条走同一路径。
List<FilterDimension> buildFilterDimensions({
  required FilterState state,
  required CatalogCapabilities capabilities,
  List<FilterOption> categoryOptions = const [],
  String categoryMode = '站源',
  List<FilterOption> timeOptions = const [],
  List<FilterOption> seasonOptions = const [],
  List<FilterOption> yearOptions = const [],
  bool releaseEnabled = false,
  String releaseMode = '已加载',
  List<({String tag, int count})> tagCounts = const [],
  List<CatalogSort> sorts = const [],
  Set<CatalogSort> remoteSorts = const {},
}) {
  FilterOption allOption(String label) => FilterOption('', label);
  return [
    if (capabilities.category && categoryOptions.length > 1)
      FilterDimension(
        id: FilterDimensionId.category,
        title: '分类',
        modeLabel: categoryMode,
        options: [allOption('全部'), ...categoryOptions],
        selected: {state.category},
        searchable: categoryOptions.length > 24,
      ),
    if (capabilities.time && timeOptions.isNotEmpty)
      FilterDimension(
        id: FilterDimensionId.time,
        title: '时间',
        modeLabel: '站源',
        options: [allOption('全部'), ...timeOptions],
        selected: {state.time},
      ),
    if (capabilities.season && seasonOptions.isNotEmpty)
      FilterDimension(
        id: FilterDimensionId.season,
        title: '季度',
        modeLabel: '站源',
        options: [allOption('全部'), ...seasonOptions],
        selected: {state.season},
      ),
    if (yearOptions.isNotEmpty)
      FilterDimension(
        id: FilterDimensionId.year,
        title: '年份',
        modeLabel: '站源',
        options: [allOption('全部'), ...yearOptions],
        selected: {state.year},
      ),
    if (releaseEnabled)
      FilterDimension(
        id: FilterDimensionId.release,
        title: '剧集状态',
        modeLabel: releaseMode,
        options: const [
          FilterOption('', '全部'),
          FilterOption('ongoing', '连载中'),
          FilterOption('finished', '已完结'),
          FilterOption('unknown', '状态未知'),
        ],
        selected: {state.release},
      ),
    if (capabilities.tags && (tagCounts.isNotEmpty || state.tags.isNotEmpty))
      FilterDimension(
        id: FilterDimensionId.tags,
        title: '标签',
        modeLabel: '已加载',
        options: [
          for (final entry in catalogTagChips(tagCounts, state.tags))
            FilterOption(entry.tag, entry.tag, count: entry.count),
        ],
        selected: state.tags,
        multi: true,
      ),
    if (sorts.isNotEmpty)
      FilterDimension(
        id: FilterDimensionId.sort,
        title: '排序',
        modeLabel: remoteSorts.contains(state.sort) ? '站源' : '已加载',
        options: [
          for (final sort in sorts) FilterOption(sort.name, sort.label),
        ],
        selected: {state.sort.name},
      ),
  ];
}
