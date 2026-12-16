import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:path/path.dart' as path;

import 'background_downloads.dart';
import 'core_bridge.dart';
import 'local_store.dart';
import 'media_pipeline.dart';
import 'models.dart';

part 'media_merge_queue.dart';
part 'media_merge.dart';
part 'media_exports.dart';

class LocalMediaItem {
  LocalMediaItem({
    required this.id,
    required this.drama,
    required this.file,
    required this.kind,
    required this.episodes,
    required this.duration,
    required this.bytes,
    required this.created,
    this.videoTranscodes = 0,
    this.audioTranscodes = 0,
    this.jobId = '',
    this.sourceVersion = '',
    this.decodeVerified = false,
    this.specialNumber = 0,
  });
  final String id, file, kind, jobId, sourceVersion;
  final bool decodeVerified;
  final int specialNumber;
  bool get special => kind == 'special';
  final Drama drama;
  final List<int> episodes;
  final double duration;
  final int bytes, videoTranscodes, audioTranscodes;
  final DateTime created;
  bool get merged => kind == 'merged';
  Map<String, dynamic> toJson() => {
    'id': id,
    'drama': drama.toJson(),
    'file': file,
    'kind': kind,
    'episodes': episodes,
    'duration': duration,
    'bytes': bytes,
    'created': created.toIso8601String(),
    'videoTranscodes': videoTranscodes,
    'audioTranscodes': audioTranscodes,
    'jobId': jobId,
    'sourceVersion': sourceVersion,
    'decodeVerified': decodeVerified,
    'specialNumber': specialNumber,
  };
  factory LocalMediaItem.fromJson(Map<String, dynamic> value) {
    final file = value['file'] as String;
    if (path.isAbsolute(file) || file.split(RegExp(r'[/\\]')).contains('..')) {
      throw const FormatException('媒体路径无效');
    }
    return LocalMediaItem(
      id: value['id'] as String,
      drama: Drama.fromJson(Map<String, dynamic>.from(value['drama'] as Map)),
      file: file,
      kind: value['kind'] as String,
      episodes: (value['episodes'] as List).map(intValue).toList(),
      duration: (value['duration'] as num).toDouble(),
      bytes: intValue(value['bytes']),
      created: DateTime.parse(value['created'] as String),
      videoTranscodes: intValue(value['videoTranscodes']),
      audioTranscodes: intValue(value['audioTranscodes']),
      jobId: value['jobId'] as String? ?? '',
      sourceVersion: value['sourceVersion'] as String? ?? '',
      decodeVerified: value['decodeVerified'] == true,
      specialNumber: intValue(value['specialNumber']),
    );
  }
}

String xmlText(String value) => value
    .replaceAll(RegExp(r'[\x00-\x08\x0B\x0C\x0E-\x1F]'), '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&apos;');

String embyShowNfo(Drama drama, {bool localPoster = false}) {
  final uri = Uri.tryParse(drama.cover);
  final cover = localPoster
      ? 'poster.jpg'
      : uri != null && {'https', 'http'}.contains(uri.scheme)
      ? drama.cover
      : '';
  return '<?xml version="1.0" encoding="utf-8"?>\n<tvshow>'
      '<title>${xmlText(drama.title)}</title><plot>${xmlText(drama.description)}</plot>'
      '<uniqueid type="zhenguojian" default="true">${xmlText(drama.id)}</uniqueid>'
      '${cover.isEmpty ? '' : '<thumb aspect="poster">${xmlText(cover)}</thumb>'}'
      '<season>1</season><episode>${drama.episodes}</episode></tvshow>\n';
}

String embyEpisodeNfo(DownloadJob job) =>
    '<?xml version="1.0" encoding="utf-8"?>\n'
    '<episodedetails><title>${xmlText(job.episode.title)}</title>'
    '<showtitle>${xmlText(job.drama.title)}</showtitle><season>1</season><episode>${job.episode.number}</episode>'
    '<plot>${xmlText(job.drama.description)}</plot>'
    '<uniqueid type="zhenguojian" default="true">${xmlText(job.id)}</uniqueid></episodedetails>\n';

String _safeName(String name) {
  var result = name
      .replaceAll(RegExp(r'[<>:"/\\|?*\x00-\x1F]'), '_')
      .trim()
      .replaceAll(RegExp(r'[. ]+$'), '');
  if (result.isEmpty) result = '短剧';
  return String.fromCharCodes(result.runes.take(60));
}

