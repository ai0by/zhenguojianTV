import 'package:flutter/material.dart';

import 'catalog_sort.dart';
import 'models.dart';

/// 「排序与筛选」底部面板（0.8.20 起，0.9.0 加标签筛选）。
///
/// [rows] 是**当前已加载**的剧集，用来现场统计标签 —— 只有单选红果时才传，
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
  builder: (context) {
    var selected = current;
    // 标签按出现次数排，只展示用得上的那一批：红果标签长尾极长，
    // 全铺出来反而找不到想点的那个。
    final tagCounts = catalogTagCounts(tagsFrom).take(36).toList();
    return StatefulBuilder(
      builder: (context, update) => SingleChildScrollView(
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
            Text('排序与筛选', style: Theme.of(context).textTheme.titleLarge),
            const SizedBox(height: 16),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final sort in CatalogSort.values)
                  ChoiceChip(
                    label: Text(sort.label),
                    selected: selected.sort == sort,
                    onSelected: (_) =>
                        update(() => selected = selected.copyWith(sort: sort)),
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
                    selected: selected.release == entry.key,
                    onSelected: (_) => update(
                      () => selected = selected.copyWith(release: entry.key),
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
                  if (selected.tags.isNotEmpty)
                    TextButton(
                      key: const ValueKey('catalog-tags-clear'),
                      onPressed: () => update(
                        () => selected = selected.copyWith(tags: const {}),
                      ),
                      child: Text('清空 (${selected.tags.length})'),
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
                      selected: selected.tags.contains(entry.tag),
                      onSelected: (on) => update(() {
                        final next = {...selected.tags};
                        if (on) {
                          next.add(entry.tag);
                        } else {
                          next.remove(entry.tag);
                        }
                        selected = selected.copyWith(tags: next);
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
                onPressed: () => Navigator.pop(context, selected),
                child: const Text('应用'),
              ),
            ),
          ],
        ),
      ),
    );
  },
);
