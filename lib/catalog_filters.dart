import 'package:flutter/material.dart';

import 'app_layout.dart';
import 'models.dart';
import 'remote_widgets.dart';

/// 发现页的剧类导航条（0.8.38 重做）。
///
/// 之前两版的通病是「把一堆控件平铺在顶部」：先是一整条只能左滑的 chips，
/// 后来又在同一行塞了「刷剧」红胶囊 +「分类 · 54 个」灰字 +「全部 54」按钮，
/// 三样东西互不相干、层级混乱，用户评价是"像一坨"。
///
/// 这一版按正常 App 的做法收成**一条**导航条：
/// - 左边是分类 chips，单行横滑，右端渐隐提示"还能滑"；
/// - 右边固定一个「分类」按钮，点开**底部面板**把全部分类网格铺开，
///   不用再靠长距离横滑找分类；
/// - 不再出现「分类 · N 个」这类说明性文字，也不再有多余的「全部 N」chip。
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
  ///
  /// 0.8.40 它是个描边胶囊挂在筛选条最右端，和分类 chip 不同款，像硬贴
  /// 上去的异物（用户原话"放在那太难看"）。改成同款 chip 后视觉统一，
  /// 又比塞进「分类」面板里少一层点击。为空则不显示。
  final VoidCallback? onRankings;

  /// 榜单入口是否可点（没有站源时置灰）。
  final bool rankingsEnabled;

  @override
  State<CatalogFilters> createState() => _CatalogFiltersState();
}

class _CatalogFiltersState extends State<CatalogFilters> {
  /// 分类面板回传的特殊值：不是选分类，而是要去配「首页展示分类」。
  static const _editSectionsSentinel = '\u0000edit-sections';

  @override
  Widget build(BuildContext context) {
    final television = AppLayout.isTelevision(context);
    if (television) return _televisionFilters(context);
    return _flowFilters(context);
  }

