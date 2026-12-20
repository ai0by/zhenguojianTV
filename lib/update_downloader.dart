import 'dart:async';
import 'dart:io';
import 'dart:math' as math;

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:path_provider/path_provider.dart';

import 'updater.dart';

class UpdateDownloader extends ChangeNotifier {
  UpdateDownloader._();

  /// 全局唯一实例：下载不跟着任何页面的生命周期走。
  static final UpdateDownloader instance = UpdateDownloader._();

  static const workerCount = 4;
  static const shardCount = workerCount;

  static const _targetChunkCount = 48;
  static const _minChunkBytes = 1 << 20;
  static const _maxChunkBytes = 2 << 20;
  static const _probeMinBytes = 256 << 10;
  static const _probeMaxBytes = 1 << 20;
  static const _probeSustained = Duration(milliseconds: 700);
  static const _probeSlowSampleAfter = Duration(milliseconds: 2500);
  static const _probeSlowSampleBytes = 64 << 10;
  static const _probeTimeout = Duration(seconds: 7);
  static const _connectTimeout = Duration(seconds: 10);
  static const _stallTimeout = Duration(seconds: 6);
  static const _speedWindow = Duration(seconds: 5);
  static const _flushBytes = 256 << 10;
  static const _flushInterval = Duration(milliseconds: 500);
  static const _verifyFlushBytes = 4 << 20;
  static const _downloadProgressShare = 0.95;

  UpdateDownloadStage stage = UpdateDownloadStage.idle;
  String version = '';
  UpdateAsset? asset;
  File? file;
  String error = '';
  String mirror = '';
  int received = 0;
  int total = 0;
  int bytesPerSecond = 0;

  int _generation = 0;
  bool _cancelled = false;
  double _verifyFraction = 0;
  DateTime _lastNotify = DateTime.fromMillisecondsSinceEpoch(0);
  _Session? _activeSession;
  Timer? _speedTimer;
  int _speedBase = 0;
  DateTime _speedAt = DateTime.fromMillisecondsSinceEpoch(0);

  bool get busy =>
      stage == UpdateDownloadStage.probing ||
      stage == UpdateDownloadStage.downloading ||
      stage == UpdateDownloadStage.verifying;

  double get progress => progressFor(
    stage: stage,
    received: received,
    total: total,
    verifyFraction: _verifyFraction,
  );

  @visibleForTesting
  static double progressFor({
    required UpdateDownloadStage stage,
    required int received,
    required int total,
    required double verifyFraction,
  }) {
    if (stage == UpdateDownloadStage.ready) return 1;
    if (total <= 0) {
      if (stage == UpdateDownloadStage.verifying) {
        return _downloadProgressShare +
            (1 - _downloadProgressShare) * verifyFraction.clamp(0.0, 1.0);
      }
      return 0;
    }
    final downloaded = (received / total).clamp(0.0, 1.0);
    if (stage == UpdateDownloadStage.verifying) {
      return _downloadProgressShare +
          (1 - _downloadProgressShare) * verifyFraction.clamp(0.0, 1.0);
    }
    return downloaded * _downloadProgressShare;
  }

  /// 开始（或继续）下载。已经在下载时重复调用会被忽略。
  Future<void> start({
    required UpdateRelease release,
    required UpdateAsset asset,
    required List<String> mirrors,
  }) async {
    if (busy) return;
    final generation = ++_generation;
    _cancelled = false;
    version = release.version;
    this.asset = asset;
    file = null;
    error = '';
    mirror = '';
    received = 0;
    total = asset.size;
    bytesPerSecond = 0;
    _verifyFraction = 0;
    _emit(UpdateDownloadStage.probing);

    final session = _Session(generation: generation);
    _activeSession = session;
    try {
      final urls = Updater.mirrorURLs(
        release: release,
        asset: asset,
        mirrors: mirrors,
      );
      if (urls.isEmpty) throw const UpdateException('没有可用的下载地址');

      final directory = await getTemporaryDirectory();
      final target = File('${directory.path}/update-${release.version}.apk');
      final work = Directory(
        '${directory.path}/update-${release.version}.shards',
      );

      var resumedComplete = false;
      if (total > 0) {
        await work.create(recursive: true);
        final existing = await _prepareChunks(session, work);
        if (_aborted(generation)) return;
        received = existing.fold(0, (sum, chunk) => sum + chunk.done);
        _notify(force: true);
        if (existing.every((chunk) => chunk.complete)) {
          await _assembleAndVerify(session, existing, work, target);
          resumedComplete = true;
        }
      }

      if (!resumedComplete) {
        final probed = await _probeAll(urls, session);
        if (_aborted(generation)) return;
        if (probed.mirrors.isEmpty) {
          throw const UpdateException('所有下载节点都连不上，请检查网络后重试');
        }
        session.scheduler = UpdateMirrorScheduler(probed.mirrors);
        mirror = session.scheduler!.best.url;
        if (total <= 0) total = probed.totalSize;
        if (total <= 0) {
          total = await _resolveSize(session, session.scheduler!.best.url);
        }
        if (_aborted(generation)) return;

        _emit(UpdateDownloadStage.downloading);
        _startSpeedSampling();

        if (total <= 0) {
          await _downloadWhole(session, target);
        } else {
          await work.create(recursive: true);
          try {
            await _downloadChunked(session, work, target);
          } on _RangeUnsupported {
            if (_aborted(generation)) return;
            await _deleteQuietly(work);
            received = 0;
            _notify(force: true);
            await _downloadWhole(session, target);
          }
        }
      }
      if (_aborted(generation)) return;
      await _deleteQuietly(work);
      file = target;
      if (total > 0) received = total;
      _verifyFraction = 1;
      _stopSpeedSampling();
      _emit(UpdateDownloadStage.ready);
    } on _Cancelled {
      // 用户主动取消：保留已下的分块，下次接着下。
    } on UpdateException catch (failure) {
      if (!_aborted(generation)) _fail(failure.message);
    } catch (_) {
      if (!_aborted(generation)) _fail('下载失败，请稍后再试');
    } finally {
      session.closeClient(force: true);
      if (generation == _generation) {
        _stopSpeedSampling();
        if (identical(_activeSession, session)) _activeSession = null;
      }
    }
  }

