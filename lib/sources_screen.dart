import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'core_bridge.dart';
import 'app_layout.dart';
import 'local_store.dart';
import 'models.dart';
import 'remote_widgets.dart';
import 'tv_dialogs.dart';
import 'source_status.dart';

String sourceTimestamp(DateTime? value) {
  if (value == null) return '尚无记录';
  final local = value.toLocal();
  String two(int number) => number.toString().padLeft(2, '0');
  return '${local.month}/${local.day} ${two(local.hour)}:${two(local.minute)}';
}

/// 分片大小文案（字节 → MB）。小片多留一位小数，免得几百 KB 显示成 0.0 MB。
String catalogShardSizeLabel(int bytes) {
  final mb = (bytes < 0 ? 0 : bytes) / 1048576;
  return '${mb.toStringAsFixed(mb >= 10 ? 1 : 2)} MB';
}

class SourcesScreen extends StatefulWidget {
  const SourcesScreen({
    super.key,
    required this.repository,
    required this.store,
    this.initialSource,
    this.drama,
  });

  final AppRepository repository;
  final LocalStore store;
  final String? initialSource;
  final Drama? drama;

  @override
  State<SourcesScreen> createState() => _SourcesScreenState();
}

class _SourcesScreenState extends State<SourcesScreen> {
  final _statuses = <String, SourceStatus>{};
  final _errors = <String, String>{};
  final _pending = <String>{};
  final _revisions = <String, int>{};
  final _expandedHealth = <String>{};
  Timer? _timer;
  bool _polling = false;
  int _ticks = 0;

  /// 是否正在"自动续批"更新（0.2.27）。
  ///
  /// 站源更新是分批进行的，一键更新时需要逐站源跑完所有批次。
  /// 该标记用于按钮禁用与进度文案（"正在自动继续更新…"）。
  bool _autoUpdating = false;

  /// 远端剧集快照的索引摘要（0.8.20）。
  ///
  /// 站源管理页现在承担"手动同步远端剧集"的入口，所以要把远端那份数据的
  /// 生成时间摆出来 —— 用户点按钮之前就该知道远端有多新、本机是不是已经吃过。
  CatalogSnapshotInfo? _snapshot;
  bool _snapshotBusy = false;

  /// 分片选择框正开着：框没关之前不许再发起一轮同步（模态框本就挡住
  /// 页面按钮，这里防的是同一入口被重复触发时叠两个框）。
  bool _selectingShards = false;
  String _snapshotError = '';
  CatalogSnapshotProgress? _snapshotProgress;
  Timer? _snapshotProgressTimer;

  /// 正在单独同步远端快照的站源（0.8.20）。
  ///
  /// 远端一份快照十几个站源、好几 MB，用户往往只想补某一个 —— 比如新开了
  /// 野果，没必要为了它把红果的两千多部重下一遍。
  final Set<String> _snapshotSyncing = <String>{};

  /// 同一时刻只允许一个同步在跑。
  ///
  /// 原生侧 `nativeSyncCatalogSnapshot` 会读改写快照状态文件，两个并发调用
  /// 互相覆盖会让"已同步站源"记错，下次又重下一遍。所以全量按钮和单站源
  /// 按钮共用这一个门。
  bool get _snapshotAnyBusy => _snapshotBusy || _snapshotSyncing.isNotEmpty;