class MediaLibrary extends ChangeNotifier {
  MediaLibrary(
    this.repository,
    this.store, {
    MediaExecutor? executor,
    this.automaticWorker = false,
  }) : executor = executor ?? FFmpegExecutor() {
    _observedEpoch = store.profileEpoch;
    store.addListener(_accessChanged);
  }
  final AppRepository repository;
  final LocalStore store;
  final MediaExecutor executor;
  final bool automaticWorker;
  static MediaLibrary? current;
  MergeQueue? _merges;
  MergeQueue get merges => _merges ??= MergeQueue(this);
  int? _taskEpoch;
  late int _observedEpoch;
  Set<String> _taskSources = const {};
  final _showFolders = <String, String>{};
  final _specialNumbers = <String, int>{};

  void _accessChanged() {
    if (_observedEpoch != store.profileEpoch || !store.canDownload) {
      _observedEpoch = store.profileEpoch;
      unawaited(_merges?.pauseUnavailable() ?? Future<void>.value());
      if (busy) unawaited(cancel());
    }
  }

  bool _disposed = false;
  @override
  void notifyListeners() {
    if (!_disposed) super.notifyListeners();
  }

  Timer? _timer;
  Timer? _finalizeTimer;
  MediaLibrary? _automatic;
  String? root;
  List<LocalMediaItem> _items = [];
  final _skipped = <String>{};
  bool busy = false, _checking = false, _cancelled = false, _suspended = false;
  bool get suspended => _suspended;
  set suspended(bool value) {
    _suspended = value;
    _automatic?.suspended = value;
    if (value) {
      unawaited(_merges?.pauseUnavailable(all: true) ?? Future<void>.value());
    }
  }

  String status = '', error = '';
  double progress = 0;
  DateTime _retryAfter = DateTime(2000);

  static void attach(AppRepository repository, LocalStore store) {
    current?.dispose();
    final library = MediaLibrary(repository, store);
    current = library;
    if (Platform.isAndroid && store.autoExport) {
      unawaited(
        BackgroundDownloads.ensureStarted().catchError((Object error) {
          library.error = error.toString();
        }),
      );
    }
    if (!Platform.isAndroid) {
      final automatic = MediaLibrary(
        repository is NativeRepository
            ? NativeRepository(background: true)
            : repository,
        store,
        automaticWorker: true,
      );
      library._automatic = automatic;
      library._timer = Timer.periodic(
        const Duration(seconds: 8),
        (_) => unawaited(automatic.maybeExport()),
      );
    }
    // 0.8.47：HLS 分片下载完成后自动重封装成单个 media.mp4（全平台）。
    library._finalizeTimer = Timer.periodic(
      const Duration(seconds: 6),
      (_) => unawaited(library.maybeFinalizeDownloads()),
    );
  }

  List<LocalMediaItem> get items =>
      _items
          .where(
            (item) =>
                store.canDownload && store.allowsSource(item.drama.source),
          )
          .toList()
        ..sort((a, b) => b.created.compareTo(a.created));
  String fileFor(LocalMediaItem item) {
    if (root == null) throw AppFailure('媒体目录尚未就绪');
    final file = path.join(root!, item.file);
    if (!path.isWithin(root!, file)) throw AppFailure('媒体路径无效');
    return file;
  }

