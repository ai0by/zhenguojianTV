import 'dart:async';

import 'package:flutter/foundation.dart';

import 'core_bridge.dart';
import 'local_store.dart';
import 'models.dart';
import 'source_status.dart';

class LibraryUpdater extends ChangeNotifier {
  LibraryUpdater(this.repository, this.store, {this.onCatalogChanged})
    : _epoch = store.profileEpoch;

  final AppRepository repository;
  final LocalStore store;
  final ValueChanged<String>? onCatalogChanged;
  final int _epoch;
  final _statuses = <String, SourceStatus>{};
  final _errors = <String, String>{};
  final _pending = <String>{};
  final _stopRequested = <String>{};
  final _revisions = <String, int>{};
  final _delivered = <String, String>{};
  Timer? _timer;
  Timer? _startup;
  bool _polling = false;
  bool _disposed = false;
  bool _dirty = false;
  int _ticks = 0;

  bool get _valid =>
      !_disposed && !store.locked && _epoch == store.profileEpoch;
  SourceStatus? status(String source) => _statuses[source];
  String error(String source) => _errors[source] ?? '';
  bool busy(String source) =>
      _pending.contains(source) || _statuses[source]?.running == true;

  void startWatching() {
    if (_timer != null || !repository.supportsSourceManagement || !_valid) {
      return;
    }
    // 0.9.3：首次轮询延后 1.5 秒再发。
    //
    // 以前 initState 里立刻 `refresh()`：对每个站源串行发一次原生
    // `sourceStatus`（每次一个 Isolate + 原生单锁），抢在首屏目录 / 分类
    // 请求前面把锁占住，是「打开 App 要等一会儿才出内容」的直接原因之一。
    _startup = Timer(const Duration(milliseconds: 1500), () {
      _startup = null;
      unawaited(refresh());
    });
    _timer = Timer.periodic(const Duration(seconds: 2), (_) {
      _ticks++;
      // 有任务在跑时保持 2 秒刷新进度；空闲时 30 秒一次就够（原来 10 秒）。
      if (_statuses.values.any((status) => status.running) || _ticks % 15 == 0) {
        unawaited(refresh());
      }
    });
  }

  void _notify() {
    _dirty = false;
    if (_valid) notifyListeners();
  }

  String _statusSignature(SourceStatus status) =>
      '${status.operation}|${status.running}|${status.stage}|${status.count}|'
      '${status.page}|${status.completed}|${status.total}|${status.added}|'
      '${status.error}|${status.storageError}|${status.startedAt}|'
      '${status.finishedAt}|${status.updatedAt}|${status.hasMore}|'
      '${status.retryAt}';

  void _accept(SourceStatus status, {bool submitted = false}) {
    if (!_valid || !store.allowsSource(status.source)) return;
    final previous = _statuses[status.source];
    if (previous == null ||
        _statusSignature(previous) != _statusSignature(status)) {
      _statuses[status.source] = status;
      _dirty = true;
    }
    if (_errors.remove(status.source) != null) _dirty = true;
    final revision =
        '${status.operation}|${status.startedAt}|${status.finishedAt}|'
        '${status.updatedAt}|${status.count}|${status.storageError}';
    if (!status.running &&
        (status.finishedAt != null || submitted) &&
        {
          'update',
          'more',
          'metadata',
          'vipMetadata',
          'retrySave',
        }.contains(status.operation) &&
        _delivered[status.source] != revision) {
      _delivered[status.source] = revision;
      onCatalogChanged?.call(status.source);
    }
  }

  Future<void> refresh() async {
    if (_polling || !_valid || !repository.supportsSourceManagement) return;
    _polling = true;
    try {
      for (final source in store.sources) {
        if (!_valid) return;
        final revision = _revisions[source.id] ?? 0;
        try {
          final status = await repository.sourceStatus(source.id);
          if (_valid && revision == (_revisions[source.id] ?? 0)) {
            _accept(status);
          }
        } catch (error) {
          if (_valid && revision == (_revisions[source.id] ?? 0)) {
            final message = error.toString();
            if (_errors[source.id] != message) {
              _errors[source.id] = message;
              _dirty = true;
            }
          }
        }
      }
    } finally {
      _polling = false;
      // 0.9.3：状态没变化就不通知。原来每轮轮询结束都无条件 `_notify()`，
      // `HomeScreen._updateChanged` 跟着无条件 `setState` 整页重建（空闲时
      // 每 10 秒一次，任务进行中每 2 秒一次），界面持续掉帧。
      if (_dirty) {
        _notify();
      }
    }
  }

  Future<void> update(Iterable<SourceSite> sources) async {
    if (!_valid || !repository.supportsSourceManagement) return;
    final selected = sources
        .map((source) => source.id)
        .toSet()
        .where((source) => store.allowsSource(source) && !busy(source))
        .toList();
    for (final source in selected) {
      _stopRequested.remove(source);
      _pending.add(source);
      _errors.remove(source);
      _revisions[source] = (_revisions[source] ?? 0) + 1;
    }
    _notify();
    try {
      for (final source in selected) {
        if (!_valid || !store.allowsSource(source)) break;
        try {
          if (_stopRequested.contains(source)) continue;
          final status = await repository.startSourceJob(source, 'update');
          _accept(status, submitted: true);
          if (_valid && _stopRequested.contains(source) && status.running) {
            _accept(await repository.cancelSourceJob(source));
          }
        } catch (error) {
          if (_valid) _errors[source] = error.toString();
        } finally {
          _pending.remove(source);
          _notify();
        }
      }
    } finally {
      _pending.removeAll(selected);
      _notify();
    }
  }

  Future<void> stop(Iterable<SourceSite> sources) async {
    final selected = sources.toList();
    if (!_valid) return;
    for (final source in selected) {
      if (store.allowsSource(source.id)) _stopRequested.add(source.id);
    }
    for (final source in selected) {
      if (!_valid) return;
      if (!store.allowsSource(source.id) ||
          _pending.contains(source.id) ||
          _statuses[source.id]?.running != true) {
        continue;
      }
      _pending.add(source.id);
      _revisions[source.id] = (_revisions[source.id] ?? 0) + 1;
      _notify();
      try {
        _accept(await repository.cancelSourceJob(source.id));
      } catch (error) {
        if (_valid) _errors[source.id] = error.toString();
      } finally {
        _pending.remove(source.id);
        _notify();
      }
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _timer?.cancel();
    _startup?.cancel();
    _startup = null;
    super.dispose();
  }
}