  @override
  void initState() {
    super.initState();
    unawaited(_refresh());
    unawaited(_loadSnapshot());
    _timer = Timer.periodic(const Duration(seconds: 1), (_) {
      _ticks++;
      if (_statuses.values.any((status) => status.retryAt != null)) {
        setState(() {});
      }
      if (_ticks % 2 == 0 &&
          (_statuses.values.any((status) => status.running) ||
              _ticks % 10 == 0)) {
        unawaited(_refresh());
      }
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    _snapshotProgressTimer?.cancel();
    super.dispose();
  }

  Future<void> _refresh() async {
    if (_polling) return;
    _polling = true;
    final epoch = widget.store.profileEpoch;
    try {
      await Future.wait([
        for (final source in widget.store.allScopeSources)
          (() async {
            final revision = _revisions[source.id] ?? 0;
            try {
              final status = await widget.repository.sourceStatus(source.id);
              if (!mounted ||
                  epoch != widget.store.profileEpoch ||
                  revision != (_revisions[source.id] ?? 0)) {
                return;
              }
              setState(() {
                _statuses[source.id] = status;
                _errors.remove(source.id);
              });
            } catch (error) {
              if (mounted &&
                  epoch == widget.store.profileEpoch &&
                  revision == (_revisions[source.id] ?? 0)) {
                setState(() => _errors[source.id] = error.toString());
              }
            }
          })(),
      ]);
    } finally {
      _polling = false;
    }
  }

  Future<void> _run(SourceSite source, String operation) async {
    if (_pending.contains(source.id)) return;
    final epoch = widget.store.profileEpoch;
    setState(() {
      _pending.add(source.id);
      _errors.remove(source.id);
      _revisions[source.id] = (_revisions[source.id] ?? 0) + 1;
      if (operation == 'check' || operation == 'checkCatalog') {
        _expandedHealth.add(source.id);
      }
    });
    try {
      final status = operation == 'cancel'
          ? await widget.repository.cancelSourceJob(source.id)
          : await widget.repository.startSourceJob(
              source.id,
              operation,
              drama: source.id == widget.drama?.source ? widget.drama : null,
            );
      if (mounted && epoch == widget.store.profileEpoch) {
        setState(() => _statuses[source.id] = status);
      }
    } catch (error) {
      if (mounted && epoch == widget.store.profileEpoch) {
        setState(() => _errors[source.id] = error.toString());
      }
    } finally {
      if (mounted) setState(() => _pending.remove(source.id));
    }
  }

  /// 读一次远端快照索引（0.8.20）。
  ///
  /// 只拉几 KB 的 `index.json`，不下载任何站源文件，所以进页面就读一次没问题。
  /// 失败不弹窗：远端不通时按钮照样能点（点了会给出明确的失败提示）。
  Future<void> _loadSnapshot() async {
    if (!widget.repository.supportsSourceManagement) return;
    final epoch = widget.store.profileEpoch;
    try {
      final info = await widget.repository.catalogSnapshotInfo();
      if (!mounted || epoch != widget.store.profileEpoch) return;
      setState(() {
        _snapshot = info;
        _snapshotError = '';
      });
    } catch (error) {
      if (!mounted || epoch != widget.store.profileEpoch) return;
      setState(() => _snapshotError = '$error');
    }
  }

  /// 手动同步远端剧集快照（0.8.20）。
  ///
  /// 取代了 0.8.19 在首页 initState 和自动更新里"顺手拉一次"的行为：用户明确
  /// 要求改成手动。同步完通知一次首页整库重读缓存，站源卡片上的条数也跟着刷新。
  ///
  /// `only` 非空时只同步那一个站源 —— 传下去的 `catalogSources` 会与原生的
  /// 可用站源求交集，原生据此只下载这一份文件；其余站源已灌过的记录保留不变。
  ///
  /// 远端索引带分片（`shards`）时先弹分片选择框（默认全选），勾选结果以
  /// `catalogParts` 传下去；取消选择则整轮同步不跑。没有分片（旧原生 /
  /// 旧索引，或这次要同步的站源没有分片）走原来的整源流程，`parts` 为空
  /// 即契约里的"全部"。
  Future<void> _syncSnapshot({SourceSite? only, bool force = false}) async {
    if (_snapshotAnyBusy || _selectingShards) return;
    final epoch = widget.store.profileEpoch;
    final sources = only == null
        ? [for (final site in widget.store.sources) site.id]
        : [only.id];
    // 点同步时先重读一次远端索引：进页面时读的那份可能还没回来，
    // 也可能已过期（页面开着期间远端刚发布带分片的新索引），只用
    // 旧索引判定会明明有分片却不弹选择框、直接整源同步。读不到
    // 也不拦，照原流程走，同步本身会给出明确的失败提示。
    await _loadSnapshot();
    if (!mounted || epoch != widget.store.profileEpoch) return;
    if (_snapshotAnyBusy || _selectingShards) return;
    final sourceIds = sources.toSet();
    final seenShardKeys = <String>{};
    final shards = [
      for (final shard in _snapshot?.shards ?? const <CatalogSnapshotShard>[])
        if (sourceIds.contains(shard.source) && seenShardKeys.add(shard.key))
          shard,
    ];
    var parts = const <String>[];
    if (shards.isNotEmpty) {
      _selectingShards = true;
      try {
        final picked = await _pickCatalogShards(shards, only: only);
        if (picked == null) return; // 用户取消：不跑同步，也不报错。
        parts = picked;
      } finally {
        _selectingShards = false;
      }
      if (!mounted || epoch != widget.store.profileEpoch) return;
      if (_snapshotAnyBusy) return;
    }
    setState(() {
      if (only == null) {
        _snapshotBusy = true;
      } else {
        _snapshotSyncing.add(only.id);
      }
      _snapshotError = '';
      _snapshotProgress = null;
    });
    _snapshotProgressTimer?.cancel();
    _snapshotProgressTimer = Timer.periodic(
      const Duration(seconds: 1),
      (_) async {
        try {
          final progress = await widget.repository.catalogSnapshotProgress();
          if (mounted && _snapshotAnyBusy) {
            setState(() => _snapshotProgress = progress);
          }
        } catch (_) {}
      },
    );
    try {
      final result = await widget.repository.syncCatalogSnapshot(
        sources: sources,
        force: force,
        parts: parts,
      );
      if (!mounted || epoch != widget.store.profileEpoch) return;
      if (result.changed) {
        widget.repository.catalogUpdates.markSnapshotSynced();
      }
      await _loadSnapshot();
      if (!mounted || epoch != widget.store.profileEpoch) return;
      await _refresh();
      if (!mounted) return;
      final info = _snapshot;
      final String message;
      if (result.failed.isNotEmpty && result.updated.isEmpty) {
        // 全部失败：报具体原因，不再假装「没有新版本」。
        message = only == null
            ? '远端剧集同步失败：${result.failure}'
            : '「${only.name}」同步失败：${result.failure}';
      } else if (result.failed.isNotEmpty) {
        message =
            '已同步 ${result.updated.length} 个站源，'
            '${result.failed.length} 个失败：${result.failure}';
      } else if (only == null) {
        message = result.changed
            ? '已同步远端剧集：${info?.total ?? 0} 部'
            : '远端剧集已是最新';
      } else {
        message = result.changed
            ? '已同步「${only.name}」远端剧集'
            : '「${only.name}」远端剧集已是最新';
      }
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(SnackBar(content: Text(message)));
    } catch (error) {
      if (!mounted || epoch != widget.store.profileEpoch) return;
      setState(() => _snapshotError = '$error');
    } finally {
      _snapshotProgressTimer?.cancel();
      if (mounted) {
        setState(() {
          _snapshotProgress = null;
          if (only == null) {
            _snapshotBusy = false;
          } else {
            _snapshotSyncing.remove(only.id);
          }
        });
      }
    }
  }

  /// 分片选择框：按站源分组、默认全选，返回勾选的 `source/partId` 列表
  /// （保持索引里的顺序）；用户取消 / 按返回键时返回 null。
  ///
  /// 一片都不选时「确认同步」禁用 —— 契约里 `catalogParts` 为空表示
  /// 全部，把"全不选"传成空列表会被原生当成全量同步，正好反了。
  ///
  /// 电视端靠 [CheckboxListTile] 本身的焦点（方向键逐行移动、确定键
  /// 勾选），第一行 autofocus 让遥控器进框就有落点；底部合计与按钮
  /// 固定在 actions 区，不随列表滚动。
  Future<List<String>?> _pickCatalogShards(
    List<CatalogSnapshotShard> shards, {
    SourceSite? only,
  }) {
    final television = AppLayout.isTelevision(context);
    // 按站源分组，组与组内都保持索引顺序。
    final groups = <String, List<CatalogSnapshotShard>>{};
    for (final shard in shards) {
      groups.putIfAbsent(shard.source, () => []).add(shard);
    }
    final selected = {for (final shard in shards) shard.key};
    return showDialog<List<String>>(
      context: context,
      builder: (dialogContext) => StatefulBuilder(
        builder: (dialogContext, setDialogState) {
          final colors = Theme.of(dialogContext).colorScheme;
          var selectedCount = 0;
          var selectedBytes = 0;
          for (final shard in shards) {
            if (!selected.contains(shard.key)) continue;
            selectedCount++;
            selectedBytes += shard.size;
          }
          final firstShardKey = shards.first.key;
          return AlertDialog(
            insetPadding: EdgeInsets.symmetric(
              horizontal: television ? 72 : 24,
              vertical: 24,
            ),
            title: Text(
              only == null ? '选择要同步的分片' : '选择「${only.name}」要同步的分片',
              style: TextStyle(
                fontSize: television ? 22 : 18,
                fontWeight: FontWeight.w600,
              ),
            ),
            // 宽度给满 560（窄屏会被 insetPadding 钳到屏宽），不然
            // 内容多窄框就多窄，电视上只剩一窄条。
            content: SizedBox(
              width: 560,
              child: ConstrainedBox(
                constraints: BoxConstraints(
                  // 列表再长也不能把底部合计和按钮挤出屏幕：内容区封顶后
                  // 内部滚动，actions 始终可见。
                  maxHeight: MediaQuery.sizeOf(dialogContext).height * .62,
                ),
                child: SingleChildScrollView(
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      for (final group in groups.entries) ...[
                        Padding(
                          padding: const EdgeInsets.fromLTRB(4, 10, 4, 2),
                          child: Text(
                            _sourceName(group.key),
                            style: TextStyle(
                              fontSize: television ? 17 : 15,
                              fontWeight: FontWeight.w700,
                              color: colors.primary,
                            ),
                          ),
                        ),
                        for (final shard in group.value)
                          CheckboxListTile(
                            key: ValueKey('catalog-shard-${shard.key}'),
                            autofocus: shard.key == firstShardKey,
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 4,
                            ),
                            controlAffinity: ListTileControlAffinity.leading,
                            value: selected.contains(shard.key),
                            title: Text(
                              shard.displayLabel,
                              style: TextStyle(
                                fontSize: television ? 17 : 15,
                              ),
                            ),
                            subtitle: Text(
                              '${shard.count} 条 · '
                              '${catalogShardSizeLabel(shard.size)}'
                              '${shard.downloaded ? ' · 已下载' : ''}',
                              style: TextStyle(
                                fontSize: television ? 14 : 13,
                                color: colors.onSurfaceVariant,
                              ),
                            ),
                            onChanged: (value) => setDialogState(() {
                              if (value == true) {
                                selected.add(shard.key);
                              } else {
                                selected.remove(shard.key);
                              }
                            }),
                          ),
                      ],
                    ],
                  ),
                ),
              ),
            ),
            actionsAlignment: MainAxisAlignment.spaceBetween,
            actionsPadding: EdgeInsets.fromLTRB(
              16,
              4,
              16,
              television ? 16 : 8,
            ),
            actions: [
              Padding(
                padding: const EdgeInsets.only(left: 8),
                child: Text(
                  '已选 $selectedCount 片 · '
                  '合计 ${catalogShardSizeLabel(selectedBytes)}',
                  key: const ValueKey('catalog-shards-total'),
                  style: TextStyle(
                    fontSize: television ? 16 : 14,
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
              Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  TextButton(
                    key: const ValueKey('cancel-catalog-shards'),
                    onPressed: () => Navigator.pop(dialogContext),
                    child: const Text('取消'),
                  ),
                  const SizedBox(width: 8),
                  FilledButton(
                    key: const ValueKey('confirm-catalog-shards'),
                    onPressed: selected.isEmpty
                        ? null
                        : () => Navigator.pop(dialogContext, [
                            for (final shard in shards)
                              if (selected.contains(shard.key)) shard.key,
                          ]),
                    child: const Text('确认同步'),
                  ),
                ],
              ),
            ],
          );
        },
      ),
    );
  }