  /// 取消当前下载。已下载的分块留在磁盘上，下次 [start] 会接着下。
  void cancel() {
    if (!busy) return;
    _cancelled = true;
    _generation++;
    _activeSession?.abort();
    _stopSpeedSampling();
    _emit(UpdateDownloadStage.idle);
  }

  /// 回到初始态（安装成功后调用）。已下载的文件不删，留着手动安装也能用。
  void reset() {
    if (busy) cancel();
    _stopSpeedSampling();
    stage = UpdateDownloadStage.idle;
    file = null;
    error = '';
    mirror = '';
    received = 0;
    total = 0;
    bytesPerSecond = 0;
    _verifyFraction = 0;
    _notify(force: true);
  }

  void _startSpeedSampling() {
    _speedTimer?.cancel();
    _speedBase = received;
    _speedAt = DateTime.now();
    bytesPerSecond = 0;
    _speedTimer = Timer.periodic(const Duration(milliseconds: 500), (_) {
      if (stage != UpdateDownloadStage.downloading) return;
      final now = DateTime.now();
      final elapsed = now.difference(_speedAt).inMilliseconds;
      if (elapsed <= 0) return;
      final delta = received - _speedBase;
      _speedBase = received;
      _speedAt = now;
      final sampled = delta > 0 ? (delta * 1000 / elapsed).round() : 0;
      bytesPerSecond = bytesPerSecond > 0 && sampled > 0
          ? (bytesPerSecond * 0.4 + sampled * 0.6).round()
          : sampled;
      _notify(force: true);
    });
  }

  void _stopSpeedSampling() {
    _speedTimer?.cancel();
    _speedTimer = null;
    bytesPerSecond = 0;
  }

  Future<_ProbeOutcome> _probeAll(List<String> urls, _Session session) async {
    final results = await Future.wait([
      for (final url in urls) _probe(session, url),
    ]);
    final mirrors = <UpdateMirrorState>[];
    var totalSize = 0;
    for (final result in results) {
      if (result == null) continue;
      mirrors.add(result.state);
      if (result.totalSize > totalSize) totalSize = result.totalSize;
    }
    mirrors.sort((a, b) => b.bytesPerSecond.compareTo(a.bytesPerSecond));
    return _ProbeOutcome(mirrors: mirrors, totalSize: totalSize);
  }

  Future<_ProbeResult?> _probe(_Session session, String url) async {
    var bytes = 0;
    var firstChunkBytes = 0;
    int? firstByteMs;
    var rangeSupported = true;
    var totalSize = 0;
    final watch = Stopwatch()..start();
    try {
      final request = await session.client.getUrl(Uri.parse(url));
      request.headers.set(HttpHeaders.userAgentHeader, Updater.userAgent);
      request.headers.set(
        HttpHeaders.rangeHeader,
        'bytes=0-${_probeMaxBytes - 1}',
      );
      final response = await _closeRequest(request, _probeTimeout);
      if (response.statusCode != 200 && response.statusCode != 206) {
        request.abort();
        return null;
      }
      rangeSupported = response.statusCode == 206;
      final contentRange = parseContentRange(
        response.headers.value(HttpHeaders.contentRangeHeader),
      );
      if (contentRange != null) totalSize = contentRange.total;
      try {
        await for (final chunk in response.timeout(_stallTimeout)) {
          if (_aborted(session.generation)) return null;
          if (firstByteMs == null) {
            firstByteMs = watch.elapsedMilliseconds;
            firstChunkBytes = chunk.length;
          }
          bytes += chunk.length;
          final sustainedMs = watch.elapsedMilliseconds - (firstByteMs ?? 0);
          if (bytes >= _probeMaxBytes) break;
          if (bytes >= _probeMinBytes &&
              sustainedMs >= _probeSustained.inMilliseconds) {
            break;
          }
          if (bytes >= _probeSlowSampleBytes &&
              sustainedMs >= _probeSlowSampleAfter.inMilliseconds) {
            break;
          }
          if (watch.elapsed >= _probeTimeout) break;
        }
      } on TimeoutException {
        if (bytes < _probeSlowSampleBytes) return null;
      }
    } catch (_) {
      if (bytes < _probeSlowSampleBytes) return null;
    }
    final bps = probeBytesPerSecond(
      bytes: bytes,
      firstChunkBytes: firstChunkBytes,
      totalMs: watch.elapsedMilliseconds,
      firstByteMs: firstByteMs ?? watch.elapsedMilliseconds,
    );
    if (bps <= 0) return null;
    return _ProbeResult(
      state: UpdateMirrorState(
        url: url,
        bytesPerSecond: bps,
        rangeSupported: rangeSupported,
      ),
      totalSize: totalSize,
    );
  }

  @visibleForTesting
  static int probeBytesPerSecond({
    required int bytes,
    required int firstChunkBytes,
    required int totalMs,
    required int firstByteMs,
  }) {
    if (bytes <= 0 || totalMs <= 0) return 0;
    final sustainedBytes = bytes - firstChunkBytes;
    final sustainedMs = totalMs - firstByteMs;
    if (sustainedBytes >= 64 << 10 && sustainedMs >= 300) {
      return sustainedBytes * 1000 ~/ sustainedMs;
    }
    return bytes * 1000 ~/ totalMs;
  }

