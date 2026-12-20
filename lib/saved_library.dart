import 'package:flutter/material.dart';

import 'app_layout.dart';
import 'catalog_sort.dart';
import 'core_bridge.dart';
import 'drama_actions.dart';
import 'favorite_folders.dart';
import 'follow_state.dart';
import 'local_store.dart';
import 'models.dart';
import 'remote_widgets.dart';
import 'widgets.dart';

class SavedLibrary extends StatefulWidget {
  const SavedLibrary({
    super.key,
    required this.repository,
    required this.store,
    required this.history,
    required this.onOpen,
    required this.onContinue,
    this.onDownload,
  });

  final AppRepository repository;
  final LocalStore store;
  final bool history;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onContinue;
  final ValueChanged<Drama>? onDownload;

  @override
  State<SavedLibrary> createState() => _SavedLibraryState();
}

class _SavedLibraryState extends State<SavedLibrary> {
  final _search = TextEditingController();

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  Future<void> _clearHistory() async {
    final epoch = widget.store.profileEpoch;
    final accepted = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('清空观看记录？'),
        content: const Text('这会删除当前用户的观看进度，追剧状态和手动已看标记会保留。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('清空'),
          ),
        ],
      ),
    );
    if (accepted == true && mounted && epoch == widget.store.profileEpoch) {
      await saveUserChange(context, widget.store.clearHistory);
    }
  }

  void _showError(Object error) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(error is StateError ? error.message : '未能保存，请重试。'),
      ),
    );
  }

  Future<void> _createFolder() async {
    final epoch = widget.store.profileEpoch;
    final name = await promptFavoriteFolderName(context);
    if (name == null || !mounted || epoch != widget.store.profileEpoch) {
      return;
    }
    try {
      await widget.store.createFavoriteFolder(name);
    } catch (error) {
      _showError(error);
    }
  }

  Future<void> _renameFolder(FavoriteFolder folder) async {
    final epoch = widget.store.profileEpoch;
    final name = await promptFavoriteFolderName(
      context,
      title: '收藏夹改名',
      initial: folder.name,
    );
    if (name == null || !mounted || epoch != widget.store.profileEpoch) {
      return;
    }
    try {
      await widget.store.renameFavoriteFolder(folder.id, name);
    } catch (error) {
      _showError(error);
    }
  }

  Future<void> _deleteFolder(FavoriteFolder folder) async {
    final epoch = widget.store.profileEpoch;
    final accepted = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('删除「${folder.name}」？'),
        content: const Text('夹内剧集会移回默认收藏夹，不会取消收藏。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (accepted != true || !mounted || epoch != widget.store.profileEpoch) {
      return;
    }
    try {
      await widget.store.deleteFavoriteFolder(folder.id);
    } catch (error) {
      _showError(error);
    }
  }

  void _openFolder(String? folderId) {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => FavoriteFolderScreen(
          repository: widget.repository,
          store: widget.store,
          folderId: folderId,
          onOpen: widget.onOpen,
          onContinue: widget.onContinue,
          onDownload: widget.onDownload,
        ),
      ),
    );
  }

  Widget _folderRow({
    required String keyId,
    required IconData icon,
    required String name,
    required int count,
    required VoidCallback onTap,
    FavoriteFolder? folder,
  }) {
    final tile = ListTile(
      key: ValueKey(keyId),
      leading: Icon(icon, size: 30),
      title: Text(name, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: Text('$count 部'),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (folder != null && !folder.isDefault) ...[
            IconButton(
              key: ValueKey('favorite-folder-rename-${folder.id}'),
              tooltip: '改名',
              icon: const Icon(Icons.edit_outlined),
              onPressed: () => _renameFolder(folder),
            ),
            IconButton(
              key: ValueKey('favorite-folder-delete-${folder.id}'),
              tooltip: '删除',
              icon: const Icon(Icons.delete_outline_rounded),
              onPressed: () => _deleteFolder(folder),
            ),
          ],
          const Icon(Icons.chevron_right_rounded),
        ],
      ),
      onTap: AppLayout.isTelevision(context) ? null : onTap,
    );
    return Card(
      margin: const EdgeInsets.only(bottom: 10),
      child: AppLayout.isTelevision(context)
          ? RemoteTarget(onPressed: onTap, label: '$name，$count 部', child: tile)
          : tile,
    );
  }

  Widget _folderList() {
    final store = widget.store;
    final all = store.favorites;
    return ListView(
      key: const PageStorageKey('favorite-folders'),
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 20),
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                '我的追剧 · ${all.length}',
                style: Theme.of(context).textTheme.titleLarge,
              ),
            ),
            TextButton.icon(
              key: const ValueKey('favorite-folder-create-entry'),
              onPressed: _createFolder,
              icon: const Icon(Icons.create_new_folder_outlined),
              label: const Text('新建收藏夹'),
            ),
          ],
        ),
        const SizedBox(height: 8),
        _folderRow(
          keyId: 'favorite-folder-open-all',
          icon: Icons.collections_bookmark_outlined,
          name: '全部收藏',
          count: all.length,
          onTap: () => _openFolder(null),
        ),
        for (final folder in store.favoriteFolders)
          _folderRow(
            keyId: 'favorite-folder-open-${folder.id}',
            icon: folder.isDefault
                ? Icons.folder_special_outlined
                : Icons.folder_outlined,
            name: folder.name,
            count: store.favoriteFolderCount(folder.id),
            folder: folder,
            onTap: () => _openFolder(folder.id),
          ),
        if (all.isEmpty)
          const Padding(
            padding: EdgeInsets.only(top: 24),
            child: StatusPanel(
              title: '还没有追剧',
              message: '去发现页，挑一部喜欢的短剧。',
              icon: Icons.bookmark_border_rounded,
            ),
          ),
      ],
    );
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: widget.store,
    builder: (context, _) {
      if (!widget.history) return _folderList();
      final history = widget.store.history;
      final all = history.map((entry) => entry.drama).toList();
      final items = all
          .where((drama) => matchesDramaQuery(drama, _search.text))
          .toList();
      final ids = items.map((drama) => drama.id).toSet();
      final resume = history
          .where(
            (entry) =>
                ids.contains(entry.drama.id) &&
                (!entry.finished ||
                    entry.drama.episodes <= 0 ||
                    entry.episode < entry.drama.episodes),
          )
          .firstOrNull;
      final header = [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 12, 12, 8),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  '最近观看 · ${all.length}',
                  style: Theme.of(context).textTheme.titleLarge,
                ),
              ),
              if (all.isNotEmpty)
                IconButton(
                  tooltip: '清空观看记录',
                  onPressed: _clearHistory,
                  icon: const Icon(Icons.delete_outline_rounded),
                ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
          child: TextField(
            key: const ValueKey('history-search'),
            controller: _search,
            onChanged: (_) => setState(() {}),
            textInputAction: TextInputAction.search,
            decoration: InputDecoration(
              hintText: '搜索观看记录',
              prefixIcon: const Icon(Icons.search_rounded),
              suffixIcon: _search.text.isEmpty
                  ? null
                  : IconButton(
                      tooltip: '清空搜索',
                      onPressed: () => setState(_search.clear),
                      icon: const Icon(Icons.close_rounded),
                    ),
            ),
          ),
        ),
        if (resume != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
            child: Card(
              margin: EdgeInsets.zero,
              child: ListTile(
                key: const ValueKey('continue-watching'),
                leading: const Icon(Icons.play_circle_outline),
                title: Text(
                  '继续观看 · ${resume.drama.title}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: Text(
                  '第 ${resume.episode} 集 · ${formatPosition(resume.position)}',
                ),
                onTap: () => widget.onContinue(resume.drama),
              ),
            ),
          ),
      ];
      final empty = StatusPanel(
        title: all.isEmpty ? '还没有观看记录' : '没有匹配的记录',
        message: all.isEmpty ? '去发现页，挑一部喜欢的短剧。' : '可以更换搜索词或筛选条件。',
        icon: Icons.history_rounded,
      );
      return _SavedGrid(
        storageKey: 'saved-history-${_search.text}',
        header: header,
        items: items,
        empty: empty,
        tileBuilder: (drama, focusNode, onFocus) => _savedTile(
          context,
          drama: drama,
          repository: widget.repository,
          store: widget.store,
          focusNode: focusNode,
          onFocus: onFocus,
          onTap: () => widget.onOpen(drama),
          onMore: () => showDramaActions(
            context,
            drama: drama,
            store: widget.store,
            history: true,
            onContinue: () => widget.onContinue(drama),
            onDownload: widget.onDownload == null
                ? null
                : () => widget.onDownload!(drama),
          ),
        ),
      );
    },
  );
}

