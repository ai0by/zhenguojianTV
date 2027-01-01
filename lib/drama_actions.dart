import 'package:flutter/material.dart';

import 'favorite_folders.dart';
import 'follow_state.dart';
import 'local_store.dart';
import 'models.dart';
import 'widgets.dart';

Future<void> showDramaActions(
  BuildContext context, {
  required Drama drama,
  required LocalStore store,
  VoidCallback? onContinue,
  VoidCallback? onDownload,
  VoidCallback? onSelect,
  bool history = false,
}) async {
  final epoch = store.profileEpoch;
  final following = store.following(drama.id);
  final choices = <(String, String, IconData)>[
    if (onContinue != null && store.watched(drama.id) != null)
      ('continue', '继续观看', Icons.play_arrow_rounded),
    (
      'follow',
      following == null ? '加入追剧' : '取消追剧',
      following == null
          ? Icons.notifications_none_rounded
          : Icons.notifications_off_outlined,
    ),
    (
      'folder',
      store.isFavorite(drama.id) ? '移动到收藏夹' : '收藏到文件夹',
      Icons.folder_outlined,
    ),
    if (store.isFavorite(drama.id))
      ('unfavorite', '取消收藏', Icons.star_outline_rounded),
    for (final status in FollowStatus.values)
      (
        'status:${status.name}',
        '标记${status.label}',
        switch (status) {
          FollowStatus.planned => Icons.bookmark_add_outlined,
          FollowStatus.watching => Icons.play_circle_outline,
          FollowStatus.watched => Icons.check_circle_outline,
        },
      ),
    if (following != null && following.newEpisodes > 0)
      (
        'read',
        '标记 ${following.newEpisodes} 集更新已读',
        Icons.mark_email_read_outlined,
      ),
    if (onDownload != null && store.canDownload)
      ('download', '下载选集', Icons.download_outlined),
    if (onSelect != null && store.canDownload)
      ('select', '多选下载', Icons.checklist_rounded),
    if (history && store.watched(drama.id) != null)
      ('removeHistory', '删除这条观看记录', Icons.history_toggle_off),
  ];
  final choice = await showDialog<String>(
    context: context,
    builder: (context) => SimpleDialog(
      title: Text(drama.title, maxLines: 2, overflow: TextOverflow.ellipsis),
      children: [
        for (final entry in choices.indexed)
          SimpleDialogOption(
            onPressed: () => Navigator.pop(context, entry.$2.$1),
            child: Row(
              children: [
                Icon(entry.$2.$3, size: 22),
                const SizedBox(width: 14),
                Expanded(child: Text(entry.$2.$2)),
                if (entry.$2.$1 == 'status:${following?.status.name}')
                  const Icon(Icons.check_rounded, size: 20),
              ],
            ),
          ),
        Padding(
          padding: const EdgeInsets.fromLTRB(24, 10, 24, 8),
          child: Text(
            '手动标记已看会保留真实播放进度。',
            style: Theme.of(context).textTheme.bodySmall,
          ),
        ),
      ],
    ),
  );
  if (choice == null ||
      !context.mounted ||
      epoch != store.profileEpoch ||
      !store.allowsSource(drama.source)) {
    return;
  }
  if (choice.startsWith('status:')) {
    final status = FollowStatus.values.firstWhere(
      (value) => choice == 'status:${value.name}',
    );
    await saveUserChange(context, () => store.setFollowStatus(drama, status));
    return;
  }
  switch (choice) {
    case 'continue':
      onContinue?.call();
    case 'follow':
      await saveUserChange(context, () => store.toggleFollow(drama));
    case 'unfavorite':
      await saveUserChange(context, () => store.toggleFavorite(drama));
    case 'folder':
      await showFavoriteFolderPicker(context, store: store, drama: drama);
    case 'read':
      await saveUserChange(context, () => store.markUpdatesRead(drama.id));
    case 'download':
      if (store.canDownload) onDownload?.call();
    case 'select':
      if (store.canDownload) onSelect?.call();
    case 'removeHistory':
      await saveUserChange(context, () => store.removeHistory(drama.id));
  }
}

class DramaActionButton extends StatelessWidget {
  const DramaActionButton({
    super.key,
    required this.drama,
    required this.onPressed,
  });
  final Drama drama;
  final VoidCallback onPressed;

  @override
  Widget build(BuildContext context) => IconButton.filledTonal(
    key: ValueKey('drama-actions-${drama.id}'),
    tooltip: '${drama.title} · 更多操作',
    onPressed: onPressed,
    icon: const Icon(Icons.more_horiz_rounded, size: 20),
    style: IconButton.styleFrom(
      backgroundColor: Colors.black.withValues(alpha: .64),
      foregroundColor: Colors.white,
      minimumSize: const Size(40, 40),
      padding: const EdgeInsets.all(8),
      visualDensity: VisualDensity.compact,
    ),
  );
}

Future<String?> promptFavoriteFolderName(
  BuildContext context, {
  String title = '新建收藏夹',
  String initial = '',
}) async {
  final controller = TextEditingController(text: initial);
  final result = await showDialog<String>(
    context: context,
    builder: (context) => AlertDialog(
      title: Text(title),
      content: TextField(
        key: const ValueKey('favorite-folder-name'),
        controller: controller,
        autofocus: true,
        maxLength: FavoriteFolder.maxNameRunes,
        textInputAction: TextInputAction.done,
        decoration: const InputDecoration(hintText: '收藏夹名称'),
        onSubmitted: (value) => Navigator.pop(context, value),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(context, controller.text),
          child: const Text('确定'),
        ),
      ],
    ),
  );
  controller.dispose();
  return result;
}