  @visibleForTesting
  static ({int start, int end, int total})? parseContentRange(String? value) {
    if (value == null) return null;
    final match = RegExp(
      r'bytes\s+(\d+)-(\d+)/(\d+|\*)',
    ).firstMatch(value.trim());
    if (match == null) return null;
    return (
      start: int.parse(match.group(1)!),
      end: int.parse(match.group(2)!),
      total: match.group(3) == '*' ? 0 : int.parse(match.group(3)!),
    );
  }

  Future<int> _resolveSize(_Session session, String url) async {
    try {
      final request = await session.client.getUrl(Uri.parse(url));
      request.headers.set(HttpHeaders.userAgentHeader, Updater.userAgent);
      request.headers.set(HttpHeaders.rangeHeader, 'bytes=0-0');
      final response = await _closeRequest(request, _probeTimeout);
      final contentRange = parseContentRange(
        response.headers.value(HttpHeaders.contentRangeHeader),
      );
      request.abort();
      return contentRange?.total ?? 0;
    } catch (_) {
      return 0;
    }
  }

  Future<void> _downloadChunked(
    _Session session,
    Directory work,
    File target,
  ) async {
    final chunks = await _prepareChunks(session, work);
    received = chunks.fold(0, (sum, chunk) => sum + chunk.done);
    _notify(force: true);
    final queue = <_Chunk>[
      for (final chunk in chunks)
        if (!chunk.complete) chunk,
    ];
    final workers = math.min(workerCount, math.max(1, queue.length));
    await Future.wait([
      for (var i = 0; i < workers; i++) _worker(session, chunks, queue),
    ]);
    if (_aborted(session.generation)) throw const _Cancelled();
    if (session.failure != null) throw session.failure!;
    await _assembleAndVerify(session, chunks, work, target);
  }

  Future<List<_Chunk>> _prepareChunks(_Session session, Directory work) async {
    final size = total;
    final ranges = UpdateChunkPlan.plan(size);
    final chunkBytes = UpdateChunkPlan.chunkSizeFor(size);
    await _validateWorkMeta(work, size, chunkBytes);
    final chunks = <_Chunk>[
      for (final range in ranges)
        _Chunk(
          range: range,
          file: File(
            '${work.path}/chunk-${range.index.toString().padLeft(6, '0')}.part',
          ),
        ),
    ];
    for (final chunk in chunks) {
      if (!await chunk.file.exists()) continue;
      final length = await chunk.file.length();
      if (length > chunk.range.span) {
        await _deleteQuietly(chunk.file);
      } else {
        chunk.done = length;
      }
    }
    await _migrateLegacyShards(work, chunks, size);
    if (_aborted(session.generation)) throw const _Cancelled();
    return chunks;
  }

  Future<void> _validateWorkMeta(
    Directory work,
    int size,
    int chunkBytes,
  ) async {
    final meta = File('${work.path}/meta.txt');
    final sha = (asset?.sha256 ?? '').toLowerCase();
    if (await meta.exists()) {
      final fields = <String, String>{};
      final String metaText;
      try {
        metaText = await meta.readAsString();
      } catch (_) {
        metaText = '';
      }
      for (final line in metaText.split('\n')) {
        final split = line.indexOf('=');
        if (split > 0) {
          fields[line.substring(0, split)] = line.substring(split + 1).trim();
        }
      }
      final metaSha = fields['sha256'] ?? '';
      final matches =
          fields['v'] == '2' &&
          int.tryParse(fields['size'] ?? '') == size &&
          int.tryParse(fields['chunk'] ?? '') == chunkBytes &&
          (metaSha.isEmpty || sha.isEmpty || metaSha == sha);
      if (!matches) {
        await for (final entity in work.list()) {
          final name = entity.uri.pathSegments.last;
          if (name.startsWith('chunk-') || name.startsWith('shard-')) {
            await _deleteQuietly(entity);
          }
        }
      }
    }
    await meta.writeAsString(
      'v=2\nsize=$size\nchunk=$chunkBytes\nsha256=$sha\n',
      flush: true,
    );
  }

  Future<void> _migrateLegacyShards(
    Directory work,
    List<_Chunk> chunks,
    int size,
  ) async {
    final count = size < (4 << 20) ? 1 : shardCount;
    final shardSize = (size + count - 1) ~/ count;
    final legacy = <_LegacyShard>[];
    for (var i = 0; i < count; i++) {
      final file = File('${work.path}/shard-$i');
      if (!await file.exists()) continue;
      final start = i * shardSize;
      final span = math.min(shardSize, size - start);
      final done = math.min(await file.length(), span);
      if (done > 0) {
        legacy.add(
          _LegacyShard(start: start, end: start + done - 1, file: file),
        );
      }
    }
    if (legacy.isEmpty) return;
    final intervals = [for (final shard in legacy) (shard.start, shard.end)];
    for (final chunk in chunks) {
      final covered = legacyCoveredPrefix(chunk.range, intervals);
      if (covered <= chunk.done) continue;
      final sink = chunk.file.openWrite();
      try {
        var cursor = chunk.range.start;
        final limit = chunk.range.start + covered;
        for (final shard in legacy) {
          if (shard.end < cursor || shard.start >= limit) continue;
          final from = math.max(cursor, shard.start);
          final to = math.min(limit - 1, shard.end);
          if (from > to) continue;
          await sink.addStream(
            shard.file.openRead(from - shard.start, to - shard.start + 1),
          );
          cursor = to + 1;
        }
        await sink.flush();
      } finally {
        await sink.close();
      }
      chunk.done = await chunk.file.length();
    }
    for (final shard in legacy) {
      await _deleteQuietly(shard.file);
    }
  }