  Future<void> reload({bool duringTask = false}) async {
    if (busy && !duringTask) return;
    final directory = await repository.downloadDirectory();
    if (directory.isEmpty) throw AppFailure('无法读取下载位置');
    final file = File(path.join(directory, 'media-library.json'));
    var items = <LocalMediaItem>[];
    final skipped = <String>{},
        folders = <String, String>{},
        numbers = <String, int>{};
    if (await file.exists()) {
      if (await file.length() > 16 * 1024 * 1024) {
        throw AppFailure('本地媒体记录过大，原文件已保留');
      }
      final data = jsonDecode(await file.readAsString()) as Map;
      items = (data['items'] as List)
          .map(
            (value) => LocalMediaItem.fromJson(
              Map<String, dynamic>.from(value as Map),
            ),
          )
          .toList();
      if (items.map((item) => item.id).toSet().length != items.length) {
        throw AppFailure('本地媒体记录重复，原文件已保留');
      }
      skipped.addAll((data['skipped'] as List? ?? []).cast<String>());
      for (final entry in (data['showFolders'] as Map? ?? {}).entries) {
        final folder = entry.value as String;
        if (!_validShowFolder(folder)) throw AppFailure('导出目录记录无效，原文件已保留');
        folders[entry.key as String] = folder;
      }
      for (final entry in (data['specialNumbers'] as Map? ?? {}).entries) {
        final number = intValue(entry.value);
        if (number < 1 || number > 100000) throw AppFailure('特别篇编号无效，原文件已保留');
        numbers[entry.key as String] = number;
      }
      for (final item in items.where((item) => !item.merged)) {
        final folder = path.dirname(path.dirname(item.file));
        if (_validShowFolder(folder)) {
          folders.putIfAbsent(item.drama.id, () => folder);
        }
      }
      if (folders.values.toSet().length != folders.length) {
        throw AppFailure('不同剧集的导出目录冲突，原文件已保留');
      }
      for (final item in items.where(
        (item) =>
            item.special &&
            item.specialNumber > 0 &&
            item.id.startsWith('special-'),
      )) {
        numbers.putIfAbsent(
          '${item.drama.id}\u0000${item.id.substring(8)}',
          () => item.specialNumber,
        );
      }
      final uniqueNumbers = <String>{};
      for (final entry in numbers.entries) {
        final show = entry.key.split('\u0000').first;
        if (!uniqueNumbers.add('$show\u0000${entry.value}')) {
          throw AppFailure('特别篇编号重复，原文件已保留');
        }
      }
    }
    if (busy && !duringTask) return;
    root = directory;
    _items = items;
    _skipped
      ..clear()
      ..addAll(skipped);
    _showFolders
      ..clear()
      ..addAll(folders);
    _specialNumbers
      ..clear()
      ..addAll(numbers);
    notifyListeners();
  }

  Future<void> _writeText(File target, String content) async {
    await target.parent.create(recursive: true);
    final temporary = File('${target.path}.writing');
    await temporary.writeAsString(content, flush: true);
    await temporary.rename(target.path);
  }

  Future<void> _save() async {
    final content = jsonEncode({
      'items': _items.map((item) => item.toJson()).toList(),
      'skipped': _skipped.toList(),
      'showFolders': _showFolders,
      'specialNumbers': _specialNumbers,
    });
    if (utf8.encode(content).length > 16 * 1024 * 1024) {
      throw AppFailure('本地媒体记录已满，请先整理成品记录');
    }
    await _writeText(File(path.join(root!, 'media-library.json')), content);
  }

  void _check() {
    if (_disposed ||
        _cancelled ||
        suspended ||
        !store.canDownload ||
        _taskEpoch != null && _taskEpoch != store.profileEpoch ||
        _taskSources.any((source) => !store.allowsSource(source))) {
      throw AppFailure('本地媒体处理已停止，原分集和恢复记录保留');
    }
  }

  Future<T> _task<T>(
    String name,
    Future<T> Function(Directory temporary) action, {
    String? workspace,
    Set<String> sources = const {},
  }) async {
    if (busy) throw AppFailure('已有本地媒体任务正在处理');
    if (!store.canDownload ||
        sources.any((source) => !store.allowsSource(source))) {
      throw AppFailure('当前用户没有媒体处理权限');
    }
    _taskEpoch = store.profileEpoch;
    _taskSources = sources;
    busy = true;
    status = name;
    error = '';
    progress = 0;
    _cancelled = false;
    notifyListeners();
    Directory? temporary;
    bool lease = false;
    try {
      if (!automaticWorker) await BackgroundDownloads.ensureStarted();
      await repository.workLease('media', 'start');
      lease = true;
      await reload(duringTask: true);
      for (final entry in Directory(root!).listSync(followLinks: false)) {
        if (entry is Directory &&
            path.basename(entry.path).startsWith('.media-work-')) {
          await entry.delete(recursive: true);
        }
      }
      if (workspace != null) {
        if (!RegExp(r'^[a-zA-Z0-9_-]{1,100}$').hasMatch(workspace)) {
          throw AppFailure('合并任务编号无效');
        }
        temporary = Directory(path.join(root!, '.merge-work', workspace));
        await temporary.create(recursive: true);
      } else {
        temporary = await Directory(root!).createTemp('.media-work-');
      }
      _check();
      final result = await action(temporary);
      progress = 1;
      status = '处理完成';
      return result;
    } catch (failure) {
      error = failure.toString();
      status = _cancelled ? '已取消' : '处理未完成';
      rethrow;
    } finally {
      if (workspace == null && temporary != null && await temporary.exists()) {
        try {
          await temporary.delete(recursive: true);
        } catch (_) {}
      }
      if (lease) {
        try {
          await repository.workLease('media', 'end');
        } catch (_) {}
      }
      busy = false;
      _taskEpoch = null;
      _taskSources = const {};
      notifyListeners();
    }
  }

