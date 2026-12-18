import 'models.dart';
import 'pinyin.dart';

enum CatalogSort {
  source('默认顺序'),
  name('名称'),
  season('自然季号'),
  date('上线日期'),
  heat('热度'),
  views('播放量');

  const CatalogSort(this.label);
  final String label;
}

class CatalogView {
  const CatalogView({
    this.sort = CatalogSort.source,
    this.release = '',
    this.allSources = false,
    this.tags = const {},
  });
  final CatalogSort sort;
  final String release;
  final bool allSources;

  /// 标签筛选（0.9.0，目前只有红果有标签数据）。
  ///
  /// 空集 = 不筛。多选是**与**语义：选中「甜宠」「逆袭」只留下两个标签都有的剧。
  /// 标签来自本地剧库缓存（`Drama.tags`），所以这是纯本地筛选，不发远程请求。
  final Set<String> tags;

  CatalogView copyWith({
    CatalogSort? sort,
    String? release,
    bool? allSources,
    Set<String>? tags,
  }) => CatalogView(
    sort: sort ?? this.sort,
    release: release ?? this.release,
    allSources: allSources ?? this.allSources,
    tags: tags ?? this.tags,
  );

  Map<String, dynamic> toJson() => {
    'sort': sort.name,
    'release': release,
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
    allSources: value['allSources'] == true,
    tags: {
      for (final tag in value['tags'] as List? ?? const [])
        if (tag is String && tag.trim().isNotEmpty) tag.trim(),
    },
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
    r'^(\d+(?:\.\d+)?)([亿万千wkmb]?)(?:\+)?(?:次播放|次观看|人看过|热度|播放|观看|次)?\+?$',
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

List<Drama> sortCatalog(Iterable<Drama> rows, CatalogView view) {
  final items = rows.where((drama) {
    if (!matchesTags(drama, view.tags)) return false;
    if (view.release.isEmpty) return true;
    final release = drama.releaseStatus == 'completed'
        ? 'finished'
        : drama.releaseStatus;
    return view.release == 'unknown'
        ? release.isEmpty || release == 'unknown'
        : release == view.release;
  }).toList();
  if (view.sort == CatalogSort.source) return items;
  final positions = {for (final entry in items.indexed) entry.$2.id: entry.$1};
  final metrics = <String, num?>{
    for (final drama in items)
      drama.id: switch (view.sort) {
        CatalogSort.heat => catalogMetric(drama.heat),
        CatalogSort.views => catalogMetric(drama.views),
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