  @visibleForTesting
  static int legacyCoveredPrefix(
    UpdateChunkRange range,
    List<(int, int)> intervals,
  ) {
    final sorted = [...intervals]..sort((a, b) => a.$1.compareTo(b.$1));
    var cursor = range.start;
    for (final interval in sorted) {
      if (interval.$2 < cursor) continue;
      if (interval.$1 > cursor) break;
      cursor = math.max(cursor, interval.$2 + 1);
      if (cursor > range.end) break;
    }
    return math.min(cursor - range.start, range.span);
  }

  Future<void> _worker(
    _Session session,
    List<_Chunk> chunks,
    List<_Chunk> queue,
  ) async {
    while (true) {
      if (_aborted(session.generation)) return;
      if (session.stopped) return;
      final now = DateTime.now();
      final index = queue.indexWhere((chunk) => !chunk.readyAt.isAfter(now));
      if (index < 0) {
        if (chunks.every((chunk) => chunk.complete)) return;
        await session.waitForSignal();
        continue;
      }
      final chunk = queue.removeAt(index);
      await _runChunkAttempt(session, chunk, queue);
      session.signal();
    }
  }

  Future<void> _runChunkAttempt(
    _Session session,
    _Chunk chunk,
    List<_Chunk> queue,
  ) async {
    final scheduler = session.scheduler!;
    if (!scheduler.hasRangeMirror) {
      session.fail(const _RangeUnsupported());
      return;
    }
    final state = scheduler.pick(
      requireRange: true,
      excludeUrl: chunk.lastMirrorUrl,
    );
    if (state == null) {
      chunk.readyAt = DateTime.now().add(const Duration(milliseconds: 500));
      queue.add(chunk);
      return;
    }
    chunk.attempts++;
    chunk.lastMirrorUrl = state.url;
    _switchMirror(state.url);
    final maxAttempts = math.max(8, scheduler.mirrors.length * 2);
    try {
      final sample = await _fetchChunk(session, chunk, state);
      scheduler.recordSuccess(state, sample);
      if (!chunk.complete && !session.stopped) {
        if (chunk.attempts >= maxAttempts) {
          session.fail(const UpdateException('下载不完整，请稍后再试'));
        } else {
          chunk.readyAt = DateTime.now();
          queue.add(chunk);
        }
      }
    } on _SessionStopped {
      return;
    } on _Cancelled {
      rethrow;
    } on _SlowAttempt catch (slow) {
      scheduler.recordSlow(state, slow.bytesPerSecond);
      chunk.slowAborts++;
      if (chunk.attempts >= maxAttempts) {
        session.fail(const UpdateException('下载节点太慢，请稍后再试'));
      } else {
        chunk.readyAt = DateTime.now();
        queue.add(chunk);
      }
    } on _RangeUnsupportedAttempt {
      state.rangeSupported = false;
      if (!scheduler.hasRangeMirror) {
        session.fail(const _RangeUnsupported());
      } else if (chunk.attempts >= maxAttempts) {
        session.fail(const UpdateException('下载失败，请稍后再试'));
      } else {
        chunk.readyAt = DateTime.now();
        queue.add(chunk);
      }
    } on UpdateException catch (failure) {
      scheduler.recordFailure(state);
      if (session.stopped || _aborted(session.generation)) return;
      if (chunk.attempts >= maxAttempts) {
        session.fail(failure);
      } else {
        chunk.readyAt = DateTime.now().add(
          Duration(milliseconds: 400 * math.min(chunk.attempts, 4)),
        );
        queue.add(chunk);
      }
    } catch (_) {
      scheduler.recordFailure(state);
      if (session.stopped || _aborted(session.generation)) return;
      if (chunk.attempts >= maxAttempts) {
        session.fail(const UpdateException('下载中断，请稍后再试'));
      } else {
        chunk.readyAt = DateTime.now().add(
          Duration(milliseconds: 400 * math.min(chunk.attempts, 4)),
        );
        queue.add(chunk);
      }
    } finally {
      scheduler.release(state);
    }
  }

  Future<int> _fetchChunk(
    _Session session,
    _Chunk chunk,
    UpdateMirrorState state,
  ) async {
    final from = chunk.range.start + chunk.done;
    final remaining = chunk.range.span - chunk.done;
    final request = await session.client.getUrl(Uri.parse(state.url));
    request.headers.set(HttpHeaders.userAgentHeader, Updater.userAgent);
    request.headers.set(
      HttpHeaders.rangeHeader,
      'bytes=$from-${chunk.range.end}',
    );
    final response = await _closeRequest(request, _connectTimeout);
    if (response.statusCode == 200) {
      final soleChunk =
          chunk.range.start == 0 &&
          chunk.range.span == total &&
          chunk.done == 0;
      if (!soleChunk) {
        request.abort();
        throw const _RangeUnsupportedAttempt();
      }
    } else if (response.statusCode != 206) {
      request.abort();
      throw UpdateException('节点返回 ${response.statusCode}');
    } else {
      final contentRange = parseContentRange(
        response.headers.value(HttpHeaders.contentRangeHeader),
      );
      if (contentRange != null &&
          (contentRange.start != from ||
              (contentRange.total > 0 && contentRange.total != total))) {
        request.abort();
        throw const UpdateException('节点返回的下载范围不正确');
      }
    }
    final sink = chunk.file.openWrite(mode: FileMode.append);
    try {
      final result = await _pump(
        session,
        response,
        sink,
        maxBytes: remaining,
        onFlushed: (bytes) {
          chunk.done += bytes;
          if (session.generation == _generation) received += bytes;
        },
        tooSlow: (bps, left) =>
            chunk.slowAborts < 2 &&
            attemptTooSlow(
              bytesPerSecond: bps,
              medianOtherBytesPerSecond: session.scheduler!.medianBps(
                excludeUrl: state.url,
                requireRange: true,
              ),
              bestOtherBytesPerSecond: session.scheduler!.bestBps(
                excludeUrl: state.url,
                requireRange: true,
              ),
              remainingBytes: left,
            ),
      );
      if (chunk.done < chunk.range.span) {
        throw UpdateException(
          '下载不完整（${chunk.done}/${chunk.range.span} 字节）',
        );
      }
      return result.sampleBytesPerSecond;
    } finally {
      await sink.close();
      await _resyncChunk(session, chunk);
    }
  }