Widget _savedTile(
  BuildContext context, {
  required Drama drama,
  required AppRepository repository,
  required LocalStore store,
  FocusNode? focusNode,
  VoidCallback? onFocus,
  required VoidCallback onTap,
  required VoidCallback onMore,
  VoidCallback? onLongPress,
  bool? selected,
}) {
  final watched = store.watched(drama.id);
  final state = store.following(drama.id);
  final badge = state == null
      ? null
      : '${state.label}${state.newEpisodes > 0 ? ' · 更新 ${state.newEpisodes} 集' : ''}';
  return DramaTile(
    key: ValueKey('saved-${drama.id}'),
    drama: drama,
    repository: repository,
    focusNode: focusNode,
    onFocus: onFocus,
    onTap: onTap,
    onMore: onMore,
    onLongPress: onLongPress,
    selected: selected,
    actions: DramaActionButton(drama: drama, onPressed: onMore),
    badge: badge,
    subtitle: watched == null
        ? SourceSite.byId(drama.source).name
        : '第 ${watched.episode} 集 · ${formatPosition(watched.position)}',
  );
}

class _SavedGrid extends StatelessWidget {
  const _SavedGrid({
    required this.storageKey,
    required this.header,
    required this.items,
    required this.empty,
    required this.tileBuilder,
  });

