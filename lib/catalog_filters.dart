import 'package:flutter/material.dart';

import 'app_layout.dart';
import 'models.dart';
import 'remote_widgets.dart';

/// 发现页的剧类导航条（0.8.38 重做，0.9.2 去掉弹出面板）。
///
/// 这一版按正常 App 的做法收成**一条**导航条：
/// - 左边是分类 chips，单行横滑，右端渐隐提示"还能滑"；
/// - 右边固定一个「分类」按钮，点一下在**下方行内展开**全部分类宫格，
///   再点一下或点某个分类即收起 —— 不再用底部弹窗（用户反馈弹出的样式
///   不好看，而且拉下去还关不掉）；
/// - 站源只有一个分类时（`showCategories == false`）整条分类选择隐藏，
///   只保留榜单等附加入口。
///
/// 电视仍是 `RemoteButton` 横排：遥控器靠左右焦点导航，横排才符合操作习惯。
class CatalogFilters extends StatefulWidget {
  const CatalogFilters({
    super.key,
    required this.categories,
    required this.category,
    required this.onCategory,
    required this.onRetry,
    this.error,
    this.trailing,
    this.onEditSections,
    this.onRankings,
    this.rankingsEnabled = true,
    this.showCategories = true,
    this.selectedIds = const {},
  });

  final List<CatalogCategory> categories;
  final String category;
  final String? error;
  final ValueChanged<String> onCategory;
  final VoidCallback onRetry;

  /// 导航条右侧的附加控件（VIP 过滤；电视上还有榜单 / 排序 / 更新）。
  final Widget? trailing;

  /// 打开「首页展示分类」多选面板（0.8.38）。为空则不显示这个入口。
  final VoidCallback? onEditSections;

  /// 榜单入口（0.8.41）：做成筛选条的**第一个 chip**。
  final VoidCallback? onRankings;

  /// 榜单入口是否可点（没有站源时置灰）。
  final bool rankingsEnabled;

  /// 是否展示分类选择（0.9.2）：站源只有一个分类时不展示。
  final bool showCategories;

  /// 叠加选中态（分类×时间/季度/年份同时点亮）；为空时只认 [category]。
  final Set<String> selectedIds;

  bool isSelected(String id) =>
      selectedIds.isEmpty ? id == category : selectedIds.contains(id);

  @override
  State<CatalogFilters> createState() => _CatalogFiltersState();
}

class _CatalogFiltersState extends State<CatalogFilters> {
  /// 全部分类面板是否展开（行内展开，不是弹窗）。
  bool _panelOpen = false;

  @override
  void didUpdateWidget(covariant CatalogFilters oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 换站源 / 只剩一个分类时自动收起，避免留着一块旧面板。
    if (!widget.showCategories ||
        oldWidget.categories.length != widget.categories.length) {
      _panelOpen = false;
    }
  }