  Future<void> _resyncChunk(_Session session, _Chunk chunk) async {
    try {
      final length = await chunk.file.exists() ? await chunk.file.length() : 0;
      final actual = math.min(length, chunk.range.span);
      if (session.generation == _generation) {
        received += actual - chunk.done;
      }
      chunk.done = actual;
    } catch (_) {
      // 文件状态读不到时保留已确认落盘的计数。
    }
  }

  @visibleForTesting
  static bool attemptTooSlow({
    required int bytesPerSecond,
    required int medianOtherBytesPerSecond,
    required int bestOtherBytesPerSecond,
    required int remainingBytes,
  }) {
    if (remainingBytes <= 256 << 10) return false;
    if (bestOtherBytesPerSecond <= bytesPerSecond) return false;
    if (bytesPerSecond < 24 << 10) return bestOtherBytesPerSecond >= 48 << 10;
    if (medianOtherBytesPerSecond <= 0) return false;
    if (bytesPerSecond >= medianOtherBytesPerSecond * 0.3) return false;
    return remainingBytes / math.max(1, bytesPerSecond) > 4;
  }

  Future<void> _assembleAndVerify(
    _Session session,
    List<_Chunk> chunks,
    Directory work,
    File target,
  ) async {
    if (_aborted(session.generation)) throw const _Cancelled();
    _stopSpeedSampling();
    _verifyFraction = 0;
    _emit(UpdateDownloadStage.verifying);
    final part = File('${target.path}.part');
    final expected = (asset?.sha256 ?? '').toLowerCase();
    final digestSink = _DigestSink();
    final digestInput = expected.isEmpty
        ? null
        : sha256.startChunkedConversion(digestSink);
    final sink = part.openWrite();
    var processed = 0;
    var sinceFlush = 0;
    try {
      for (final chunk in chunks) {
        await for (final data in chunk.file.openRead()) {
          if (_aborted(session.generation)) throw const _Cancelled();
          sink.add(data);
          digestInput?.add(data);
          processed += data.length;
          sinceFlush += data.length;
          _verifyFraction = total > 0 ? processed / total : 1;
          if (sinceFlush >= _verifyFlushBytes) {
            await sink.flush();
            sinceFlush = 0;
          }
          _notify();
        }
      }
      await sink.flush();
    } finally {
      await sink.close();
      digestInput?.close();
    }
    if (processed != total) {
      throw const UpdateException('下载不完整，请稍后再试');
    }
    _verifyFraction = 1;
    _notify(force: true);
    if (expected.isNotEmpty && digestSink.value?.toString() != expected) {
      await _deleteQuietly(part);
      await _deleteQuietly(work);
      throw const UpdateException('安装包校验失败（sha256 不匹配），已丢弃');
    }
    if (await target.exists()) await target.delete();
    await part.rename(target.path);
  }

  Future<void> _downloadWhole(_Session session, File target) async {
    final scheduler = session.scheduler!;
    final part = File('${target.path}.part');
    var offset = await part.exists() ? await part.length() : 0;
    if (total > 0 && offset > total) {
      await _deleteQuietly(part);
      offset = 0;
    }
    received = offset;
    _notify(force: true);
    if (total > 0 && offset == total) {
      await _verifyWhole(session, part, target);
      return;
    }
    final ordered = [...scheduler.mirrors]
      ..sort((a, b) => b.bytesPerSecond.compareTo(a.bytesPerSecond));
    UpdateException? lastError;
    for (final state in ordered) {
      if (_aborted(session.generation)) throw const _Cancelled();
      session.reopenClientIfClosed();
      try {
        final sample = await _fetchWhole(session, state, part, offset);
        scheduler.recordSuccess(state, sample);
        if (total > 0 && received < total) {
          throw UpdateException('下载不完整（$received/$total 字节）');
        }
        await _verifyWhole(session, part, target);
        return;
      } on _Cancelled {
        rethrow;
      } on _SlowAttempt catch (slow) {
        scheduler.recordSlow(state, slow.bytesPerSecond);
        if (_aborted(session.generation)) throw const _Cancelled();
        lastError = const UpdateException('节点太慢，已换下一个');
        offset = await part.exists() ? await part.length() : 0;
        received = offset;
      } on UpdateException catch (failure) {
        if (failure.message.contains('校验失败')) rethrow;
        scheduler.recordFailure(state);
        if (_aborted(session.generation)) throw const _Cancelled();
        lastError = failure;
        offset = await part.exists() ? await part.length() : 0;
        received = offset;
      } catch (_) {
        scheduler.recordFailure(state);
        if (_aborted(session.generation)) throw const _Cancelled();
        lastError = const UpdateException('下载失败，请稍后再试');
        offset = await part.exists() ? await part.length() : 0;
        received = offset;
      }
    }
    throw lastError ?? const UpdateException('下载失败，请稍后再试');
  }

