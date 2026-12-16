import 'dart:io';

import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/media_library.dart';
import 'package:duanju_app/media_pipeline.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as path;
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

class FakeMediaExecutor implements MediaExecutor {
  final commands = <List<String>>[];
  final outputs = <String>[];
  double duration = 4;
  bool failRun = false;

  @override
  Future<MediaProbe> probe(String file) async => MediaProbe({
    'format': {'duration': '$duration'},
    'streams': [
      {
        'codec_type': 'video',
        'codec_name': 'h264',
        'width': 320,
        'height': 180,
        'pix_fmt': 'yuv420p',
      },
      {
        'codec_type': 'audio',
        'codec_name': 'aac',
        'sample_rate': '44100',
        'channels': 2,
      },
    ],
  });

  @override
  Future<void> run(
    List<String> arguments, {
    double duration = 0,
    void Function(double)? progress,
  }) async {
    commands.add(List.from(arguments));
    if (failRun) throw StateError('synthetic ffmpeg failure');
    final output = arguments.last;
    outputs.add(output);
    await File(output).writeAsBytes(List.filled(64, 7));
    progress?.call(1);
  }

  @override
  Future<void> cancel() async {}
}

class FinalizeRepository extends FixtureRepository {
  FinalizeRepository(this.root, this.jobs);
  final String root;
  final List<DownloadJob> jobs;
  final finalized = <String>[];
  bool leased = false;

  @override
  Future<String> downloadDirectory() async => root;

  @override
  Future<int> workLease(String id, String command) async {
    if (command == 'start') {
      if (leased) throw StateError('leased');
      leased = true;
    } else if (command == 'end') {
      leased = false;
    }
    return leased ? 1 : 0;
  }

  @override
  Future<List<DownloadJob>> downloads() async => jobs;

  @override
  Future<PlaybackPlan?> localPlayback(Drama drama, Episode episode) async =>
      PlaybackPlan(
        url: path.join(root, 'job-${episode.number}', 'index.m3u8'),
        local: true,
      );

  @override
  Future<DownloadJob?> finalizeDownload(
    String id,
    String expectedVersion, {
    bool leaseHeld = false,
  }) async {
    finalized.add('$id|$expectedVersion|$leaseHeld');
    final index = jobs.indexWhere((job) => job.id == id);
    final current = jobs[index];
    jobs[index] = DownloadJob(
      id: current.id,
      drama: current.drama,
      episode: current.episode,
      state: current.state,
      bytes: current.bytes,
      total: current.total,
      progress: current.progress,
      quality: current.quality,
      actualQuality: current.actualQuality,
      created: current.created,
      revision: current.revision + 1,
      file: 'media.mp4',
    );
    return jobs[index];
  }
}

Future<(Directory, LocalStore)> _setup() async {
  final directory = await Directory.systemTemp.createTemp('zgj-finalize-');
  SharedPreferences.setMockInitialValues({});
  final store = LocalStore(await SharedPreferences.getInstance());
  return (directory, store);
}

Future<void> _writeBundle(Directory root, int number) async {
  final dir = Directory(path.join(root.path, 'job-$number'));
  await dir.create(recursive: true);
  await File(path.join(dir.path, 'index.m3u8')).writeAsString(
    '#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\nseg1.ts\n'
    '#EXTINF:2,\nseg2.ts\n#EXT-X-ENDLIST\n',
  );
  await File(path.join(dir.path, 'seg1.ts')).writeAsBytes([1, 2, 3]);
  await File(path.join(dir.path, 'seg2.ts')).writeAsBytes([4, 5, 6]);
}

DownloadJob _job(int number, {String file = 'index.m3u8'}) => DownloadJob(
  id: 'job-$number',
  drama: const Drama(
    id: 'hongguo:300',
    source: 'hongguo',
    title: '合并下载测试',
    episodes: 2,
  ),
  episode: Episode({'id': '$number', 'currentEpisode': number}, number),
  state: 'completed',
  bytes: 9,
  total: 9,
  progress: 1,
  quality: 720,
  actualQuality: 720,
  created: 100 + number,
  revision: 1,
  file: file,
);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('completed HLS bundle is remuxed into media.mp4 and finalized', () async {
    final (directory, store) = await _setup();
    final executor = FakeMediaExecutor();
    final repository = FinalizeRepository(directory.path, [_job(1)]);
    final library = MediaLibrary(repository, store, executor: executor);
    try {
      await _writeBundle(directory, 1);
      await library.maybeFinalizeDownloads();
      expect(executor.commands, hasLength(1));
      final args = executor.commands.single;
      final input = args.indexOf('-i');
      expect(input, greaterThan(0));
      expect(args[input + 1], path.join(directory.path, 'job-1', 'index.m3u8'));
      expect(args, containsAllInOrder(['-map', '0:v:0']));
      expect(args, containsAllInOrder(['-c', 'copy']));
      expect(args, containsAllInOrder(['-f', 'mp4']));
      expect(args.last, path.join(directory.path, 'job-1', 'media.mp4.part'));
      expect(repository.finalized, ['job-1|101-9-720-1|true']);
      expect(await File(path.join(directory.path, 'job-1', 'media.mp4')).exists(), isTrue);
      expect(await File(path.join(directory.path, 'job-1', 'media.mp4.part')).exists(), isFalse);
      expect(repository.leased, isFalse);
      expect(library.busy, isFalse);
      // 已合并为 mp4 后不再重复处理。
      await library.maybeFinalizeDownloads();
      expect(executor.commands, hasLength(1));
    } finally {
      library.dispose();
      store.dispose();
      await directory.delete(recursive: true);
    }
  });

  test('failed remux keeps shards and removes partial output', () async {
    final (directory, store) = await _setup();
    final executor = FakeMediaExecutor()..duration = 1;
    final repository = FinalizeRepository(directory.path, [_job(1)]);
    final library = MediaLibrary(repository, store, executor: executor);
    try {
      await _writeBundle(directory, 1);
      await library.maybeFinalizeDownloads();
      expect(repository.finalized, isEmpty);
      expect(await File(path.join(directory.path, 'job-1', 'media.mp4')).exists(), isFalse);
      expect(await File(path.join(directory.path, 'job-1', 'media.mp4.part')).exists(), isFalse);
      expect(await File(path.join(directory.path, 'job-1', 'index.m3u8')).exists(), isTrue);
      expect(repository.leased, isFalse);
      expect(library.busy, isFalse);
      // 失败后退避，短时间内不会反复跑 FFmpeg。
      await library.maybeFinalizeDownloads();
      expect(executor.commands, hasLength(1));
    } finally {
      library.dispose();
      store.dispose();
      await directory.delete(recursive: true);
    }
  });

  test('direct media.mp4 downloads are skipped', () async {
    final (directory, store) = await _setup();
    final executor = FakeMediaExecutor();
    final repository = FinalizeRepository(directory.path, [
      _job(1, file: 'media.mp4'),
    ]);
    final library = MediaLibrary(repository, store, executor: executor);
    try {
      await library.maybeFinalizeDownloads();
      expect(executor.commands, isEmpty);
      expect(repository.finalized, isEmpty);
    } finally {
      library.dispose();
      store.dispose();
      await directory.delete(recursive: true);
    }
  });
}