  /// 一键更新全部站源（0.2.27：改为**自动续批**）。
  ///
  /// 用户真机反馈第 3 条："分批更新应该自动继续而不是手动继续"。
  ///
  /// 实现方式（串行，用户确认）：
  /// - 逐个站源依次发起 `update` 作业（原生层对站源任务本身有串行保护）；
  /// - 等该站源当前作业结束后，若原生仍报告"还有更多未完成"（`hasMore`）
  ///   或进度未走完，则**自动再发一轮**，直到该站源更新完成为止；
  /// - 全部站源处理完后退出。
  ///
  /// 同时用 `_autoUpdateSources` 标记"正在自动续批"，用于按钮禁用与文案。
  Future<void> _updateAll() async {
    if (_autoUpdating) return;
    final sources = widget.store.sources.toList();
    if (sources.isEmpty) return;
    setState(() => _autoUpdating = true);
    try {
      for (final source in sources) {
        await _runToCompletion(source);
      }
    } finally {
      if (mounted) setState(() => _autoUpdating = false);
    }
  }

  /// 对单个站源反复发起 `update`，直到原生报告不再有未完成内容。
  Future<void> _runToCompletion(SourceSite source) async {
    // 最多轮数兜底，避免极端情况下无限循环（每轮原生最多 10 分钟）。
    const maxRounds = 60;
    for (var round = 0; round < maxRounds; round++) {
      if (!mounted) return;
      final epoch = widget.store.profileEpoch;
      await _run(source, 'update');
      // 等待该站源作业真正结束（_run 只负责发起，作业在后台跑）。
      final finished = await _waitSourceIdle(source, epoch);
      if (!finished) return; // 用户离开/切换用户：停止续批
      if (epoch != widget.store.profileEpoch) return;
      final status = _statuses[source.id];
      if (status == null) return;
      // 原生报告还有更多历史分页未加载 → 继续下一轮。
      if (status.hasMore) continue;
      return;
    }
  }