  Future<int> _fetchWhole(
    _Session session,
    UpdateMirrorState state,
    File part,
    int offset,
  ) async {
    final request = await session.client.getUrl(Uri.parse(state.url));
    request.headers.set(HttpHeaders.userAgentHeader, Updater.userAgent);
    if (offset > 0) {
      request.headers.set(HttpHeaders.rangeHeader, 'bytes=$offset-');
    }
    final response = await _closeRequest(request, _connectTimeout);
    if (response.statusCode != 200 && response.statusCode != 206) {
      request.abort();
      throw UpdateException('节点返回 ${response.statusCode}');
    }
    final resumed = response.statusCode == 206 && offset > 0;
    if (response.statusCode == 206) {
      final contentRange = parseContentRange(
        response.headers.value(HttpHeaders.contentRangeHeader),
      );
      if (contentRange != null && contentRange.start != offset) {
        request.abort();
        throw const UpdateException('节点返回的下载范围不正确');
      }
      if (total <= 0 && contentRange != null && contentRange.total > 0) {
        total = contentRange.total;
      }
    }
    _switchMirror(state.url);
    received = resumed ? offset : 0;
    final base = received;
    var flushedHere = 0;
    final sink = part.openWrite(
      mode: resumed ? FileMode.append : FileMode.write,
    );
    try {
      final result = await _pump(
        session,
        response,
        sink,
        maxBytes: total > 0 ? total - base : 1 << 62,
        onFlushed: (bytes) {
          flushedHere += bytes;
          if (session.generation == _generation) received += bytes;
        },
        tooSlow: (bps, left) => attemptTooSlow(
          bytesPerSecond: bps,
          medianOtherBytesPerSecond: session.scheduler!.medianBps(
            excludeUrl: state.url,
          ),
          bestOtherBytesPerSecond: session.scheduler!.bestBps(
            excludeUrl: state.url,
          ),
          remainingBytes: total > 0 ? left : 1 << 30,
        ),
      );
      return result.sampleBytesPerSecond;
    } finally {
      await sink.close();
      if (session.generation == _generation) {
        try {
          received =
              await part.exists() ? await part.length() : base + flushedHere;
        } catch (_) {
          received = base + flushedHere;
        }
      }
    }
  }

  Future<void> _verifyWhole(
    _Session session,
    File part,
    File target,
  ) async {
    if (_aborted(session.generation)) throw const _Cancelled();
    _stopSpeedSampling();
    if (total <= 0) total = received;
    _verifyFraction = 0;
    _emit(UpdateDownloadStage.verifying);
    final expected = (asset?.sha256 ?? '').toLowerCase();
    if (expected.isNotEmpty) {
      final digestSink = _DigestSink();
      final input = sha256.startChunkedConversion(digestSink);
      var processed = 0;
      await for (final data in part.openRead()) {
        if (_aborted(session.generation)) throw const _Cancelled();
        input.add(data);
        processed += data.length;
        _verifyFraction = total > 0 ? processed / total : 1;
        _notify();
      }
      input.close();
      if (total > 0 && processed != total) {
        throw const UpdateException('下载不完整，请稍后再试');
      }
      _verifyFraction = 1;
      _notify(force: true);
      if (digestSink.value?.toString() != expected) {
        await _deleteQuietly(part);
        throw const UpdateException('安装包校验失败（sha256 不匹配），已丢弃');
      }
    } else {
      _verifyFraction = 1;
      _notify(force: true);
    }
    if (await target.exists()) await target.delete();
    await part.rename(target.path);
  }

  Future<_PumpResult> _pump(
    _Session session,
    HttpClientResponse response,
    IOSink sink, {
    required int maxBytes,
    required void Function(int bytes) onFlushed,
    required bool Function(int bytesPerSecond, int remainingBytes) tooSlow,
  }) async {
    final pending = <List<int>>[];
    var pendingBytes = 0;
    var flushed = 0;
    var networkBytes = 0;
    var firstChunkBytes = 0;
    final watch = Stopwatch()..start();
    int? firstByteMs;
    var windowFlushed = 0;
    var windowStartMs = 0;
    var lastFlushMs = 0;

    Future<void> flushPending() async {
      if (pendingBytes == 0) return;
      for (final data in pending) {
        sink.add(data);
      }
      await sink.flush();
      flushed += pendingBytes;
      windowFlushed += pendingBytes;
      onFlushed(pendingBytes);
      pending.clear();
      pendingBytes = 0;
      lastFlushMs = watch.elapsedMilliseconds;
      _notify();
    }

    try {
      await for (final chunk in response.timeout(_stallTimeout)) {
        if (_aborted(session.generation)) throw const _Cancelled();
        if (session.stopped) throw const _SessionStopped();
        if (firstByteMs == null) {
          firstByteMs = watch.elapsedMilliseconds;
          firstChunkBytes = chunk.length;
        }
        if (windowStartMs == 0) windowStartMs = firstByteMs;
        final room = maxBytes - networkBytes;
        if (room <= 0) break;
        final data = chunk.length <= room ? chunk : chunk.sublist(0, room);
        pending.add(data);
        pendingBytes += data.length;
        networkBytes += data.length;
        final elapsed = watch.elapsedMilliseconds;
        if (pendingBytes >= _flushBytes ||
            elapsed - lastFlushMs >= _flushInterval.inMilliseconds ||
            networkBytes >= maxBytes) {
          await flushPending();
        }
        final windowMs = watch.elapsedMilliseconds - windowStartMs;
        if (windowMs >= _speedWindow.inMilliseconds) {
          await flushPending();
          final bps = windowFlushed * 1000 ~/ math.max(1, windowMs);
          if (tooSlow(bps, maxBytes - flushed)) {
            throw _SlowAttempt(bps);
          }
          windowFlushed = 0;
          windowStartMs = watch.elapsedMilliseconds;
        }
        if (networkBytes >= maxBytes) break;
      }
    } on TimeoutException {
      throw const UpdateException('节点长时间无数据，已换下一个');
    }
    await flushPending();
    final sustainedMs = firstByteMs == null
        ? 0
        : watch.elapsedMilliseconds - firstByteMs;
    final sustainedBytes = flushed - math.min(firstChunkBytes, flushed);
    final sample = sustainedBytes >= 64 << 10 && sustainedMs >= 300
        ? sustainedBytes * 1000 ~/ sustainedMs
        : 0;
    return _PumpResult(flushed: flushed, sampleBytesPerSecond: sample);
  }