  @override
  Widget build(BuildContext context) {
    final television = AppLayout.isTelevision(context);
    final bar = television ? _televisionFilters(context) : _flowFilters(context);
    final panel = widget.showCategories && _panelOpen && widget.categories.isNotEmpty
        ? _categoryPanel(context)
        : null;
    if (panel == null && !(widget.showCategories && widget.categories.isNotEmpty)) {
      // 面板关闭（或没有分类）时保持单行，不引入额外高度变化。
      return bar;
    }
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        bar,
        ClipRect(
          child: AnimatedSize(
            duration: const Duration(milliseconds: 180),
            curve: Curves.easeOutCubic,
            alignment: Alignment.topCenter,
            child: panel ?? const SizedBox(width: double.infinity),
          ),
        ),
      ],
    );
  }

  void _togglePanel() {
    if (widget.categories.isEmpty) return;
    setState(() => _panelOpen = !_panelOpen);
  }

  Widget _flowFilters(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final categories = widget.categories;

    Widget chip(CatalogCategory entry) {
      final selected = widget.isSelected(entry.id);
      return Padding(
        padding: const EdgeInsets.only(right: 8),
        child: ChoiceChip(
          key: ValueKey('category-${entry.id}'),
          label: Text(entry.name),
          selected: selected,
          showCheckmark: false,
          visualDensity: VisualDensity.compact,
          materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
          shape: const StadiumBorder(),
          side: BorderSide(
            color: selected
                ? scheme.primary.withValues(alpha: .5)
                : scheme.outlineVariant.withValues(alpha: .8),
          ),
          backgroundColor: scheme.surface,
          selectedColor: scheme.primary.withValues(alpha: .14),
          labelStyle: TextStyle(
            fontSize: 13,
            fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
            color: selected ? scheme.primary : scheme.onSurfaceVariant,
          ),
          onSelected: (_) => widget.onCategory(entry.id),
        ),
      );
    }

    final hasBar =
        widget.onRankings != null ||
        widget.showCategories ||
        widget.error != null ||
        widget.trailing != null;
    if (!hasBar) return const SizedBox.shrink();

    return SizedBox(
      height: 46,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 4, 6),
        child: Row(
          children: [
            if (widget.onRankings != null) _rankingsChip(context),
            if (widget.showCategories) ...[
              _allCategoriesButton(context),
              const SizedBox(width: 8),
              Expanded(
                // 右端渐隐：暗示"右边还有分类可以滑"，比硬切一刀干净。
                child: ShaderMask(
                  shaderCallback: (rect) => const LinearGradient(
                    begin: Alignment.centerLeft,
                    end: Alignment.centerRight,
                    colors: [Colors.black, Colors.black, Colors.transparent],
                    stops: [0, .9, 1],
                  ).createShader(rect),
                  blendMode: BlendMode.dstIn,
                  child: SingleChildScrollView(
                    key: const ValueKey('catalog-categories'),
                    scrollDirection: Axis.horizontal,
                    child: Row(
                      children: [for (final entry in categories) chip(entry)],
                    ),
                  ),
                ),
              ),
            ] else
              const Spacer(),
            if (widget.error != null)
              IconButton(
                tooltip: widget.error,
                onPressed: widget.onRetry,
                icon: Icon(
                  Icons.refresh_rounded,
                  size: 18,
                  color: scheme.error,
                ),
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints.tightFor(
                  width: 32,
                  height: 32,
                ),
              ),
            if (widget.trailing != null) widget.trailing!,
            const SizedBox(width: 4),
          ],
        ),
      ),
    );
  }

  /// 榜单入口 chip（0.8.41）。
  Widget _rankingsChip(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final enabled = widget.rankingsEnabled;
    final accent = enabled
        ? scheme.primary
        : scheme.onSurfaceVariant.withValues(alpha: .38);
    return Padding(
      padding: const EdgeInsets.only(right: 8),
      child: ChoiceChip(
        key: const ValueKey('open-rankings'),
        avatar: Icon(Icons.leaderboard_rounded, size: 15, color: accent),
        label: const Text('榜单'),
        selected: false,
        showCheckmark: false,
        visualDensity: VisualDensity.compact,
        materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
        shape: const StadiumBorder(),
        side: BorderSide(
          color: enabled
              ? scheme.primary.withValues(alpha: .55)
              : scheme.outlineVariant.withValues(alpha: .5),
        ),
        backgroundColor: enabled
            ? scheme.primary.withValues(alpha: .12)
            : Colors.transparent,
        labelStyle: TextStyle(
          fontSize: 13,
          fontWeight: FontWeight.w600,
          color: accent,
        ),
        onSelected: enabled ? (_) => widget.onRankings?.call() : null,
      ),
    );
  }

  /// 左侧固定的「分类」入口：在下方行内展开 / 收起全部分类。
  Widget _allCategoriesButton(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final hasFilter = widget.category.isNotEmpty && widget.category != 'all';
    final foreground = hasFilter ? scheme.primary : scheme.onSurface;
    final active = _panelOpen || hasFilter;
    return Material(
      color: active
          ? scheme.primary.withValues(alpha: .14)
          : scheme.onSurface.withValues(alpha: .07),
      shape: StadiumBorder(
        side: BorderSide(
          color: active
              ? scheme.primary.withValues(alpha: .55)
              : Colors.transparent,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const ValueKey('catalog-categories-all'),
        onTap: widget.categories.isEmpty ? null : _togglePanel,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                _panelOpen
                    ? Icons.expand_less_rounded
                    : Icons.grid_view_rounded,
                size: 15,
                color: foreground,
              ),
              const SizedBox(width: 4),
              Text(
                '分类',
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: foreground,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// 行内「全部分类」面板（0.9.2）：圆角卡片 + 网格铺开，点一个即生效并收起。
  Widget _categoryPanel(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 0, 12, 8),
      child: Container(
        decoration: BoxDecoration(
          color: scheme.surfaceContainerLow,
          borderRadius: BorderRadius.circular(18),
          border: Border.all(color: scheme.outlineVariant.withValues(alpha: .6)),
        ),
        clipBehavior: Clip.antiAlias,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 6, 6, 4),
              child: Row(
                children: [
                  Icon(
                    Icons.category_rounded,
                    size: 16,
                    color: scheme.onSurfaceVariant,
                  ),
                  const SizedBox(width: 6),
                  Text(
                    '全部分类',
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w800,
                      color: scheme.onSurface,
                    ),
                  ),
                  const SizedBox(width: 6),
                  Text(
                    '${widget.categories.length}',
                    style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w600,
                      color: scheme.onSurfaceVariant.withValues(alpha: .7),
                    ),
                  ),
                  const Spacer(),
                  if (widget.onEditSections != null)
                    Material(
                      color: Colors.transparent,
                      shape: const StadiumBorder(),
                      clipBehavior: Clip.antiAlias,
                      child: InkWell(
                        key: const ValueKey('category-panel-edit-sections'),
                        onTap: () {
                          setState(() => _panelOpen = false);
                          widget.onEditSections?.call();
                        },
                        child: Padding(
                          padding: const EdgeInsets.fromLTRB(8, 5, 10, 5),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Icon(
                                Icons.tune_rounded,
                                size: 14,
                                color: scheme.onSurfaceVariant,
                              ),
                              const SizedBox(width: 4),
                              Text(
                                '首页展示',
                                style: TextStyle(
                                  fontSize: 12,
                                  fontWeight: FontWeight.w600,
                                  color: scheme.onSurfaceVariant,
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                    ),
                  IconButton(
                    key: const ValueKey('category-panel-close'),
                    tooltip: '收起',
                    visualDensity: VisualDensity.compact,
                    padding: EdgeInsets.zero,
                    constraints: const BoxConstraints.tightFor(
                      width: 32,
                      height: 32,
                    ),
                    onPressed: () => setState(() => _panelOpen = false),
                    icon: const Icon(Icons.expand_less_rounded, size: 20),
                  ),
                ],
              ),
            ),
            Divider(
              height: 1,
              color: scheme.outlineVariant.withValues(alpha: .6),
            ),
            ConstrainedBox(
              constraints: const BoxConstraints(maxHeight: 236),
              child: SingleChildScrollView(
                key: const ValueKey('catalog-category-panel'),
                padding: const EdgeInsets.fromLTRB(14, 12, 14, 14),
                child: Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final entry in widget.categories)
                      _panelChip(context, entry),
                  ],
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _panelChip(BuildContext context, CatalogCategory entry) {
    final scheme = Theme.of(context).colorScheme;
    final selected = widget.isSelected(entry.id);
    return Material(
      key: ValueKey('panel-category-${entry.id}'),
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
        onTap: () {
          setState(() => _panelOpen = false);
          widget.onCategory(entry.id);
        },
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          child: Text(
            entry.name,
            style: TextStyle(
              fontSize: 13,
              fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
              color: selected ? scheme.primary : scheme.onSurfaceVariant,
            ),
          ),
        ),
      ),
    );
  }

  /// 电视：保持横排 RemoteButton，遥控器左右焦点可依次到达。
  Widget _televisionFilters(BuildContext context) => SizedBox(
    height: 52,
    child: Row(
      children: [
        if (widget.showCategories)
          Expanded(
            child: SingleChildScrollView(
              key: const ValueKey('catalog-categories'),
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 12),
              child: Row(
                children: [
                  for (final entry in widget.categories)
                    Padding(
                      padding: const EdgeInsets.only(right: 6),
                      child: RemoteButton(
                        key: ValueKey('category-${entry.id}'),
                        label: entry.name,
                        selected: widget.isSelected(entry.id),
                        onPressed: () => widget.onCategory(entry.id),
                      ),
                    ),
                ],
              ),
            ),
          )
        else
          const Spacer(),
        if (widget.error != null)
          IconButton(
            tooltip: widget.error,
            onPressed: widget.onRetry,
            icon: Icon(
              Icons.refresh_rounded,
              color: Theme.of(context).colorScheme.error,
            ),
          ),
        if (widget.trailing != null) widget.trailing!,
      ],
    ),
  );
}
