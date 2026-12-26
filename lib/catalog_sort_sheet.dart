import 'package:flutter/material.dart';

import 'catalog_sort.dart';

/// 「排序与筛选」行内面板（0.9.2 行内卡片，0.9.4-rc.3 多维度化）。
///
/// 按站源生成维度组：分类 → 时间/季度 → 年份 → 剧集状态 → 标签 →
/// 排序，没数据的维度不生成。顶部已选汇总 chip 可逐个清除，
/// 一键清除清全部维度（保留搜索词）。分类/时间/季度与分类条共用
/// 同一份状态，面板点选即时反映到分类条。
class CatalogViewPanel extends StatefulWidget {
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
    this.dimensions,
    this.onDimensionChanged,
    this.onClearAll,
  });

  /// 当前生效的排序与筛选条件（面板侧维度）。
  final CatalogView view;

  /// 面板侧条件变化时回调（点选即生效）。
  final ValueChanged<CatalogView> onChanged;

  /// 收起面板。
  final VoidCallback onClose;

  final List<({String tag, int count})> tagCounts;
  final bool scrollable;
  final List<CatalogSort> sorts;
  final bool releaseEnabled;
  final bool yearEnabled;
  final Set<CatalogSort> remoteSorts;
  final int? currentYear;
  final int loadedCount;

  /// 按站源生成的完整维度组；为空时按旧参数只生成面板侧维度。
  final List<FilterDimension>? dimensions;

  /// 维度点选回调（分类/时间/季度/年份等与分类条同状态的维度）。
  final void Function(FilterDimensionId id, String value)?
  onDimensionChanged;

  /// 一键清除全部维度（含分类/时间/季度）；为空时只重置面板侧。
  final VoidCallback? onClearAll;

  @override
  State<CatalogViewPanel> createState() => _CatalogViewPanelState();
}

class _CatalogViewPanelState extends State<CatalogViewPanel> {
  final _queries = <FilterDimensionId, String>{};
  final _expanded = <FilterDimensionId>{};

  List<FilterDimension> get _dimensions =>
      widget.dimensions ??
      buildFilterDimensions(
        state: FilterState(
          year: widget.view.year,
          release: widget.view.release,
          sort: widget.view.sort,
          tags: widget.view.tags,
          allSources: widget.view.allSources,
        ),
        capabilities: CatalogCapabilities(
          sorts: widget.sorts.toSet(),
          release: widget.releaseEnabled,
          tags: widget.tagCounts.isNotEmpty || widget.view.tags.isNotEmpty,
          year: widget.yearEnabled,
          remoteSorts: widget.remoteSorts,
          category: false,
        ),
        yearOptions: widget.yearEnabled
            ? [for (final year in _years) FilterOption(year, year)]
            : const [],
        releaseEnabled: widget.releaseEnabled,
        tagCounts: widget.tagCounts,
        sorts: widget.sorts,
        remoteSorts: widget.remoteSorts,
      );

  List<String> get _years {
    final current = widget.currentYear ?? DateTime.now().year;
    final years = [
      for (var year = current; year > current - 10; year--) '$year',
    ];
    if (widget.view.year.isNotEmpty && !years.contains(widget.view.year)) {
      years.insert(0, widget.view.year);
    }
    return years;
  }

  bool get _anyActive => _dimensions.any(
    (dimension) => dimension.id == FilterDimensionId.sort
        ? dimension.selected.any((value) => value != CatalogSort.source.name)
        : dimension.active,
  );

  void _pick(FilterDimension dimension, FilterOption option) {
    final onDimension = widget.onDimensionChanged;
    if (onDimension != null) {
      onDimension(dimension.id, option.value);
      return;
    }
    final view = widget.view;
    widget.onChanged(switch (dimension.id) {
      FilterDimensionId.sort => view.copyWith(
        sort: CatalogSort.values
            .where((sort) => sort.name == option.value)
            .firstOrNull,
      ),
      FilterDimensionId.release => view.copyWith(release: option.value),
      FilterDimensionId.year => view.copyWith(year: option.value),
      FilterDimensionId.tags => view.copyWith(
        tags: dimension.selected.contains(option.value)
            ? ({...view.tags}..remove(option.value))
            : {...view.tags, option.value},
      ),
      _ => view,
    });
  }