  Future<HttpClientResponse> _closeRequest(
    HttpClientRequest request,
    Duration timeout,
  ) async {
    try {
      return await request.close().timeout(timeout);
    } on TimeoutException {
      request.abort();
      rethrow;
    }
  }

  void _switchMirror(String url) {
    if (mirror == url) return;
    mirror = url;
    _notify();
  }

  bool _aborted(int generation) => _cancelled || generation != _generation;

  void _emit(UpdateDownloadStage next) {
    stage = next;
    _notify(force: true);
  }

  void _fail(String message) {
    error = message;
    bytesPerSecond = 0;
    _emit(UpdateDownloadStage.failed);
  }

  void _notify({bool force = false}) {
    final now = DateTime.now();
    if (!force && now.difference(_lastNotify).inMilliseconds < 200) return;
    _lastNotify = now;
    notifyListeners();
  }

  Future<void> _deleteQuietly(FileSystemEntity entity) async {
    try {
      if (await entity.exists()) await entity.delete(recursive: true);
    } catch (_) {
      // 删不掉就算了，下次写入会覆盖。
    }
  }
}

enum UpdateDownloadStage {
  idle,
  probing,
  downloading,
  verifying,
  ready,
  failed,
}

@visibleForTesting
class UpdateChunkRange {
  const UpdateChunkRange({
    required this.index,
    required this.start,
    required this.end,
  });

  final int index;
  final int start;
  final int end;

  int get span => end - start + 1;
}

@visibleForTesting
class UpdateChunkPlan {
  const UpdateChunkPlan._();

  static int chunkSizeFor(int size) {
    if (size <= 0) return UpdateDownloader._minChunkBytes;
    final target = (size + UpdateDownloader._targetChunkCount - 1) ~/
        UpdateDownloader._targetChunkCount;
    return math.min(
      UpdateDownloader._maxChunkBytes,
      math.max(UpdateDownloader._minChunkBytes, target),
    );
  }

  static List<UpdateChunkRange> plan(int size) {
    if (size <= 0) return const [];
    final chunkSize = chunkSizeFor(size);
    final ranges = <UpdateChunkRange>[];
    var start = 0;
    var index = 0;
    while (start < size) {
      final end = math.min(size - 1, start + chunkSize - 1);
      ranges.add(UpdateChunkRange(index: index, start: start, end: end));
      start = end + 1;
      index++;
    }
    return ranges;
  }
}

@visibleForTesting
class UpdateMirrorState {
  UpdateMirrorState({
    required this.url,
    required this.bytesPerSecond,
    this.rangeSupported = true,
  });

  final String url;
  int bytesPerSecond;
  bool rangeSupported;
  int inFlight = 0;
  int assigned = 0;
  int failures = 0;
  DateTime? cooldownUntil;
}

@visibleForTesting
class UpdateMirrorScheduler {
  UpdateMirrorScheduler(this.mirrors);

  final List<UpdateMirrorState> mirrors;

  UpdateMirrorState get best =>
      mirrors.reduce((a, b) => b.bytesPerSecond > a.bytesPerSecond ? b : a);

  bool get hasRangeMirror => mirrors.any((mirror) => mirror.rangeSupported);

  UpdateMirrorState? pick({
    bool requireRange = false,
    String? excludeUrl,
    DateTime? now,
  }) {
    final at = now ?? DateTime.now();
    var eligible = mirrors
        .where((mirror) => !requireRange || mirror.rangeSupported)
        .toList();
    if (eligible.isEmpty) return null;
    final withoutExcluded = eligible
        .where((mirror) => mirror.url != excludeUrl)
        .toList();
    if (withoutExcluded.isNotEmpty) eligible = withoutExcluded;
    bool awakeMirror(UpdateMirrorState mirror) =>
        mirror.cooldownUntil == null || !mirror.cooldownUntil!.isAfter(at);
    var awake = eligible.where(awakeMirror).toList();
    if (awake.isEmpty && withoutExcluded.isNotEmpty) {
      awake = mirrors
          .where(
            (mirror) =>
                (!requireRange || mirror.rangeSupported) && awakeMirror(mirror),
          )
          .toList();
    }
    if (awake.isEmpty) return null;
    final bestBps = awake.fold(
      0,
      (best, mirror) => math.max(best, mirror.bytesPerSecond),
    );
    awake.sort((a, b) {
      final byLoad = _load(a, bestBps).compareTo(_load(b, bestBps));
      if (byLoad != 0) return byLoad;
      final byAssigned = a.assigned.compareTo(b.assigned);
      if (byAssigned != 0) return byAssigned;
      return mirrors.indexOf(a).compareTo(mirrors.indexOf(b));
    });
    final picked = awake.first;
    picked.inFlight++;
    picked.assigned++;
    return picked;
  }