  final String storageKey;
  final List<Widget> header;
  final List<Drama> items;
  final Widget empty;
  final Widget Function(Drama, FocusNode?, VoidCallback?) tileBuilder;

  @override
  Widget build(BuildContext context) => LayoutBuilder(
    builder: (context, constraints) {
      if (AppLayout.isTelevision(context)) {
        final columns = ((constraints.maxWidth - 36) / 120).floor().clamp(
          1,
          10,
        );
        final tileWidth =
            (constraints.maxWidth - 36 - (columns - 1) * 14) / columns;
        return Column(
          children: [
            ConstrainedBox(
              constraints: BoxConstraints(
                maxHeight: constraints.maxHeight * .5,
              ),
              child: SingleChildScrollView(child: Column(children: header)),
            ),
            Expanded(
              child: items.isEmpty
                  ? empty
                  : RemoteGrid(
                      key: ValueKey('saved-tv-$storageKey'),
                      itemKeys: items.map((item) => item.id).toList(),
                      columns: columns,
                      itemExtent: DramaTile.extentFor(context, tileWidth),
                      itemBuilder: (_, index, node, onFocus) =>
                          tileBuilder(items[index], node, onFocus),
                    ),
            ),
          ],
        );
      }
      final padding = constraints.maxWidth < 600 ? 16.0 : 24.0;
      return CustomScrollView(
        key: PageStorageKey(storageKey),
        slivers: [
          SliverToBoxAdapter(child: Column(children: header)),
          if (items.isEmpty)
            SliverFillRemaining(hasScrollBody: false, child: empty)
          else
            SliverPadding(
              padding: EdgeInsets.fromLTRB(padding, 0, padding, 20),
              sliver: SliverGrid(
                gridDelegate: dramaGridDelegate(
                  context,
                  constraints.maxWidth - 2 * padding,
                ),
                delegate: SliverChildBuilderDelegate(
                  (_, index) => tileBuilder(items[index], null, null),
                  childCount: items.length,
                ),
              ),
            ),
        ],
      );
    },
  );
}

class FavoriteFolderScreen extends StatefulWidget {
  const FavoriteFolderScreen({
    super.key,
    required this.repository,
    required this.store,
    required this.folderId,
    required this.onOpen,
    required this.onContinue,
    this.onDownload,
  });

  final AppRepository repository;
  final LocalStore store;
  final String? folderId;
  final ValueChanged<Drama> onOpen;
  final ValueChanged<Drama> onContinue;
  final ValueChanged<Drama>? onDownload;

  @override
  State<FavoriteFolderScreen> createState() => _FavoriteFolderScreenState();
}