  Future<void> cancel() async {
    _cancelled = true;
    await Future.wait([
      executor.cancel(),
      if (_automatic != null) _automatic!.cancel(),
    ]);
  }

  Future<MediaProbe> _prepare(
    DownloadJob job,
    String destination,
    double base,
    double weight,
  ) async {
    _check();
    final plan = await repository.localPlayback(job.drama, job.episode);
    _check();
    if (plan == null || !plan.local) {
      throw AppFailure('第 ${job.episode.number} 集尚未完整下载');
    }
    status = '读取第 ${job.episode.number} 集';
    notifyListeners();
    final input = <String>[];
    if (plan.decryptionKey.isNotEmpty) {
      input.addAll(['-decryption_key', plan.decryptionKey]);
    }
    if (path.extension(plan.url).toLowerCase() == '.m3u8') {
      input.addAll(['-allowed_extensions', 'ALL', '-extension_picky', '0']);
    }
    await executor.run([
      ...input,
      '-i',
      plan.url,
      '-map',
      '0:v:0',
      '-map',
      '0:a:0?',
      '-c',
      'copy',
      '-map_metadata',
      '-1',
      '-avoid_negative_ts',
      'make_zero',
      destination,
    ]);
    _check();
    final probe = await executor.probe(destination);
    _check();
    verifyMediaDuration(probe, 0);
    progress = base + weight;
    notifyListeners();
    return probe;
  }

  String _sourceVersion(DownloadJob job) =>
      '${job.created}-${job.bytes}-${job.actualQuality}'
      '${job.revision > 0 ? '-${job.revision}' : ''}';

  Future<void> _exportMetadata(DownloadJob job, File target) async {
    await _writeShowMetadata(job.drama, target.parent.parent);
    _check();
    await _writeText(
      File(path.setExtension(target.path, '.nfo')),
      embyEpisodeNfo(job),
    );
  }

  Future<void> exportJobs(
    List<DownloadJob> selected, {
    bool automatic = false,
  }) async {
    final jobs = selected.where((job) => job.completed).toList()
      ..sort((a, b) => a.episode.number.compareTo(b.episode.number));
    if (jobs.isEmpty) throw AppFailure('没有已下载的分集');
    await _task('准备导出 Emby', (temporary) async {
      for (var i = 0; i < jobs.length; i++) {
        _check();
        final job = jobs[i], id = 'export-${jobs[i].id}';
        if (automatic && _skipped.contains(job.id)) continue;
        final existing = _items.where((item) => item.id == id).firstOrNull;
        if (existing?.sourceVersion == _sourceVersion(job) &&
            await File(fileFor(existing!)).exists()) {
          if (!automatic) {
            await _exportMetadata(job, File(fileFor(existing)));
          }
          progress = (i + 1) / jobs.length;
          notifyListeners();
          continue;
        }
        final intermediate = path.join(temporary.path, 'export-$i.mkv');
        final probe = await _prepare(
          job,
          intermediate,
          i / jobs.length,
          .8 / jobs.length,
        );
        _check();
        status = '导出第 ${job.episode.number} 集';
        notifyListeners();
        final show = await _showDirectory(job.drama);
        final relative = path.join(
          show,
          'Season 01',
          'S01E${job.episode.number.toString().padLeft(3, '0')}.mkv',
        );
        final target = File(path.join(root!, relative));
        await target.parent.create(recursive: true);
        await File(intermediate).rename(target.path);
        await _exportMetadata(job, target);
        _items.removeWhere((item) => item.id == id);
        _items.add(
          LocalMediaItem(
            id: id,
            drama: job.drama,
            file: relative,
            kind: 'export',
            episodes: [job.episode.number],
            duration: probe.duration,
            bytes: await target.length(),
            created: DateTime.now(),
            jobId: job.id,
            sourceVersion: _sourceVersion(job),
          ),
        );
        _skipped.remove(job.id);
        await _save();
        progress = (i + 1) / jobs.length;
        notifyListeners();
      }
    }, sources: jobs.map((job) => job.drama.source).toSet());
  }