  double _load(UpdateMirrorState mirror, int bestBps) {
    final ratio = bestBps > 0
        ? (mirror.bytesPerSecond / bestBps).clamp(0.0, 1.0)
        : 0.0;
    final weight = 0.45 + 0.55 * math.sqrt(ratio);
    final penalty = 1 + 0.5 * math.min(mirror.failures, 4);
    return (mirror.inFlight + 1) * penalty / weight;
  }

  void release(UpdateMirrorState mirror) {
    if (mirror.inFlight > 0) mirror.inFlight--;
  }

  void recordSuccess(UpdateMirrorState mirror, int sampleBytesPerSecond) {
    mirror.failures = 0;
    mirror.cooldownUntil = null;
    if (sampleBytesPerSecond <= 0) return;
    mirror.bytesPerSecond = mirror.bytesPerSecond <= 0
        ? sampleBytesPerSecond
        : (mirror.bytesPerSecond * 0.65 + sampleBytesPerSecond * 0.35).round();
  }

  void recordSlow(UpdateMirrorState mirror, int sampleBytesPerSecond) {
    if (sampleBytesPerSecond > 0) {
      mirror.bytesPerSecond = mirror.bytesPerSecond <= 0
          ? sampleBytesPerSecond
          : (mirror.bytesPerSecond * 0.5 + sampleBytesPerSecond * 0.5).round();
    }
    mirror.cooldownUntil = DateTime.now().add(const Duration(seconds: 2));
  }

  void recordFailure(UpdateMirrorState mirror) {
    mirror.failures++;
    mirror.bytesPerSecond = (mirror.bytesPerSecond * 0.55).round();
    final seconds = 1 << math.min(mirror.failures, 3);
    mirror.cooldownUntil = DateTime.now().add(Duration(seconds: seconds));
  }

  int medianBps({String? excludeUrl, bool requireRange = false}) {
    final values = [
      for (final mirror in mirrors)
        if (mirror.url != excludeUrl &&
            (!requireRange || mirror.rangeSupported) &&
            mirror.bytesPerSecond > 0)
          mirror.bytesPerSecond,
    ]..sort();
    if (values.isEmpty) return 0;
    final middle = values.length ~/ 2;
    if (values.length.isOdd) return values[middle];
    return (values[middle - 1] + values[middle]) ~/ 2;
  }

  int bestBps({String? excludeUrl, bool requireRange = false}) {
    var best = 0;
    for (final mirror in mirrors) {
      if (mirror.url == excludeUrl) continue;
      if (requireRange && !mirror.rangeSupported) continue;
      best = math.max(best, mirror.bytesPerSecond);
    }
    return best;
  }
}

class _Chunk {
  _Chunk({required this.range, required this.file});

  final UpdateChunkRange range;
  final File file;
  int done = 0;
  int attempts = 0;
  int slowAborts = 0;
  String? lastMirrorUrl;
  DateTime readyAt = DateTime.fromMillisecondsSinceEpoch(0);

  bool get complete => done >= range.span;
}

class _LegacyShard {
  const _LegacyShard({
    required this.start,
    required this.end,
    required this.file,
  });

  final int start;
  final int end;
  final File file;
}

class _Session {
  _Session({required this.generation});

  final int generation;
  UpdateMirrorScheduler? scheduler;
  bool stopped = false;
  Object? failure;
  HttpClient _client = _newClient();
  bool _clientClosed = false;
  Completer<void>? _signal;

  HttpClient get client => _client;

  static HttpClient _newClient() {
    return HttpClient()
      ..connectionTimeout = UpdateDownloader._connectTimeout
      ..idleTimeout = const Duration(seconds: 15)
      ..maxConnectionsPerHost = 6;
  }

  void fail(Object error) {
    if (stopped) return;
    stopped = true;
    failure = error;
    signal();
    closeClient(force: true);
  }

  void abort() {
    stopped = true;
    signal();
    closeClient(force: true);
  }

  void closeClient({bool force = false}) {
    if (_clientClosed) return;
    _clientClosed = true;
    _client.close(force: force);
  }

  void reopenClientIfClosed() {
    if (!_clientClosed) return;
    _client = _newClient();
    _clientClosed = false;
    stopped = false;
    failure = null;
  }

  Future<void> waitForSignal() async {
    _signal ??= Completer<void>();
    try {
      await _signal!.future.timeout(const Duration(milliseconds: 500));
    } on TimeoutException {
      // 定期复查队列与冷却状态。
    }
  }

  void signal() {
    final completer = _signal;
    _signal = null;
    if (completer != null && !completer.isCompleted) completer.complete();
  }
}

class _ProbeOutcome {
  const _ProbeOutcome({required this.mirrors, required this.totalSize});

  final List<UpdateMirrorState> mirrors;
  final int totalSize;
}

class _ProbeResult {
  const _ProbeResult({required this.state, required this.totalSize});

  final UpdateMirrorState state;
  final int totalSize;
}

class _PumpResult {
  const _PumpResult({
    required this.flushed,
    required this.sampleBytesPerSecond,
  });

  final int flushed;
  final int sampleBytesPerSecond;
}

class _DigestSink implements Sink<Digest> {
  Digest? value;

  @override
  void add(Digest data) => value = data;

  @override
  void close() {}
}

class _SessionStopped implements Exception {
  const _SessionStopped();
}

class _Cancelled implements Exception {
  const _Cancelled();
}

class _RangeUnsupported implements Exception {
  const _RangeUnsupported();
}

class _RangeUnsupportedAttempt implements Exception {
  const _RangeUnsupportedAttempt();
}

class _SlowAttempt implements Exception {
  const _SlowAttempt(this.bytesPerSecond);

  final int bytesPerSecond;
}
