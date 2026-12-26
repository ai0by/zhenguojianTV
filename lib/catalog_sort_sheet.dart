import 'package:flutter/material.dart';

import 'catalog_sort.dart';

/// 「排序与筛选」行内面板（0.9.2）。
///
/// 以前是 `showModalBottomSheet` 弹出来的底部面板，拉起后还因为内容在滚动
/// 视图里、下拉手势被吃掉而拉不回去（用户反馈）。现在改成直接嵌在页面里
/// 的可折叠卡片：点标题行的「排序 / 已筛选」胶囊展开 / 收起，点选即生效，
/// 不再有遮罩和「应用」按钮，视觉上和「全部剧集」标题行连成一块。
class CatalogViewPanel extends StatelessWidget {
  const CatalogViewPanel({
    super.key,
    required this.view,
    required this.onChanged,
    required this.onClose,
    this.tagCounts = const [],
    this.scrollable = true,
    this.sorts = CatalogSort.values,
    this.releaseEnabled = true,
    this.yearEnabled = false,
    this.remoteSorts = const {},
    this.currentYear,
    this.loadedCount = 0,
  });

  /// 当前生效的排序与筛选条件。
  final CatalogView view;

  /// 条件变化时回调（点选即生效）。
  final ValueChanged<CatalogView> onChanged;

  /// 收起面板。
  final VoidCallback onClose;

  /// 当前剧库统计出的标签及出现次数（已截断）。
  final List<({String tag, int count})> tagCounts;

  /// 面板限高并可上下滚动，避免标签多时把海报挤出屏幕或内容超屏够不着。
  final bool scrollable;

  /// 当前站源真有数据的排序项（能力声明 ∩ 字段覆盖率）。
  final List<CatalogSort> sorts;

  /// 当前站源是否有完结状态数据；没有则整组隐藏。
  final bool releaseEnabled;
  final bool yearEnabled;
  final Set<CatalogSort> remoteSorts;
  final int? currentYear;

  /// 已加载条目数，面板明示本地排序作用域。
  final int loadedCount;