Future<void> showFavoriteFolderPicker(
  BuildContext context, {
  required LocalStore store,
  required Drama drama,
  bool allowRemove = false,
}) async {
  final epoch = store.profileEpoch;
  while (context.mounted && epoch == store.profileEpoch) {
    final current = store.isFavorite(drama.id)
        ? store.favoriteFolderId(drama.id)
        : null;
    final choice = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: const Text('选择收藏夹'),
        children: [
          for (final folder in store.favoriteFolders)
            SimpleDialogOption(
              key: ValueKey('favorite-folder-${folder.id}'),
              onPressed: () => Navigator.pop(context, folder.id),
              child: Row(
                children: [
                  Icon(
                    folder.isDefault
                        ? Icons.folder_special_outlined
                        : Icons.folder_outlined,
                    size: 22,
                  ),
                  const SizedBox(width: 14),
                  Expanded(
                    child: Text(
                      '${folder.name} · ${store.favoriteFolderCount(folder.id)}',
                    ),
                  ),
                  if (folder.id == current)
                    const Icon(Icons.check_rounded, size: 20),
                ],
              ),
            ),
          if (allowRemove && current != null)
            SimpleDialogOption(
              key: const ValueKey('favorite-folder-remove'),
              onPressed: () => Navigator.pop(context, '__remove__'),
              child: const Row(
                children: [
                  Icon(Icons.star_outline_rounded, size: 22),
                  SizedBox(width: 14),
                  Text('取消收藏'),
                ],
              ),
            ),
          SimpleDialogOption(
            key: const ValueKey('favorite-folder-create'),
            onPressed: () => Navigator.pop(context, '__create__'),
            child: const Row(
              children: [
                Icon(Icons.create_new_folder_outlined, size: 22),
                SizedBox(width: 14),
                Text('新建收藏夹'),
              ],
            ),
          ),
        ],
      ),
    );
    if (choice == null || !context.mounted || epoch != store.profileEpoch) {
      return;
    }
    try {
      if (choice == '__remove__') {
        await store.toggleFavorite(drama);
        return;
      }
      if (choice == '__create__') {
        final name = await promptFavoriteFolderName(context);
        if (name == null || !context.mounted) return;
        final folder = await store.createFavoriteFolder(name);
        if (!context.mounted || epoch != store.profileEpoch) return;
        if (store.isFavorite(drama.id)) {
          await store.moveFavorite(drama.id, folder.id);
        } else {
          await store.toggleFavorite(drama, folderId: folder.id);
        }
        return;
      }
      if (store.isFavorite(drama.id)) {
        await store.moveFavorite(drama.id, choice);
      } else {
        await store.toggleFavorite(drama, folderId: choice);
      }
      return;
    } catch (error) {
      if (!context.mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(error is StateError ? error.message : '未能保存，请重试。'),
        ),
      );
      if (choice != '__create__') return;
    }
  }
}

Future<bool> showFavoriteFolderBatchPicker(
  BuildContext context, {
  required LocalStore store,
  required List<String> dramaIds,
}) async {
  final epoch = store.profileEpoch;
  while (context.mounted && epoch == store.profileEpoch) {
    final choice = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: Text('移动 ${dramaIds.length} 部到收藏夹'),
        children: [
          for (final folder in store.favoriteFolders)
            SimpleDialogOption(
              key: ValueKey('favorite-folder-batch-${folder.id}'),
              onPressed: () => Navigator.pop(context, folder.id),
              child: Row(
                children: [
                  Icon(
                    folder.isDefault
                        ? Icons.folder_special_outlined
                        : Icons.folder_outlined,
                    size: 22,
                  ),
                  const SizedBox(width: 14),
                  Expanded(
                    child: Text(
                      '${folder.name} · ${store.favoriteFolderCount(folder.id)}',
                    ),
                  ),
                ],
              ),
            ),
          SimpleDialogOption(
            key: const ValueKey('favorite-folder-batch-create'),
            onPressed: () => Navigator.pop(context, '__create__'),
            child: const Row(
              children: [
                Icon(Icons.create_new_folder_outlined, size: 22),
                SizedBox(width: 14),
                Text('新建收藏夹'),
              ],
            ),
          ),
        ],
      ),
    );
    if (choice == null || !context.mounted || epoch != store.profileEpoch) {
      return false;
    }
    try {
      var folderId = choice;
      if (choice == '__create__') {
        final name = await promptFavoriteFolderName(context);
        if (name == null || !context.mounted) return false;
        folderId = (await store.createFavoriteFolder(name)).id;
        if (!context.mounted || epoch != store.profileEpoch) return false;
      }
      await store.moveFavorites(dramaIds, folderId);
      return true;
    } catch (error) {
      if (!context.mounted) return false;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(error is StateError ? error.message : '未能保存，请重试。'),
        ),
      );
      if (choice != '__create__') return false;
    }
  }
  return false;
}