  Future<void> maybeExport() async {
    if (_checking ||
        busy ||
        suspended ||
        DateTime.now().isBefore(_retryAfter)) {
      return;
    }
    _checking = true;
    try {
      if (automaticWorker) await store.reload();
      if (!store.autoExport) return;
      final jobs = await repository.downloads();
      if (!jobs.any((job) => job.completed)) return;
      await reload();
      final pending = <DownloadJob>[];
      for (final job in jobs.where(
        (job) => job.completed && !_skipped.contains(job.id),
      )) {
        final item = _items
            .where((item) => item.id == 'export-${job.id}')
            .firstOrNull;
        if (item == null ||
            item.sourceVersion != _sourceVersion(job) ||
            !await File(fileFor(item)).exists()) {
          pending.add(job);
        }
      }
      if (pending.isNotEmpty) await exportJobs(pending, automatic: true);
    } catch (failure) {
      final message = failure.toString();
      if (message.contains('已有本地任务')) {
        // 自动合并 MP4 / 手动合并正在占用媒体通道：稍后重试，不算失败。
        error = '';
      } else {
        _retryAfter = DateTime.now().add(const Duration(minutes: 2));
        error = message;
      }
    } finally {
      _checking = false;
    }
  }

  // ── 0.8.47：下载完成的 HLS 分片自动合并为 MP4 ────────────────────────────
  //
  // 原生下载器把 m3u8 + ts 分片按原样落盘（HLS 有独立密钥 / 字节范围，不能
  // 边下边拼）。下载完成后由这里用 FFmpeg `-c copy` 重封装成单个 media.mp4，
  // 校验时长后再调原生 finalizeDownload 换记录、删分片。全程不改码率、不重编码，
  // 只在「本地媒体通道」空闲时进行；失败保留原分片，本地播放不受影响。

  bool _finalizeCheck = false;
  final Map<String, DateTime> _finalizeRetry = {};
  final Map<String, int> _finalizeFailures = {};

  /// 定期检查是否有已完成但仍是分片包的任务并合并为 MP4（单飞）。
  Future<void> maybeFinalizeDownloads() async {
    if (_disposed ||
        automaticWorker ||
        _finalizeCheck ||
        busy ||
        suspended ||
        !store.canDownload) {
      return;
    }
    _finalizeCheck = true;
    try {
      final jobs = await repository.downloads();
      final now = DateTime.now();
      final pending = jobs
          .where(
            (job) =>
                job.needsMp4 &&
                store.allowsSource(job.drama.source) &&
                !(_finalizeRetry[job.id]?.isAfter(now) ?? false) &&
                (_finalizeFailures[job.id] ?? 0) < 3,
          )
          .toList();
      if (pending.isEmpty || busy || _disposed || !store.canDownload) return;
      try {
        await _task('合并下载视频为 MP4', (temporary) async {
          for (var i = 0; i < pending.length; i++) {
            _check();
            final job = pending[i];
            progress = i / pending.length;
            status = '正在合并第 ${job.episode.number} 集为 MP4';
            notifyListeners();
            try {
              await _finalizeJob(job);
              _finalizeFailures.remove(job.id);
              _finalizeRetry.remove(job.id);
            } catch (failure) {
              // 单集失败不影响其他集；记录仍在 index.m3u8，稍后再试（最多 3 次）。
              _finalizeFailures[job.id] =
                  (_finalizeFailures[job.id] ?? 0) + 1;
              _finalizeRetry[job.id] = DateTime.now().add(
                const Duration(minutes: 2),
              );
              debugPrint('[downloads] 合并 MP4 失败（${job.id}）：$failure');
            }
            progress = (i + 1) / pending.length;
            notifyListeners();
          }
        }, sources: pending.map((job) => job.drama.source).toSet());
      } on AppFailure catch (failure) {
        // 与桌面端自动导出 / 手动合并抢通道：不算错误，下一轮再试。
        if (failure.toString().contains('已有本地任务')) {
          error = '';
          status = '';
        } else {
          rethrow;
        }
      }
    } catch (failure) {
      error = failure.toString();
    } finally {
      _finalizeCheck = false;
    }
  }