  /// 轮询等待某站源作业结束。
  ///
  /// 返回 false 表示组件已销毁或用户已切换，调用方应终止续批。
  Future<bool> _waitSourceIdle(SourceSite source, int epoch) async {
    // 先轮询直到"运行中"（避免作业刚发起还没进入 running 就被判定为空闲）。
    var seenRunning = false;
    for (var i = 0; i < 1200; i++) {
      if (!mounted || epoch != widget.store.profileEpoch) return false;
      await _refresh();
      if (!mounted || epoch != widget.store.profileEpoch) return false;
      final status = _statuses[source.id];
      final running = status?.running == true || _pending.contains(source.id);
      if (running) {
        seenRunning = true;
      } else if (seenRunning) {
        return true;
      } else if (i > 5) {
        // 6 秒内都没进入 running，认为本轮已直接结束。
        return true;
      }
      await Future<void>.delayed(const Duration(milliseconds: 1000));
    }
    return true;
  }

  /// 当前正在更新的站源数量，用于按钮上的进度提示。
  int get _runningCount => widget.store.allScopeSources
      .where(
        (source) =>
            _pending.contains(source.id) ||
            _statuses[source.id]?.running == true,
      )
      .length;

  Future<void> _copy(SourceSite source, SourceStatus status) async {
    final text = StringBuffer('${source.name}\n');
    text.writeln(
      '缓存 ${status.count} 部，更新 ${sourceTimestamp(status.updatedAt)}',
    );
    final health = status.health;
    if (health != null) {
      text.writeln('${health.label} · ${sourceTimestamp(health.checkedAt)}');
      if (health.sample.isNotEmpty) text.writeln('检测剧集：${health.sample}');
      for (final step in health.steps) {
        text.writeln('${step.name}：${step.message}');
        text.writeln(
          '${step.host} HTTP ${step.httpStatus} · ${step.elapsedMs} ms',
        );
        if (step.cfRay.isNotEmpty) text.writeln('CF Ray: ${step.cfRay}');
      }
    }
    if (status.error.isNotEmpty) text.writeln(status.error);
    if (status.storageError.isNotEmpty) text.writeln(status.storageError);
    await Clipboard.setData(ClipboardData(text: text.toString()));
    if (mounted) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('诊断信息已复制')));
    }
  }

  void _toggleHealth(String sourceId) {
    setState(() {
      if (!_expandedHealth.remove(sourceId)) _expandedHealth.add(sourceId);
    });
  }

  /// 切换该站源是否展示。隐藏后自动更新、全部更新、远程快照同步以及
  /// 首页 / 搜索入口都不会再带上它；历史记录与已下载内容照常能播。
  Future<void> _toggleDisplay(SourceSite source) async {
    final visible = !widget.store.isSourceVisible(source.id);
    final epoch = widget.store.profileEpoch;
    try {
      await widget.store.setSourceVisible(source.id, visible);
      if (!visible && widget.store.multiSources.contains(source.id)) {
        await widget.store.setMultiSources(
          widget.store.multiSources.where((id) => id != source.id).toList(),
        );
      }
      if (!mounted || epoch != widget.store.profileEpoch) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            visible ? '已展示「${source.name}」' : '已隐藏「${source.name}」，不再自动更新',
          ),
        ),
      );
    } catch (error) {
      if (mounted && epoch == widget.store.profileEpoch) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('设置失败：$error')),
        );
      }
    }
  }

  /// 电视端的操作按钮：带焦点环、放大、外发光，遥控器停上去一眼可见。
  ///
  /// 手机上沿用 Material 按钮（触屏更贴合系统风格，也让既有测试继续有效）。
  Widget _tvAction({
    required Key key,
    required String label,
    required IconData icon,
    required VoidCallback? onPressed,
    bool filled = false,
    bool autofocus = false,
  }) {
    final colors = Theme.of(context).colorScheme;
    final enabled = onPressed != null;
    final foreground = enabled
        ? (filled ? colors.onPrimary : colors.onSurface)
        : colors.onSurfaceVariant.withValues(alpha: .5);
    return RemoteTarget(
      key: key,
      onPressed: onPressed,
      autofocus: autofocus,
      label: label,
      child: Container(
        height: 48,
        padding: const EdgeInsets.symmetric(horizontal: 16),
        decoration: BoxDecoration(
          color: filled && enabled
              ? colors.primary
              : colors.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(12),
          border: filled
              ? null
              : Border.all(color: colors.outlineVariant, width: 1),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 20, color: foreground),
            const SizedBox(width: 8),
            Text(
              label,
              style: TextStyle(
                fontSize: 16,
                fontWeight: FontWeight.w600,
                color: foreground,
              ),
            ),
          ],
        ),
      ),
    );
  }

  /// TV 上「更多操作」：用居中对话框代替 PopupMenuButton。
  Future<void> _openMoreActions(SourceSite source, SourceStatus? status) async {
    final options = <(String, String, bool)>[
      ('more', '继续加载一页', status?.hasMore ?? true),
      ('metadata', '补齐资料', true),
      if (source.id == 'huangdou')
        (
          'vipMetadata',
          '补齐 VIP 资料（${status?.unknownVip ?? 0} 部）',
          (status?.unknownVip ?? 0) > 0,
        ),
      ('checkCatalog', '仅检测目录', true),
      ('clearLocal', '清除本机数据（剧库 / 详情 / 预缓存 / 封面）', true),
    ];
    final picked = await showDialog<String>(
      context: context,
      barrierColor: Colors.black.withValues(alpha: .66),
      builder: (dialogContext) => Dialog(
        backgroundColor: Colors.transparent,
        elevation: 0,
        insetPadding: const EdgeInsets.symmetric(horizontal: 48, vertical: 32),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 560),
          child: RemoteOptionSheet(
            title: '${source.name} · 更多操作',
            options: options,
            keyPrefix: 'more-option',
          ),
        ),
      ),
    );
    if (picked == null || !mounted) return;
    if (picked == 'clearLocal') {
      await _clearSourceData(source);
      return;
    }
    await _run(source, picked);
  }

  /// 清除该站源的本机数据（0.8.36）。
  ///
  /// 先确认再清：清掉后本机要重新抓目录，如果网络不通，这一站会短暂空白。
  /// 已下载视频、历史、收藏和播放进度都不动。
  Future<void> _clearSourceData(SourceSite source) async {
    final confirmed = await showTvConfirmDialog(
      context,
      title: '清除「${source.name}」本机数据？',
      message:
          '会删除这一站的剧库缓存、详情缓存、播放预缓存和封面缓存，已下载视频与观看记录保留。'
          '清完后需要重新联网加载。',
      confirmLabel: '清除',
    );
    if (!confirmed || !mounted) return;
    final epoch = widget.store.profileEpoch;
    setState(() => _errors.remove(source.id));
    try {
      final result = await widget.repository.clearSourceLocalData(source.id);
      if (!mounted || epoch != widget.store.profileEpoch) return;
      widget.repository.catalogUpdates.markSnapshotSynced();
      _statuses.remove(source.id);
      setState(() {});
      await _loadSnapshot();
      if (!mounted || epoch != widget.store.profileEpoch) return;
      await _refresh();
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text('已清除「${source.name}」：${result.summary}'),
        ),
      );
    } catch (error) {
      if (mounted && epoch == widget.store.profileEpoch) {
        setState(() => _errors[source.id] = '$error');
      }
    }
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: widget.store,
    builder: (context, _) {
      final television = AppLayout.isTelevision(context);
      // 站源管理要能重新打开已设为「不展示」的站源，所以这里列作用域内全集；
      // 展示侧与自动更新走 `store.sources`（已过滤隐藏源）。
      final sources = widget.store.allScopeSources.toList()
        ..sort((a, b) {
          final aRank = a.id == widget.initialSource
              ? 0
              : (widget.store.isSourceVisible(a.id) ? 1 : 2);
          final bRank = b.id == widget.initialSource
              ? 0
              : (widget.store.isSourceVisible(b.id) ? 1 : 2);
          return aRank.compareTo(bRank);
        });
      return Scaffold(
        appBar: AppBar(
          automaticallyImplyLeading: !television,
          title: const Text('站源管理'),
        ),
        body: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 960),
            child: RefreshIndicator(
              onRefresh: _refresh,
              child: ListView(
                padding: const EdgeInsets.all(16),
                children: [
                  const Padding(
                    padding: EdgeInsets.only(bottom: 16),
                    child: Text(
                      '各站源可分别更新和检测。更新会查找新剧、继续加载一页历史内容，并分批补齐资料；离开此页后任务继续。'
                      '「同步远程数据源」会拉取仓库里由服务器统一抓好的剧库（不再自动同步）。'
                      '可逐个选择「不展示」：不展示的站源不会出现在首页与搜索中，也不参与自动更新及同步。',
                    ),
                  ),
                  // 一键全部更新 + 手动同步远端剧集（0.8.20）。
                  if (sources.isNotEmpty &&
                      widget.repository.supportsSourceManagement)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 16),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          // 两个按钮都可能很长，窄屏 / 大字号下用 Wrap 换行，
                          // 不要塞进 Row —— 一行放不下会直接溢出。
                          Wrap(
                            spacing: 12,
                            runSpacing: 10,
                            crossAxisAlignment: WrapCrossAlignment.center,
                            children: [
                              // TV 上用带焦点环的 RemoteTarget，手机沿用 Material 按钮。
                              if (television)
                                _tvAction(
                                  key: const ValueKey('update-all-sources'),
                                  label: '全部更新',
                                  icon: Icons.sync_rounded,
                                  filled: true,
                                  onPressed: _runningCount > 0 || _autoUpdating
                                      ? null
                                      : _updateAll,
                                )
                              else
                                FilledButton.icon(
                                  key: const ValueKey('update-all-sources'),
                                  onPressed:
                                      _runningCount > 0 || _autoUpdating
                                      ? null
                                      : _updateAll,
                                  icon: const Icon(Icons.sync_rounded),
                                  label: const Text('全部更新'),
                                ),
                              if (television)
                                _tvAction(
                                  key: const ValueKey('sync-catalog-snapshot'),
                                  label: _snapshotBusy
                                      ? '同步中…'
                                      : '同步远程数据源',
                                  icon: Icons.cloud_download_outlined,
                                  onPressed: _snapshotAnyBusy
                                      ? null
                                      : () => _syncSnapshot(),
                                )
                              else
                                OutlinedButton.icon(
                                  key: const ValueKey('sync-catalog-snapshot'),
                                  onPressed: _snapshotAnyBusy
                                      ? null
                                      : () => _syncSnapshot(),
                                  icon: _snapshotBusy
                                      ? const SizedBox(
                                          width: 18,
                                          height: 18,
                                          child: CircularProgressIndicator(
                                            strokeWidth: 2,
                                          ),
                                        )
                                      : const Icon(Icons.cloud_download_outlined),
                                  label: Text(
                                    _snapshotBusy ? '同步中…' : '同步远程数据源',
                                  ),
                                ),
                              if (television)
                                _tvAction(
                                  key: const ValueKey(
                                    'force-sync-catalog-snapshot',
                                  ),
                                  label: '强制重新同步',
                                  icon: Icons.restart_alt_rounded,
                                  onPressed: _snapshotAnyBusy
                                      ? null
                                      : () => _syncSnapshot(force: true),
                                )
                              else
                                TextButton.icon(
                                  key: const ValueKey(
                                    'force-sync-catalog-snapshot',
                                  ),
                                  onPressed: _snapshotAnyBusy
                                      ? null
                                      : () => _syncSnapshot(force: true),
                                  icon: const Icon(Icons.restart_alt_rounded),
                                  label: const Text('强制重新同步'),
                                ),
                            ],
                          ),
                          const SizedBox(height: 10),
                          Text(
                            _autoUpdating
                                ? '正在自动继续更新（分批进行，请勿离开）…'
                                : _runningCount > 0
                                ? '正在更新 $_runningCount / ${sources.length} 个站源…'
                                : '共 ${sources.length} 个站源，可一键依次更新',
                            style: television
                                ? const TextStyle(fontSize: 15)
                                : Theme.of(context).textTheme.bodySmall,
                          ),
                          const SizedBox(height: 4),
                          _snapshotLine(television),
                        ],
                      ),
                    ),
                  if (sources.isEmpty)
                    const Padding(
                      padding: EdgeInsets.all(24),
                      child: Text('当前用户没有可用站源'),
                    ),
                  // 0.8.36：黄果三入口已拆成独立站源，所有站源统一平铺卡片，
                  // 不再有多入口分组标题与嵌套卡片。
                  for (final group in SourceGroup.fromSources(sources))
                    for (final source in group.sources)
                      _sourceCard(source, television: television),
                ],
              ),
            ),
          ),
        ),
      );
    },
  );

  /// 站源 id → 显示名（找不到就原样返回 id）。
  String _sourceName(String id) {
    for (final site in widget.store.allScopeSources) {
      if (site.id == id) return site.name;
    }
    return id;
  }

  /// 远端剧集快照那一行说明（0.8.20）。
  ///
  /// 用户要求"要给出提示，远端站源数据同步时间"，所以这里必须始终有一行字：
  /// 读到了就写远端生成时间 + 站源数 + 总条数 + 本机是否已同步，
  /// 读不到就明确写"尚未读取 / 读取失败"，而不是留一片空白。
  Widget _snapshotLine(bool television) {
    final colors = Theme.of(context).colorScheme;
    final info = _snapshot;
    final String text;
    if (_snapshotAnyBusy) {
      final progress = _snapshotProgress;
      final detail = progress != null && progress.total > 0
          ? '（${progress.done}/${progress.total} 个站源'
                '${progress.bytes > 0 ? '，已下载 ${(progress.bytes / 1048576).toStringAsFixed(1)} MB' : ''}）'
          : '';
      text = _snapshotSyncing.isEmpty
          ? '正在同步远端剧集$detail，请稍候…'
          : '正在同步「${_snapshotSyncing.map(_sourceName).join('、')}」的远端剧集$detail…';
    } else if (_snapshotError.isNotEmpty) {
      text = '远端剧集读取失败：$_snapshotError';
    } else if (info == null) {
      text = '远端站源数据：尚未读取';
    } else if (info.generatedAt == null) {
      text = '远端站源数据：还没有可用的快照';
    } else {
      final state = info.upToDate ? '本机已同步' : '本机有新版本可同步';
      text =
          '远端站源数据：${sourceTimestamp(info.generatedAt)} · '
          '${info.sourceCount} 个站源 / ${info.total} 部 · $state'
          '${info.route.isEmpty ? '' : ' · ${info.route} 线路'}';
    }
    final failed = _snapshotError.isNotEmpty;
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(
          Icons.cloud_outlined,
          size: television ? 20 : 15,
          color: failed ? colors.error : colors.onSurfaceVariant,
        ),
        const SizedBox(width: 6),
        Expanded(
          child: Text(
            text,
            style: TextStyle(
              fontSize: television ? 15 : 12,
              color: failed ? colors.error : colors.onSurfaceVariant,
            ),
          ),
        ),
      ],
    );
  }

  Widget _sourceCard(SourceSite source, {required bool television}) {
    final status = _statuses[source.id];
    final pending = _pending.contains(source.id);
    final busy = pending || status?.running == true;
    final seconds = status?.retrySeconds ?? 0;
    final enabled =
        !busy && seconds == 0 && widget.repository.supportsSourceManagement;
    final error = _errors[source.id] ?? status?.error ?? '';
    final health = status?.health;
    final healthExpanded = _expandedHealth.contains(source.id);
    final colors = Theme.of(context).colorScheme;
    // 远端快照里有没有这个站源、有多少部（0.8.20）。
    // 只有远端真的有这份文件时才给"同步远端"按钮 —— 境外 runner 抓不到的
    // 花果 / 网果 / 发果本来就不在 index.json 里，给按钮只会点了报错。
    final remoteCount = _snapshot?.counts[source.id];
    final syncingThis = _snapshotSyncing.contains(source.id);
    final shown = widget.store.isSourceVisible(source.id);
    return Card(
      key: ValueKey('source-${source.id}'),
      margin: const EdgeInsets.only(bottom: 16),
      child: Padding(
        padding: EdgeInsets.all(television ? 20 : 16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(
                  Icons.dns_outlined,
                  size: television ? 28 : 24,
                  color: colors.primary,
                ),
                SizedBox(width: television ? 14 : 12),
                Expanded(
                  child: Text(
                    source.name,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: Theme.of(context).textTheme.titleLarge?.copyWith(
                      fontSize: television ? 24 : null,
                    ),
                  ),
                ),
                if (!shown)
                  Text(
                    '不展示',
                    style: TextStyle(
                      fontSize: television ? 15 : 12,
                      color: colors.onSurfaceVariant,
                    ),
                  ),
                if (!shown) const SizedBox(width: 8),
                Text(
                  '${status?.count ?? 0} 部',
                  style: TextStyle(
                    fontSize: television ? 18 : null,
                    color: colors.onSurfaceVariant,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              '最近更新：${sourceTimestamp(status?.updatedAt)}',
              style: TextStyle(fontSize: television ? 16 : null),
            ),
            if (status != null && status.count > 0)
              Text(
                '已加载至第 ${status.page} 页${status.hasMore ? ' · 可继续加载' : ' · 当前分页已加载完'}',
                style: TextStyle(fontSize: television ? 16 : null),
              ),
            if (remoteCount != null)
              Text(
                '远端快照：$remoteCount 部',
                style: TextStyle(
                  fontSize: television ? 16 : null,
                  color: colors.onSurfaceVariant,
                ),
              ),
            const SizedBox(height: 12),
            if (television)
              Wrap(
                spacing: 12,
                runSpacing: 10,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  _tvAction(
                    key: ValueKey('toggle-display-${source.id}'),
                    label: shown ? '不展示' : '展示',
                    icon: shown
                        ? Icons.visibility_off_outlined
                        : Icons.visibility_outlined,
                    filled: !shown,
                    onPressed: () => _toggleDisplay(source),
                  ),
                  if (shown) ...[
                    _tvAction(
                      key: ValueKey('update-${source.id}'),
                      label: '更新',
                      icon: Icons.sync_rounded,
                      filled: true,
                      onPressed: enabled ? () => _run(source, 'update') : null,
                    ),
                    if (remoteCount != null)
                      _tvAction(
                        key: ValueKey('sync-snapshot-${source.id}'),
                        label: syncingThis ? '同步中…' : '同步远端',
                        icon: Icons.cloud_download_outlined,
                        onPressed: _snapshotAnyBusy
                            ? null
                            : () => _syncSnapshot(only: source),
                      ),
                    _tvAction(
                      key: ValueKey('check-${source.id}'),
                      label: '检测连接与播放',
                      icon: Icons.network_check,
                      onPressed: enabled ? () => _run(source, 'check') : null,
                    ),
                    if (status?.running == true)
                      _tvAction(
                        key: ValueKey('stop-${source.id}'),
                        label: '停止',
                        icon: Icons.stop_circle_outlined,
                        onPressed: pending
                            ? null
                            : () => _run(source, 'cancel'),
                      ),
                    // TV 上 PopupMenuButton 的弹出菜单很难用遥控器操作
                    // （无焦点环、贴边），改为打开一个可聚焦的居中对话框。
                    _tvAction(
                      key: ValueKey('more-${source.id}'),
                      label: '更多',
                      icon: Icons.more_horiz_rounded,
                      onPressed: enabled
                          ? () => _openMoreActions(source, status)
                          : null,
                    ),
                  ],
                ],
              )
            else
              Wrap(
                spacing: 10,
                runSpacing: 8,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  OutlinedButton.icon(
                    key: ValueKey('toggle-display-${source.id}'),
                    onPressed: () => _toggleDisplay(source),
                    icon: Icon(
                      shown
                          ? Icons.visibility_off_outlined
                          : Icons.visibility_outlined,
                    ),
                    label: Text(shown ? '不展示' : '展示'),
                  ),
                  if (shown) ...[
                    FilledButton.icon(
                      key: ValueKey('update-${source.id}'),
                      onPressed: enabled ? () => _run(source, 'update') : null,
                      icon: const Icon(Icons.sync_rounded),
                      label: const Text('更新'),
                    ),
                    if (remoteCount != null)
                      OutlinedButton.icon(
                        key: ValueKey('sync-snapshot-${source.id}'),
                        onPressed: _snapshotAnyBusy
                            ? null
                            : () => _syncSnapshot(only: source),
                        icon: syncingThis
                            ? const SizedBox(
                                width: 18,
                                height: 18,
                                child: CircularProgressIndicator(strokeWidth: 2),
                              )
                            : const Icon(Icons.cloud_download_outlined),
                        label: Text(syncingThis ? '同步中…' : '同步远端'),
                      ),
                    OutlinedButton.icon(
                      key: ValueKey('check-${source.id}'),
                      onPressed: enabled ? () => _run(source, 'check') : null,
                      icon: const Icon(Icons.network_check),
                      label: const Text('检测连接与播放'),
                    ),
                    if (status?.running == true)
                      TextButton(
                        onPressed: pending
                            ? null
                            : () => _run(source, 'cancel'),
                        child: const Text('停止'),
                      ),
                    PopupMenuButton<String>(
                      tooltip: '${source.name}更多操作',
                      enabled: enabled,
                      onSelected: (operation) async {
                        if (operation == 'clearLocal') {
                          await _clearSourceData(source);
                          return;
                        }
                        await _run(source, operation);
                      },
                      itemBuilder: (_) => [
                        PopupMenuItem(
                          value: 'more',
                          enabled: status?.hasMore ?? true,
                          child: const Text('继续加载一页'),
                        ),
                        const PopupMenuItem(
                          value: 'metadata',
                          child: Text('补齐资料'),
                        ),
                        if (source.id == 'huangdou')
                          PopupMenuItem(
                            value: 'vipMetadata',
                            enabled: (status?.unknownVip ?? 0) > 0,
                            child: Text(
                              '补齐 VIP 资料（${status?.unknownVip ?? 0} 部）',
                            ),
                          ),
                        const PopupMenuItem(
                          value: 'checkCatalog',
                          child: Text('仅检测目录'),
                        ),
                        const PopupMenuItem(
                          value: 'clearLocal',
                          child: Text('清除本机数据'),
                        ),
                      ],
                    ),
                  ],
                ],
              ),
            if (!shown)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  '已设为不展示：不出现在首页与搜索，也不参与自动更新',
                  style: TextStyle(
                    fontSize: television ? 14 : 12,
                    color: colors.onSurfaceVariant,
                  ),
                ),
              ),
            if (busy) ...[
              const SizedBox(height: 12),
              LinearProgressIndicator(
                value: status != null && status.total > 0
                    ? (status.completed / status.total).clamp(0, 1)
                    : null,
              ),
              const SizedBox(height: 8),
              Text(
                '${status?.stage ?? '准备中'}${(status?.total ?? 0) > 0 ? ' · ${status!.completed}/${status.total}' : ''}',
              ),
            ] else if (status != null && status.stage.isNotEmpty) ...[
              const SizedBox(height: 12),
              Text(
                '${status.stage}${status.added > 0 ? ' · 新增 ${status.added} 部' : ''}',
              ),
            ],
            if (seconds > 0)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  '请在 $seconds 秒后重试',
                  style: TextStyle(color: colors.error),
                ),
              ),
            if (error.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: SelectableText(
                  error,
                  style: TextStyle(color: colors.error),
                ),
              ),
            if (status != null && status.storageError.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      status.storageError,
                      style: TextStyle(color: colors.error),
                    ),
                    if (television)
                      Padding(
                        padding: const EdgeInsets.only(top: 4),
                        child: _tvAction(
                          key: ValueKey('save-${source.id}'),
                          label: '重试保存',
                          icon: Icons.save_outlined,
                          onPressed:
                              !busy &&
                                  widget.repository.supportsSourceManagement
                              ? () => _run(source, 'retrySave')
                              : null,
                        ),
                      )
                    else
                      TextButton.icon(
                        key: ValueKey('save-${source.id}'),
                        onPressed:
                            !busy && widget.repository.supportsSourceManagement
                            ? () => _run(source, 'retrySave')
                            : null,
                        icon: const Icon(Icons.save_outlined),
                        label: const Text('重试保存'),
                      ),
                  ],
                ),
              ),
            if (health != null) ...[
              const Divider(height: 28),
              if (television)
                Row(
                  children: [
                    Expanded(
                      child: RemoteTarget(
                        key: ValueKey('health-toggle-${source.id}'),
                        onPressed: () => _toggleHealth(source.id),
                        label:
                            '检测详情，${health.label}，${healthExpanded ? '已展开' : '已收起'}',
                        child: Container(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 16,
                            vertical: 12,
                          ),
                          decoration: BoxDecoration(
                            color: colors.surfaceContainerHighest,
                            borderRadius: BorderRadius.circular(12),
                            border: Border.all(
                              color: colors.outlineVariant,
                              width: 1,
                            ),
                          ),
                          child: Row(
                            children: [
                              Expanded(
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    Text(
                                      health.label,
                                      style: const TextStyle(
                                        fontSize: 17,
                                        fontWeight: FontWeight.w600,
                                      ),
                                    ),
                                    Text(
                                      sourceTimestamp(health.checkedAt),
                                      style: TextStyle(
                                        fontSize: 13,
                                        color: colors.onSurfaceVariant,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                              const SizedBox(width: 8),
                              Icon(
                                healthExpanded
                                    ? Icons.expand_less_rounded
                                    : Icons.expand_more_rounded,
                                size: 26,
                              ),
                            ],
                          ),
                        ),
                      ),
                    ),
                    const SizedBox(width: 12),
                    _tvAction(
                      key: ValueKey('copy-${source.id}'),
                      label: '复制',
                      icon: Icons.copy_rounded,
                      onPressed: () => _copy(source, status!),
                    ),
                  ],
                )
              else
                Row(
                  children: [
                    Expanded(
                      child: Semantics(
                        expanded: healthExpanded,
                        child: Tooltip(
                          message: healthExpanded ? '收起检测详情' : '展开检测详情',
                          child: TextButton(
                            key: ValueKey('health-toggle-${source.id}'),
                            onPressed: () => _toggleHealth(source.id),
                            style: TextButton.styleFrom(
                              foregroundColor: colors.onSurface,
                              padding: const EdgeInsets.symmetric(
                                horizontal: 4,
                                vertical: 8,
                              ),
                            ),
                            child: Row(
                              children: [
                                Expanded(
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    children: [
                                      Text(health.label),
                                      Text(
                                        sourceTimestamp(health.checkedAt),
                                        style: Theme.of(
                                          context,
                                        ).textTheme.bodySmall,
                                      ),
                                    ],
                                  ),
                                ),
                                const SizedBox(width: 8),
                                Icon(
                                  healthExpanded
                                      ? Icons.expand_less_rounded
                                      : Icons.expand_more_rounded,
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                    IconButton(
                      tooltip: '复制诊断信息',
                      onPressed: () => _copy(source, status!),
                      icon: const Icon(Icons.copy_rounded),
                    ),
                  ],
                ),
              if (healthExpanded) ...[
                if (health.sample.isNotEmpty) Text('检测剧集：${health.sample}'),
                for (final step in health.steps)
                  Padding(
                    padding: const EdgeInsets.only(top: 10),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(
                          step.state == 'ok'
                              ? Icons.check_circle_outline
                              : Icons.error_outline,
                          size: 20,
                          color: step.state == 'ok'
                              ? colors.primary
                              : colors.error,
                        ),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text('${step.name}：${step.message}'),
                              if (step.host.isNotEmpty || step.httpStatus > 0)
                                Text(
                                  '${step.host}${step.httpStatus > 0 ? ' · HTTP ${step.httpStatus}' : ''} · ${step.elapsedMs} ms',
                                  style: Theme.of(context).textTheme.bodySmall,
                                ),
                            ],
                          ),
                        ),
                      ],
                    ),
                  ),
              ],
            ] else ...[
              const SizedBox(height: 12),
              const Text('尚未检测连接'),
            ],
          ],
        ),
      ),
    );
  }
}

class SourceDiagnosticsButton extends StatelessWidget {
  const SourceDiagnosticsButton({
    super.key,
    required this.repository,
    required this.store,
    required this.drama,
  });
  final AppRepository repository;
  final LocalStore store;
  final Drama drama;

  @override
  Widget build(BuildContext context) => TextButton.icon(
    onPressed: () => Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => SourcesScreen(
          repository: repository,
          store: store,
          initialSource: drama.source,
          drama: drama,
        ),
      ),
    ),
    icon: const Icon(Icons.network_check),
    label: const Text('站源诊断'),
  );
}