  /// 底部「全部分类」面板：网格铺开，点一下即生效并关闭。
  Future<void> _openCategoryPanel() async {
    if (widget.categories.isEmpty) return;
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      builder: (sheetContext) => _CategoryPanel(
        categories: widget.categories,
        category: widget.category,
        onEditSections: widget.onEditSections == null
            ? null
            : () => Navigator.of(sheetContext).pop(_editSectionsSentinel),
      ),
    );
    if (picked == null) return;
    if (picked == _editSectionsSentinel) {
      widget.onEditSections?.call();
      return;
    }
    if (picked != widget.category) widget.onCategory(picked);
  }

  Widget _flowFilters(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final categories = widget.categories;

    Widget chip(CatalogCategory entry) {
      final selected = entry.id == widget.category;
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
            color: selected ? Colors.transparent : scheme.outlineVariant,
          ),
          backgroundColor: Colors.transparent,
          selectedColor: scheme.primary.withValues(alpha: .16),
          labelStyle: TextStyle(
            fontSize: 13,
            fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
            color: selected ? scheme.primary : scheme.onSurfaceVariant,
          ),
          onSelected: (_) => widget.onCategory(entry.id),
        ),
      );
    }

    return SizedBox(
      height: 46,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 4, 6),
        child: Row(
          children: [
            // 0.8.41：榜单和分类并排钉在左边（用户要的版式），分类 chips
            // 在右边单独横滑 —— 两个入口永远可见，不会被滑走。
            if (widget.onRankings != null) _rankingsChip(context),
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
  ///
  /// 用户选定的版式：**强调色描边 + 淡强调色底 + 强调色图标文字**，和右边
  /// 的「分类」并排。所以它不能和分类 chips 一样是灰描边——那样只是个多了
  /// 图标的普通 chip，认不出是"另一个维度的入口"。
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

  /// 左侧固定的「分类」入口：打开底部面板看全部分类。
  ///
  /// 0.8.41 起改成**淡填充胶囊**（原来是描边）：它现在和强调色的「榜单」
  /// 并排成一组，两个都该读作"按钮"而不是"筛选 chip"；描边会让它混进
  /// 右边的分类 chip 里。当前选中了具体分类时再点亮成品牌色。
  Widget _allCategoriesButton(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final hasFilter = widget.category.isNotEmpty && widget.category != 'all';
    final foreground = hasFilter ? scheme.primary : scheme.onSurface;
    return Material(
      color: hasFilter
          ? scheme.primary.withValues(alpha: .14)
          : scheme.onSurface.withValues(alpha: .07),
      shape: StadiumBorder(
        side: BorderSide(
          color: hasFilter
              ? scheme.primary.withValues(alpha: .55)
              : Colors.transparent,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const ValueKey('catalog-categories-all'),
        onTap: widget.categories.isEmpty ? null : _openCategoryPanel,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                Icons.grid_view_rounded,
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

  /// 电视：保持横排 RemoteButton，遥控器左右焦点可依次到达。
  Widget _televisionFilters(BuildContext context) => SizedBox(
    height: 52,
    child: Row(
      children: [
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
                      selected: entry.id == widget.category,
                      onPressed: () => widget.onCategory(entry.id),
                    ),
                  ),
              ],
            ),
          ),
        ),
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

/// 「全部分类」底部面板（0.8.38）。
///
/// 54 个分类靠一条横滑条是找不全的，这里一次性网格铺开、可滚动，
/// 点一个就回传并关闭，比"展开/收起"两态少一次交互。
class _CategoryPanel extends StatelessWidget {
  const _CategoryPanel({
    required this.categories,
    required this.category,
    this.onEditSections,
  });

  final List<CatalogCategory> categories;
  final String category;

  /// 切到「首页展示分类」多选面板（0.8.38）。
  final VoidCallback? onEditSections;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final maxHeight = MediaQuery.sizeOf(context).height * .62;
    return ConstrainedBox(
      constraints: BoxConstraints(maxHeight: maxHeight),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 12, 4),
            child: Row(
              children: [
                Text(
                  '全部分类',
                  style: TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w700,
                    color: scheme.onSurface,
                  ),
                ),
                const SizedBox(width: 8),
                Text(
                  '${categories.length}',
                  style: TextStyle(
                    fontSize: 12,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
                const Spacer(),
                if (onEditSections != null)
                  // 用 InkWell 而不是 TextButton.icon：TextButton 的 label 走
                  // Material 的 labelLarge，中文在这个样式下会丢字形（截图里
                  // 是四个空心方框）。和筛选条的「分类」按钮保持同一套写法。
                  Material(
                    color: Colors.transparent,
                    shape: const StadiumBorder(),
                    clipBehavior: Clip.antiAlias,
                    child: InkWell(
                      key: const ValueKey('category-panel-edit-sections'),
                      onTap: onEditSections,
                      child: Padding(
                        padding: const EdgeInsets.fromLTRB(8, 5, 10, 5),
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(
                              Icons.tune_rounded,
                              size: 15,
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
                  tooltip: '关闭',
                  onPressed: () => Navigator.of(context).pop(),
                  icon: const Icon(Icons.close_rounded, size: 20),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Flexible(
            child: SingleChildScrollView(
              key: const ValueKey('catalog-category-panel'),
              padding: const EdgeInsets.fromLTRB(16, 14, 16, 20),
              child: Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final entry in categories)
                    ChoiceChip(
                      key: ValueKey('panel-category-${entry.id}'),
                      label: Text(entry.name),
                      selected: entry.id == category,
                      showCheckmark: false,
                      visualDensity: VisualDensity.compact,
                      materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      shape: const StadiumBorder(),
                      side: BorderSide(
                        color: entry.id == category
                            ? Colors.transparent
                            : scheme.outlineVariant,
                      ),
                      backgroundColor: Colors.transparent,
                      selectedColor: scheme.primary.withValues(alpha: .16),
                      labelStyle: TextStyle(
                        fontSize: 13,
                        fontWeight: entry.id == category
                            ? FontWeight.w700
                            : FontWeight.w500,
                        color: entry.id == category
                            ? scheme.primary
                            : scheme.onSurfaceVariant,
                      ),
                      onSelected: (_) =>
                          Navigator.of(context).pop(entry.id),
                    ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}