class _FavoriteFolderScreenState extends State<FavoriteFolderScreen> {
  final _search = TextEditingController();
  String _filter = '';
  String? _source;
  bool _selecting = false;
  final Set<String> _selected = {};

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  String get _title {
    final folderId = widget.folderId;
    if (folderId == null) return '全部收藏';
    return widget.store.favoriteFolders
            .where((folder) => folder.id == folderId)
            .map((folder) => folder.name)
            .firstOrNull ??
        '收藏夹';
  }

  void _enterSelecting([Drama? drama]) => setState(() {
    _selecting = true;
    if (drama != null) _selected.add(drama.id);
  });

  void _exitSelecting() => setState(() {
    _selecting = false;
    _selected.clear();
  });

  void _toggle(Drama drama) => setState(() {
    if (!_selected.remove(drama.id)) _selected.add(drama.id);
  });

  void _actions(Drama drama) => showDramaActions(
    context,
    drama: drama,
    store: widget.store,
    onContinue: () => widget.onContinue(drama),
    onDownload: widget.onDownload == null
        ? null
        : () => widget.onDownload!(drama),
  );

  Future<void> _batchMove() async {
    final ids = _selected.toList();
    if (ids.isEmpty) return;
    final moved = await showFavoriteFolderBatchPicker(
      context,
      store: widget.store,
      dramaIds: ids,
    );
    if (!mounted || !moved) return;
    _exitSelecting();
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text('已移动 ${ids.length} 部')));
  }

  Future<void> _batchRemove() async {
    final ids = _selected.toList();
    if (ids.isEmpty) return;
    final epoch = widget.store.profileEpoch;
    final accepted = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('取消收藏 ${ids.length} 部？'),
        content: const Text('观看记录和进度会保留。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('取消收藏'),
          ),
        ],
      ),
    );
    if (accepted != true || !mounted || epoch != widget.store.profileEpoch) {
      return;
    }
    try {
      final removed = await widget.store.removeFavorites(ids);
      if (!mounted) return;
      _exitSelecting();
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('已取消收藏 $removed 部')));
    } catch (error) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(error is StateError ? error.message : '未能保存，请重试。'),
        ),
      );
    }
  }

  Widget _selectionBar(List<Drama> items) {
    final visibleIds = items.map((drama) => drama.id).toSet();
    final allSelected =
        visibleIds.isNotEmpty && _selected.containsAll(visibleIds);
    return SafeArea(
      top: false,
      child: Material(
        elevation: 8,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 8),
          child: Wrap(
            spacing: 8,
            runSpacing: 4,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                '已选 ${_selected.length} 部',
                key: const ValueKey('favorite-selected-count'),
                style: Theme.of(context).textTheme.titleMedium,
              ),
              TextButton(
                key: const ValueKey('favorite-select-all'),
                onPressed: items.isEmpty
                    ? null
                    : () => setState(() {
                        if (allSelected) {
                          _selected.removeAll(visibleIds);
                        } else {
                          _selected.addAll(visibleIds);
                        }
                      }),
                child: Text(allSelected ? '取消全选' : '全选'),
              ),
              FilledButton.icon(
                key: const ValueKey('favorite-batch-move'),
                onPressed: _selected.isEmpty ? null : _batchMove,
                icon: const Icon(Icons.drive_file_move_outlined),
                label: const Text('移动到…'),
              ),
              OutlinedButton.icon(
                key: const ValueKey('favorite-batch-remove'),
                onPressed: _selected.isEmpty ? null : _batchRemove,
                icon: const Icon(Icons.bookmark_remove_outlined),
                label: const Text('取消收藏'),
              ),
              TextButton(
                key: const ValueKey('favorite-select-done'),
                onPressed: _exitSelecting,
                child: const Text('完成'),
              ),
            ],
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: widget.store,
    builder: (context, _) {
      final scope = widget.store.favoritesInFolder(widget.folderId);
      final sourceCounts = <String, int>{};
      for (final drama in scope) {
        sourceCounts[drama.source] = (sourceCounts[drama.source] ?? 0) + 1;
      }
      final sources = sourceCounts.keys.toList()
        ..sort(
          (a, b) => SourceSite.byId(a).name.compareTo(SourceSite.byId(b).name),
        );
      if (_source != null && !sourceCounts.containsKey(_source)) {
        _source = null;
      }
      final items = scope.where((drama) {
        if (_source != null && drama.source != _source) return false;
        if (!matchesDramaQuery(drama, _search.text)) return false;
        final state = widget.store.following(drama.id);
        return _filter.isEmpty ||
            (_filter == 'updates'
                ? (state?.newEpisodes ?? 0) > 0
                : state?.status.name == _filter);
      }).toList();
      final header = [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
          child: TextField(
            key: const ValueKey('favorites-search'),
            controller: _search,
            onChanged: (_) => setState(() {}),
            textInputAction: TextInputAction.search,
            decoration: InputDecoration(
              hintText: '搜索追剧',
              prefixIcon: const Icon(Icons.search_rounded),
              suffixIcon: _search.text.isEmpty
                  ? null
                  : IconButton(
                      tooltip: '清空搜索',
                      onPressed: () => setState(_search.clear),
                      icon: const Icon(Icons.close_rounded),
                    ),
            ),
          ),
        ),
        if (sources.length > 1)
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: Row(
              children: [
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: ChoiceChip(
                    key: const ValueKey('favorite-source-filter-all'),
                    label: Text('全部站源 · ${scope.length}'),
                    selected: _source == null,
                    onSelected: (_) => setState(() => _source = null),
                  ),
                ),
                for (final source in sources)
                  Padding(
                    padding: const EdgeInsets.only(right: 8),
                    child: ChoiceChip(
                      key: ValueKey('favorite-source-filter-$source'),
                      label: Text(
                        '${SourceSite.byId(source).name} · ${sourceCounts[source]}',
                      ),
                      selected: _source == source,
                      onSelected: (_) => setState(() => _source = source),
                    ),
                  ),
              ],
            ),
          ),
        SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
          child: Row(
            children: [
              for (final filter in [
                ('', '全部'),
                for (final status in FollowStatus.values)
                  (status.name, status.label),
                ('updates', '有更新'),
              ])
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: ChoiceChip(
                    key: ValueKey('follow-filter-${filter.$1}'),
                    label: Text(filter.$2),
                    selected: _filter == filter.$1,
                    onSelected: (_) => setState(() => _filter = filter.$1),
                  ),
                ),
            ],
          ),
        ),
      ];
      final empty = StatusPanel(
        title: scope.isEmpty ? '这个收藏夹还是空的' : '没有匹配的记录',
        message: scope.isEmpty ? '收藏时选择这个文件夹，或在全部收藏里批量移动过来。' : '可以更换搜索词或筛选条件。',
        icon: Icons.bookmark_border_rounded,
      );
      return PopScope(
        canPop: !_selecting,
        onPopInvokedWithResult: (didPop, _) {
          if (!didPop && _selecting) _exitSelecting();
        },
        child: Scaffold(
          appBar: AppBar(
            title: Text('$_title · ${scope.length}'),
            actions: [
              if (_selecting)
                TextButton(
                  key: const ValueKey('favorite-select-exit'),
                  onPressed: _exitSelecting,
                  child: const Text('完成'),
                )
              else
                TextButton.icon(
                  key: const ValueKey('favorite-select-entry'),
                  onPressed: scope.isEmpty ? null : () => _enterSelecting(),
                  icon: const Icon(Icons.checklist_rounded),
                  label: const Text('选择'),
                ),
            ],
          ),
          body: Column(
            children: [
              Expanded(
                child: _SavedGrid(
                  storageKey:
                      'favorites-${widget.folderId}-$_source-$_filter-${_search.text}',
                  header: header,
                  items: items,
                  empty: empty,
                  tileBuilder: (drama, focusNode, onFocus) => _savedTile(
                    context,
                    drama: drama,
                    repository: widget.repository,
                    store: widget.store,
                    focusNode: focusNode,
                    onFocus: onFocus,
                    selected: _selecting ? _selected.contains(drama.id) : null,
                    onTap: () =>
                        _selecting ? _toggle(drama) : widget.onOpen(drama),
                    onMore: () => _selecting ? _toggle(drama) : _actions(drama),
                    onLongPress: () =>
                        _selecting ? _toggle(drama) : _enterSelecting(drama),
                  ),
                ),
              ),
              if (_selecting) _selectionBar(items),
            ],
          ),
        ),
      );
    },
  );
}
