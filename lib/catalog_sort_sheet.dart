import 'package:flutter/material.dart';

import 'catalog_sort.dart';
import 'models.dart';

/// 「排序与筛选」底部面板（0.8.20 起，0.9.0 加标签筛选）。
///
/// [tagsFrom] 是**当前已加载**的剧集，用来现场统计标签 —— 只有单选红果时才传，
/// 其它站源传空，面板就和以前完全一样（保留旧逻辑）。
Future<CatalogView?> chooseCatalogView(
  BuildContext context,
  CatalogView current, {
  List<Drama> tagsFrom = const [],
}) => showModalBottomSheet<CatalogView>(
  context: context,
  showDragHandle: true,
  isScrollControlled: true,
  useSafeArea: true,
  builder: (context) => _CatalogViewSheet(
    current: current,
    tagCounts: catalogTagCounts(tagsFrom).take(36).toList(),
  ),
);

class _CatalogViewSheet extends StatefulWidget {
  const _CatalogViewSheet({required this.current, required this.tagCounts});

  final CatalogView current;
  final List<({String tag, int count})> tagCounts;

  @override
  State<_CatalogViewSheet> createState() => _CatalogViewSheetState();
}

class _CatalogViewSheetState extends State<_CatalogViewSheet> {
  late CatalogView _selected = widget.current;

  /// 往下拉关闭面板的累计距离（0.9.2）。
  double _pull = 0;
  bool _closing = false;

  /// 下拉关闭（0.9.2 修「拉起后拉不回去」）。
  ///
  /// 面板内容在 [SingleChildScrollView] 里，拖动会被滚动视图自己吃掉，
  /// 外层 [BottomSheet] 的拖拽手势抢不到，表现就是往下拉毫无反应。
  /// 这里监听滚动通知：已经到顶还继续往下拉时（Android 是负向
  /// `overscroll`，iOS / macOS 是回弹到负偏移），累计超过阈值就关闭面板，
  /// 手感和拖拽底部弹窗一致。
  bool _onScroll(ScrollNotification notification) {
    if (_closing) return false;
    if (notification is ScrollStartNotification) {
      _pull = 0;
    } else if (notification is OverscrollNotification) {
      if (notification.overscroll < 0) {
        _pull -= notification.overscroll;
      } else {
        _pull = 0;
      }
    } else if (notification is ScrollUpdateNotification) {
      final metrics = notification.metrics;
      _pull = metrics.pixels < metrics.minScrollExtent
          ? metrics.minScrollExtent - metrics.pixels
          : 0;
    } else if (notification is ScrollEndNotification) {
      _pull = 0;
    }
    if (_pull >= 64) {
      _closing = true;
      Navigator.of(context).maybePop();
    }
    return false;
  }

  @override
  Widget build(BuildContext context) {
    final tagCounts = widget.tagCounts;
    return NotificationListener<ScrollNotification>(
      onNotification: _onScroll,
      child: SingleChildScrollView(
        padding: EdgeInsets.fromLTRB(
          20,
          0,
          20,
          20 + MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(
                  child: Text(
                    '排序与筛选',
                    style: Theme.of(context).textTheme.titleLarge,
                  ),
                ),
                IconButton(
                  key: const ValueKey('catalog-view-close'),
                  tooltip: '关闭',
                  visualDensity: VisualDensity.compact,
                  onPressed: () => Navigator.of(context).maybePop(),
                  icon: const Icon(Icons.close_rounded, size: 20),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final sort in CatalogSort.values)
                  ChoiceChip(
                    label: Text(sort.label),
                    selected: _selected.sort == sort,
                    onSelected: (_) => setState(
                      () => _selected = _selected.copyWith(sort: sort),
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 24),
            const Text('剧集状态'),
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
                  ChoiceChip(
                    label: Text(entry.value),
                    selected: _selected.release == entry.key,
                    onSelected: (_) => setState(
                      () => _selected = _selected.copyWith(
                        release: entry.key,
                      ),
                    ),
                  ),
              ],
            ),
            // 标签筛选：只在有标签数据时出现（目前只有红果）。
            if (tagCounts.isNotEmpty) ...[
              const SizedBox(height: 24),
              Row(
                children: [
                  const Expanded(child: Text('标签')),
                  if (_selected.tags.isNotEmpty)
                    TextButton(
                      key: const ValueKey('catalog-tags-clear'),
                      onPressed: () => setState(
                        () => _selected = _selected.copyWith(tags: const {}),
                      ),
                      child: Text('清空 (${_selected.tags.length})'),
                    ),
                ],
              ),
              const SizedBox(height: 4),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final entry in tagCounts)
                    FilterChip(
                      key: ValueKey('catalog-tag-${entry.tag}'),
                      label: Text('${entry.tag} ${entry.count}'),
                      selected: _selected.tags.contains(entry.tag),
                      onSelected: (on) => setState(() {
                        final next = {..._selected.tags};
                        if (on) {
                          next.add(entry.tag);
                        } else {
                          next.remove(entry.tag);
                        }
                        _selected = _selected.copyWith(tags: next);
                      }),
                    ),
                ],
              ),
            ],
            const SizedBox(height: 16),
            Text(
              tagCounts.isEmpty
                  ? '排序和筛选作用于已加载的剧集；缺少排序资料的条目排在最后。'
                  : '标签筛选作用于已缓存的剧集，可多选；缺少排序资料的条目排在最后。',
              style: Theme.of(context).textTheme.bodySmall,
            ),
            const SizedBox(height: 20),
            SizedBox(
              width: double.infinity,
              child: FilledButton(
                onPressed: () => Navigator.pop(context, _selected),
                child: const Text('应用'),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
