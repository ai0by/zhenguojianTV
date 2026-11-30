import 'package:flutter/material.dart';

import 'app_layout.dart';
import 'models.dart';
import 'remote_widgets.dart';

/// 发现页的剧类筛选条（0.8.37 重设）。
///
/// 旧版是一条横向 SingleChildScrollView + ChoiceChip：分类一多就只能一直
/// 往左滑，没法一眼看全，也看不到还有多少分类。现在手机 / 桌面改成
/// **流式换行布局**（Wrap），所有分类直接铺开，超过一行的默认收起、点
/// 「更多」展开，彻底告别"只能左滑"。电视沿用 RemoteButton 横排：遥控器
/// 靠左右焦点导航，横排才符合操作习惯，且电视分类通常较少。
class CatalogFilters extends StatefulWidget {
  const CatalogFilters({
    super.key,
    required this.categories,
    required this.category,
    required this.onCategory,
    required this.onRetry,
    this.error,
    this.trailing,
    this.leading,
  });

  final List<CatalogCategory> categories;
  final String category;
  final String? error;
  final ValueChanged<String> onCategory;
  final VoidCallback onRetry;
  final Widget? trailing;

  /// 标题行最左侧的小控件（0.8.37 用来放「刷剧」入口 chip）。
  final Widget? leading;

  @override
  State<CatalogFilters> createState() => _CatalogFiltersState();
}

class _CatalogFiltersState extends State<CatalogFilters> {
  bool _expanded = false;

  @override
  Widget build(BuildContext context) {
    final television = AppLayout.isTelevision(context);
    if (television) return _televisionFilters(context);
    return _flowFilters(context);
  }

  /// 手机 / 桌面：默认一行（横向 chips + 「更多」按钮），点「更多」才把
  /// 全部分类换行铺开。相比旧版「只能一直左滑」，用户现在能一键看到全部
  /// 分类并直接点选；默认高度仍是一行，不挤压剧集列表。
  Widget _flowFilters(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final categories = widget.categories;
    final showAll = _expanded;

    Widget chip(CatalogCategory entry) => ChoiceChip(
      key: ValueKey('category-${entry.id}'),
      label: Text(entry.name),
      selected: entry.id == widget.category,
      showCheckmark: false,
      visualDensity: VisualDensity.compact,
      onSelected: (_) => widget.onCategory(entry.id),
    );

    Widget moreChip() => ActionChip(
      key: const ValueKey('catalog-categories-more'),
      avatar: Icon(
        showAll ? Icons.expand_less_rounded : Icons.expand_more_rounded,
        size: 16,
      ),
      label: Text(showAll ? '收起' : '全部 ${categories.length}'),
      visualDensity: VisualDensity.compact,
      onPressed: () => setState(() => _expanded = !_expanded),
    );

    // 分类区：收起时单行横向滚动，展开时 Wrap 换行一次看全。
    final categoryArea = showAll
        ? Wrap(
            key: const ValueKey('catalog-categories'),
            spacing: 8,
            runSpacing: 2,
            children: [
              for (final entry in categories) chip(entry),
              moreChip(),
            ],
          )
        : SingleChildScrollView(
            key: const ValueKey('catalog-categories'),
            scrollDirection: Axis.horizontal,
            child: Row(
              children: [
                for (final entry in categories) ...[
                  chip(entry),
                  const SizedBox(width: 8),
                ],
                moreChip(),
              ],
            ),
          );

    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 0, 12, 4),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          SizedBox(
            height: 26,
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.center,
              children: [
                if (widget.leading != null) ...[
                  widget.leading!,
                  const SizedBox(width: 8),
                ],
                Expanded(
                  child: Text(
                    '分类 · ${categories.length} 个',
                    style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w600,
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
                ),
                if (widget.error != null)
                  IconButton(
                    tooltip: widget.error,
                    onPressed: widget.onRetry,
                    icon: Icon(Icons.refresh_rounded, color: scheme.error),
                    padding: EdgeInsets.zero,
                    constraints: const BoxConstraints.tightFor(
                      width: 32,
                      height: 32,
                    ),
                  ),
                if (widget.trailing != null) widget.trailing!,
              ],
            ),
          ),
          const SizedBox(height: 2),
          categoryArea,
        ],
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