  Future<void> _finalizeJob(DownloadJob job) async {
    _check();
    final plan = await repository.localPlayback(job.drama, job.episode);
    _check();
    if (plan == null || !plan.local) throw AppFailure('本地分片尚未就绪');
    final playlist = File(plan.url);
    if (path.extension(playlist.path).toLowerCase() != '.m3u8') {
      throw AppFailure('该分集不是分片格式');
    }
    if (!await playlist.exists()) throw AppFailure('本地分片播放列表缺失');
    final output = File(path.join(playlist.parent.path, 'media.mp4'));
    final part = File('${output.path}.part');
    final expected = await _playlistDuration(playlist);
    var validated = false;
    try {
      if (await part.exists()) await part.delete();
      status = '正在合并第 ${job.episode.number} 集为 MP4';
      notifyListeners();
      await executor.run([
        if (plan.decryptionKey.isNotEmpty) ...[
          '-decryption_key',
          plan.decryptionKey,
        ],
        '-allowed_extensions',
        'ALL',
        '-extension_picky',
        '0',
        '-i',
        playlist.path,
        '-map',
        '0:v:0',
        '-map',
        '0:a:0?',
        '-c',
        'copy',
        '-map_metadata',
        '-1',
        '-avoid_negative_ts',
        'make_zero',
        '-f',
        'mp4',
        part.path,
      ], duration: expected);
      _check();
      if (!await part.exists() || await part.length() <= 0) {
        throw AppFailure('合并后的视频文件为空');
      }
      if (await output.exists()) await output.delete();
      await part.rename(output.path);
      final probe = await executor.probe(output.path);
      _check();
      final tolerance = expected * .03 > 2 ? expected * .03 : 2.0;
      if (probe.videoCodec.isEmpty ||
          !probe.duration.isFinite ||
          probe.duration <= 0 ||
          expected > 0 && (probe.duration - expected).abs() > tolerance) {
        throw AppFailure('合并后的视频时长不完整');
      }
      validated = true;
      await repository.finalizeDownload(
        job.id,
        _sourceVersion(job),
        leaseHeld: true,
      );
      _check();
    } catch (failure) {
      // 清掉半成品，记录仍指向 index.m3u8，本地播放照常。
      // 已经通过校验的 media.mp4 不删：万一 finalizeDownload 实际已成功
      // 只是响应异常，删掉会把记录指向的文件弄丢；下次重试会先删再重写。
      for (final file in [part, if (!validated) output]) {
        try {
          if (await file.exists()) await file.delete();
        } catch (_) {}
      }
      rethrow;
    }
  }

  Future<double> _playlistDuration(File playlist) async {
    try {
      final text = await playlist.readAsString();
      var total = 0.0;
      for (final line in const LineSplitter().convert(text)) {
        final trimmed = line.trim();
        if (!trimmed.startsWith('#EXTINF:')) continue;
        final value = trimmed.substring(8).split(',').first.trim();
        total += double.tryParse(value) ?? 0;
      }
      return total;
    } catch (_) {
      return 0;
    }
  }

  Future<void> remove(LocalMediaItem selected) async {
    await _task('删除本地媒体', (_) async {
      final item = _items.where((item) => item.id == selected.id).firstOrNull;
      if (item == null) return;
      final file = File(fileFor(item));
      if (item.merged) {
        if (await file.parent.exists()) {
          await file.parent.delete(recursive: true);
        }
      } else {
        if (await file.exists()) await file.delete();
        final metadata = File(path.setExtension(file.path, '.nfo'));
        if (await metadata.exists()) await metadata.delete();
        if (item.jobId.isNotEmpty) _skipped.add(item.jobId);
      }
      _items.removeWhere((entry) => entry.id == item.id);
      await _save();
    }, sources: {selected.drama.source});
  }

  @override
  void dispose() {
    _disposed = true;
    _cancelled = true;
    _timer?.cancel();
    _finalizeTimer?.cancel();
    _merges?.dispose();
    store.removeListener(_accessChanged);
    _automatic?.dispose();
    unawaited(executor.cancel());
    super.dispose();
  }
}