  void _clearDimension(FilterDimension dimension, String value) {
    final onDimension = widget.onDimensionChanged;
    if (onDimension != null) {
      // 标签逐个清传标签值，其余维度传空值清整维；排序清回默认顺序。
      onDimension(
        dimension.id,
        dimension.id == FilterDimensionId.tags
            ? value
            : dimension.id == FilterDimensionId.sort
            ? CatalogSort.source.name
            : '',
      );
      return;
    }
    final view = widget.view;
    widget.onChanged(switch (dimension.id) {
      FilterDimensionId.sort => view.copyWith(sort: CatalogSort.source),
      FilterDimensionId.release => view.copyWith(release: ''),
      FilterDimensionId.year => view.copyWith(year: ''),
      FilterDimensionId.tags => view.copyWith(
        tags: value.isEmpty
            ? const <String>{}
            : ({...view.tags}..remove(value)),
      ),
      _ => view,
    });
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final dimensions = _dimensions;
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
              if (_anyActive)
                TextButton(
                  key: const ValueKey('catalog-view-reset'),
                  style: TextButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    minimumSize: const Size(0, 32),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  onPressed: () {
                    if (widget.onClearAll != null) {
                      widget.onClearAll!.call();
                    } else {
                      widget.onChanged(
                        CatalogView(allSources: widget.view.allSources),
                      );
                    }
                  },
                  child: const Text('一键清除', style: TextStyle(fontSize: 12.5)),
                ),
              IconButton(
                key: const ValueKey('catalog-view-close'),
                tooltip: '收起',
                visualDensity: VisualDensity.compact,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints.tightFor(width: 32, height: 32),
                onPressed: widget.onClose,
                icon: const Icon(Icons.expand_less_rounded, size: 20),
              ),
            ],
          ),
          if (_summaryChips(dimensions).isNotEmpty) ...[
            const SizedBox(height: 6),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: _summaryChips(dimensions),
            ),
          ],
          for (final dimension in dimensions) ...[
            const SizedBox(height: 16),
            _dimensionSection(context, dimension),
          ],
          const SizedBox(height: 12),
          Text(
            _scopeNote(dimensions),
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
    if (!widget.scrollable) return card;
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

  List<Widget> _summaryChips(List<FilterDimension> dimensions) {
    final scheme = Theme.of(context).colorScheme;
    final chips = <Widget>[];
    for (final dimension in dimensions) {
      for (final value in dimension.selected) {
        if (value.isEmpty) continue;
        if (dimension.id == FilterDimensionId.sort &&
            value == CatalogSort.source.name) {
          continue;
        }
        final option = dimension.options
            .where((entry) => entry.value == value)
            .firstOrNull;
        final label = option?.label ?? value;
        chips.add(
          Material(
            key: ValueKey('filter-summary-${dimension.id.name}-$value'),
            color: scheme.primary.withValues(alpha: .14),
            shape: StadiumBorder(
              side: BorderSide(color: scheme.primary.withValues(alpha: .5)),
            ),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              onTap: () => _clearDimension(dimension, value),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 5, 6, 5),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(
                      label,
                      style: TextStyle(
                        fontSize: 12,
                        fontWeight: FontWeight.w700,
                        color: scheme.primary,
                      ),
                    ),
                    const SizedBox(width: 2),
                    Icon(Icons.close_rounded, size: 13, color: scheme.primary),
                  ],
                ),
              ),
            ),
          ),
        );
      }
    }
    return chips;
  }

  Widget _dimensionSection(BuildContext context, FilterDimension dimension) {
    final scheme = Theme.of(context).colorScheme;
    final query = (_queries[dimension.id] ?? '').trim().toLowerCase();
    var options = dimension.options;
    if (query.isNotEmpty) {
      options = [
        for (final option in options)
          if (option.value.isEmpty ||
              option.label.toLowerCase().contains(query))
            option,
      ];
    }
    final expanded = _expanded.contains(dimension.id) || query.isNotEmpty;
    final pinned = [
      for (final option in options)
        if (dimension.selected.contains(option.value) &&
            option.value.isNotEmpty)
          option,
    ];
    final rest = [
      for (final option in options)
        if (!pinned.contains(option)) option,
    ];
    final visible = expanded
        ? [...pinned, ...rest]
        : [...pinned, ...rest.take(12)];
    final hiddenCount = options.length - visible.length;
    return Column(
      key: ValueKey('catalog-dimension-${dimension.id.name}'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Text(
              dimension.title,
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w700,
                letterSpacing: .3,
                color: scheme.onSurfaceVariant,
              ),
            ),
            const SizedBox(width: 6),
            Text(
              dimension.modeLabel,
              style: TextStyle(
                fontSize: 10.5,
                fontWeight: FontWeight.w600,
                color: scheme.onSurfaceVariant.withValues(alpha: .65),
              ),
            ),
            if (dimension.id == FilterDimensionId.tags) ...[
              const SizedBox(width: 6),
              Text(
                '${dimension.options.length}',
                style: TextStyle(
                  fontSize: 11.5,
                  fontWeight: FontWeight.w600,
                  color: scheme.onSurfaceVariant.withValues(alpha: .7),
                ),
              ),
              const Spacer(),
              if (dimension.selected.isNotEmpty)
                TextButton(
                  key: const ValueKey('catalog-tags-clear'),
                  style: TextButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    minimumSize: const Size(0, 30),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  onPressed: () => _clearDimension(dimension, ''),
                  child: Text(
                    '清空 (${dimension.selected.length})',
                    style: const TextStyle(fontSize: 12),
                  ),
                ),
            ],
          ],
        ),
        if (dimension.searchable) ...[
          const SizedBox(height: 8),
          TextField(
            key: ValueKey('catalog-dimension-search-${dimension.id.name}'),
            decoration: InputDecoration(
              isDense: true,
              hintText: '搜索${dimension.title}',
              prefixIcon: const Icon(Icons.search_rounded, size: 16),
              border: OutlineInputBorder(
                borderRadius: BorderRadius.circular(12),
              ),
              contentPadding: const EdgeInsets.symmetric(
                horizontal: 10,
                vertical: 8,
              ),
            ),
            style: const TextStyle(fontSize: 13),
            onChanged: (value) =>
                setState(() => _queries[dimension.id] = value),
          ),
        ],
        const SizedBox(height: 8),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            for (final option in visible)
              _choice(
                context,
                dimension: dimension,
                option: option,
                selected: dimension.selected.contains(option.value),
              ),
            if (hiddenCount > 0)
              TextButton(
                key: ValueKey(
                  'catalog-dimension-expand-${dimension.id.name}',
                ),
                style: TextButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                  minimumSize: const Size(0, 32),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
                onPressed: () =>
                    setState(() => _expanded.add(dimension.id)),
                child: Text(
                  '展开全部 (${dimension.options.length})',
                  style: const TextStyle(fontSize: 12.5),
                ),
              ),
          ],
        ),
      ],
    );
  }

  String _scopeNote(List<FilterDimension> dimensions) {
    final loaded = widget.loadedCount > 0
        ? '已加载的 ${widget.loadedCount} 条'
        : '已加载的剧集';
    final hasRemote = dimensions.any(
      (dimension) => dimension.modeLabel == '站源',
    );
    final hasLocal = dimensions.any(
      (dimension) => dimension.modeLabel == '已加载',
    );
    if (hasRemote && hasLocal) {
      return '标「站源」的维度向站源重新拉取；标「已加载」的只作用于$loaded。';
    }
    if (hasRemote) return '筛选向站源重新拉取。';
    return '排序和筛选只作用于$loaded；缺少排序资料的条目排在最后。';
  }

  Key _optionKey(FilterDimension dimension, FilterOption option) =>
      switch (dimension.id) {
        FilterDimensionId.sort => ValueKey('catalog-sort-${option.value}'),
        FilterDimensionId.release => ValueKey(
          'catalog-release-${option.value.isEmpty ? 'all' : option.value}',
        ),
        FilterDimensionId.year => ValueKey(
          'catalog-year-${option.value.isEmpty ? 'all' : option.value}',
        ),
        FilterDimensionId.tags => ValueKey('catalog-tag-${option.value}'),
        FilterDimensionId.category => ValueKey(
          'catalog-category-option-${option.value}',
        ),
        FilterDimensionId.time => ValueKey(
          'catalog-time-option-${option.value}',
        ),
        FilterDimensionId.season => ValueKey(
          'catalog-season-option-${option.value}',
        ),
      };

  Widget _choice(
    BuildContext context, {
    required FilterDimension dimension,
    required FilterOption option,
    required bool selected,
  }) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      key: _optionKey(dimension, option),
      color: selected ? scheme.primary.withValues(alpha: .14) : scheme.surface,
      shape: StadiumBorder(
        side: BorderSide(
          color: selected
              ? scheme.primary.withValues(alpha: .5)
              : scheme.outlineVariant.withValues(alpha: .75),
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: () => _pick(dimension, option),
        child: Padding(
          padding: EdgeInsets.symmetric(
            horizontal: dimension.id == FilterDimensionId.tags ? 10 : 12,
            vertical: dimension.id == FilterDimensionId.tags ? 5 : 6,
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                option.label,
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                  color: selected ? scheme.primary : scheme.onSurfaceVariant,
                ),
              ),
              if (option.count > 0) ...[
                const SizedBox(width: 4),
                Text(
                  '${option.count}',
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w600,
                    color: selected
                        ? scheme.primary.withValues(alpha: .8)
                        : scheme.onSurfaceVariant.withValues(alpha: .6),
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