  bool get _filtered =>
      view.release.isNotEmpty || view.year.isNotEmpty || view.tags.isNotEmpty;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final content = Padding(
      padding: const EdgeInsets.fromLTRB(14, 10, 10, 14),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.tune_rounded, size: 18, color: scheme.primary),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  '排序与筛选',
                  style: TextStyle(
                    fontSize: 15,
                    fontWeight: FontWeight.w800,
                    letterSpacing: -.2,
                    color: scheme.onSurface,
                  ),
                ),
              ),
              if (_filtered || view.sort != CatalogSort.source)
                TextButton(
                  key: const ValueKey('catalog-view-reset'),
                  style: TextButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    minimumSize: const Size(0, 32),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  onPressed: () => onChanged(
                    CatalogView(allSources: view.allSources),
                  ),
                  child: const Text('重置', style: TextStyle(fontSize: 12.5)),
                ),
              IconButton(
                key: const ValueKey('catalog-view-close'),
                tooltip: '收起',
                visualDensity: VisualDensity.compact,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints.tightFor(width: 32, height: 32),
                onPressed: onClose,
                icon: const Icon(Icons.expand_less_rounded, size: 20),
              ),
            ],
          ),
          const SizedBox(height: 4),
          _sectionTitle(context, '排序'),
          const SizedBox(height: 8),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              for (final sort in sorts)
                _choice(
                  context,
                  key: ValueKey('catalog-sort-${sort.name}'),
                  label: sort.label,
                  selected: view.sort == sort,
                  onTap: () => onChanged(view.copyWith(sort: sort)),
                ),
            ],
          ),
          if (releaseEnabled) ...[
            const SizedBox(height: 16),
            _sectionTitle(context, '剧集状态'),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final entry in const {
                  '': '全部',
                  'ongoing': '连载中',
                  'finished': '已完结',
                  'unknown': '状态未知',
                }.entries)
                  _choice(
                    context,
                    key: ValueKey(
                      'catalog-release-${entry.key.isEmpty ? 'all' : entry.key}',
                    ),
                    label: entry.value,
                    selected: view.release == entry.key,
                    onTap: () => onChanged(view.copyWith(release: entry.key)),
                  ),
              ],
            ),
          ],
          if (yearEnabled) ...[
            const SizedBox(height: 16),
            _sectionTitle(context, '年份'),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                _choice(
                  context,
                  key: const ValueKey('catalog-year-all'),
                  label: '全部',
                  selected: view.year.isEmpty,
                  onTap: () => onChanged(view.copyWith(year: '')),
                ),
                for (final year in _years)
                  _choice(
                    context,
                    key: ValueKey('catalog-year-$year'),
                    label: year,
                    selected: view.year == year,
                    onTap: () => onChanged(view.copyWith(year: year)),
                  ),
              ],
            ),
          ],
          if (_tagChips.isNotEmpty) ...[
            const SizedBox(height: 16),
            Row(
              children: [
                _sectionTitle(context, '标签'),
                const SizedBox(width: 6),
                Text(
                  '${_tagChips.length}',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w600,
                    color: scheme.onSurfaceVariant.withValues(alpha: .7),
                  ),
                ),
                const Spacer(),
                if (view.tags.isNotEmpty)
                  TextButton(
                    key: const ValueKey('catalog-tags-clear'),
                    style: TextButton.styleFrom(
                      visualDensity: VisualDensity.compact,
                      padding: const EdgeInsets.symmetric(horizontal: 8),
                      minimumSize: const Size(0, 30),
                      tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    ),
                    onPressed: () =>
                        onChanged(view.copyWith(tags: const <String>{})),
                    child: Text(
                      '清空 (${view.tags.length})',
                      style: const TextStyle(fontSize: 12),
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 6),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final entry in _tagChips) _tagChip(context, entry),
              ],
            ),
          ],
          const SizedBox(height: 12),
          Text(
            _scopeNote,
            style: TextStyle(
              fontSize: 11.5,
              height: 1.4,
              color: scheme.onSurfaceVariant.withValues(alpha: .8),
            ),
          ),
        ],
      ),
    );

    final card = Container(
      margin: const EdgeInsets.fromLTRB(16, 0, 16, 10),
      decoration: BoxDecoration(
        color: scheme.surfaceContainerLow,
        borderRadius: BorderRadius.circular(18),
        border: Border.all(color: scheme.outlineVariant.withValues(alpha: .6)),
      ),
      clipBehavior: Clip.antiAlias,
      child: content,
    );
    if (!scrollable) return card;
    final maxHeight = (MediaQuery.sizeOf(context).height * .55).clamp(
      300.0,
      520.0,
    );
    return ConstrainedBox(
      constraints: BoxConstraints(maxHeight: maxHeight),
      child: SingleChildScrollView(
        key: const ValueKey('catalog-view-scroll'),
        child: card,
      ),
    );
  }

  List<({String tag, int count})> get _tagChips =>
      catalogTagChips(tagCounts, view.tags);

  List<String> get _years {
    final current = currentYear ?? DateTime.now().year;
    final years = [
      for (var year = current; year > current - 10; year--) '$year',
    ];
    if (view.year.isNotEmpty && !years.contains(view.year)) {
      years.insert(0, view.year);
    }
    return years;
  }

  String get _scopeNote {
    final loaded = loadedCount > 0 ? '已加载的 $loadedCount 条' : '已加载的剧集';
    if (remoteSorts.contains(view.sort)) {
      return '「${view.sort.label}」为站源排序，向站源重新拉取；其余筛选只作用于$loaded。';
    }
    if (view.sort != CatalogSort.source) {
      return '「${view.sort.label}」排序只作用于$loaded；缺少排序资料的条目排在最后。';
    }
    return '排序和筛选只作用于$loaded；缺少排序资料的条目排在最后。';
  }

  Widget _sectionTitle(BuildContext context, String text) => Text(
    text,
    style: TextStyle(
      fontSize: 12,
      fontWeight: FontWeight.w700,
      letterSpacing: .3,
      color: Theme.of(context).colorScheme.onSurfaceVariant,
    ),
  );

  Widget _choice(
    BuildContext context, {
    required Key key,
    required String label,
    required bool selected,
    required VoidCallback onTap,
  }) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      key: key,
      color: selected
          ? scheme.primary.withValues(alpha: .14)
          : scheme.surface,
      shape: StadiumBorder(
        side: BorderSide(
          color: selected
              ? scheme.primary.withValues(alpha: .5)
              : scheme.outlineVariant.withValues(alpha: .75),
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          child: Text(
            label,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
              color: selected ? scheme.primary : scheme.onSurfaceVariant,
            ),
          ),
        ),
      ),
    );
  }

  Widget _tagChip(BuildContext context, ({String tag, int count}) entry) {
    final scheme = Theme.of(context).colorScheme;
    final selected = view.tags.contains(entry.tag);
    return Material(
      key: ValueKey('catalog-tag-${entry.tag}'),
      color: selected
          ? scheme.primary.withValues(alpha: .14)
          : scheme.surface,
      shape: StadiumBorder(
        side: BorderSide(
          color: selected
              ? scheme.primary.withValues(alpha: .5)
              : scheme.outlineVariant.withValues(alpha: .75),
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: () {
          final next = {...view.tags};
          if (selected) {
            next.remove(entry.tag);
          } else {
            next.add(entry.tag);
          }
          onChanged(view.copyWith(tags: next));
        },
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                entry.tag,
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                  color: selected ? scheme.primary : scheme.onSurfaceVariant,
                ),
              ),
              if (entry.count > 0) const SizedBox(width: 4),
              if (entry.count > 0)
                Text(
                  '${entry.count}',
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w600,
                    color: selected
                        ? scheme.primary.withValues(alpha: .8)
                        : scheme.onSurfaceVariant.withValues(alpha: .6),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}
